// Package node implements the `talon node` agent: it dials the hub, answers
// heartbeats, and executes the capabilities it advertises.
package node

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"talon/internal/audit"
	"talon/internal/config"
	"talon/internal/executor"
	"talon/internal/protocol"
)

// ErrAuth marks a hub rejection that must not be retried: a bad token, or a
// temporary IP ban. Network failures deliberately do not wrap it.
var ErrAuth = errors.New("hub rejected the node token")

// Config is the node's runtime configuration.
type Config struct {
	HubURL   string
	Token    string
	PairCode string
	Name     string
	// NodeID is the persistent identity loaded from config.toml (empty when it
	// could not be generated/persisted; the hub then derives one from Name).
	NodeID  string
	DataDir string

	// Tags is the node-local tag list reported in the hello frame. When
	// DataDir is set the latest config.toml value is reloaded on every
	// handshake, so an edit in the settings window takes effect on reconnect.
	Tags []string
	// Connection options mirroring config.toml. AutoReconnect is passed from
	// config.Load (which defaults a missing key to true).
	HubProxy      string
	TLSMode       string
	TLSPin        string
	AutoReconnect bool

	// OnStatus is an optional observer for the tray. It is called with
	// connected=true after a WebSocket is up (hello sent) and with
	// connected=false before a dial/retry. err is non-nil for a failed attempt;
	// errors.Is(err, ErrAuth) means the token was rejected. A nil callback
	// changes nothing.
	OnStatus func(connected bool, err error)
}

// notifyStatus invokes the optional status observer. The callback must return
// quickly; the tray only stores an atomic snapshot.
func (cfg Config) notifyStatus(connected bool, err error) {
	if cfg.OnStatus != nil {
		cfg.OnStatus(connected, err)
	}
}

// Run keeps the node connected until ctx is cancelled. A dropped connection is
// retried every two seconds.
func Run(ctx context.Context, cfg Config) error {
	if cfg.Name == "" {
		cfg.Name, _ = os.Hostname()
	}
	if cfg.HubURL == "" {
		return errors.New("node: --hub is required")
	}
	if cfg.Token == "" && cfg.PairCode == "" {
		return errors.New("node: --token or --pair is required")
	}
	if cfg.DataDir != "" {
		_ = os.MkdirAll(cfg.DataDir, 0o755)
	}
	dialer, err := NewDialer(DialOptions{
		Proxy:   cfg.HubProxy,
		TLSMode: cfg.TLSMode,
		TLSPin:  cfg.TLSPin,
	})
	if err != nil {
		cfg.notifyStatus(false, err)
		return err
	}

	c := &client{cfg: cfg, dialer: dialer}
	backoff := 5 * time.Second
	for {
		if ctx.Err() != nil {
			return nil
		}
		cfg.notifyStatus(false, nil)
		connected, err := c.runOnce(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, ErrAuth) {
			cfg.notifyStatus(false, err)
			return err
		}
		if err != nil {
			cfg.notifyStatus(false, err)
			log.Printf("talon node: connection ended: %v", err)
			if !cfg.AutoReconnect {
				return err
			}
		} else if !cfg.AutoReconnect {
			return nil
		}
		// A successful connection resets the backoff to its 5s floor; failed
		// attempts double it up to the 60s ceiling.
		if connected {
			backoff = 5 * time.Second
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		if backoff < 60*time.Second {
			backoff *= 2
			if backoff > 60*time.Second {
				backoff = 60 * time.Second
			}
		}
	}
}

type client struct {
	cfg    Config
	dialer *websocket.Dialer

	runMu   sync.Mutex
	running map[string]context.CancelFunc
	// inputs holds the interactive input queue for pty execs on the current
	// connection. Entries are created when exec.start arrives, before the
	// execution goroutine runs, so an immediately following exec.input cannot
	// race past registration.
	inputs map[string]*executor.PTYInput
}

// session binds all writes to one WebSocket. Exec goroutines from a dead
// connection therefore cannot leak frames onto a later connection.
type session struct {
	ws      *websocket.Conn
	writeMu sync.Mutex
}

func (s *session) send(v any) error {
	payload, err := marshalFrame(v)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	// 固定 10 秒在 50 KB/s 的云电脑上会误杀稍大的帧（旧 512 KiB 切片
	// base64 后约 683 KiB，需要 13.6 秒）。按帧大小估算，最小仍是 10 秒。
	_ = s.ws.SetWriteDeadline(time.Now().Add(protocol.WriteDeadlineForFrame(len(payload))))
	return s.ws.WriteMessage(websocket.TextMessage, payload)
}

// marshalFrame encodes one WS frame without HTML escaping. encoding/json's
// default escapes <, > and & as \u003c/\u003e/\u0026, which turns a 3 MiB
// fs.write content of '<' into an ~18 MiB exec.start frame — larger than the
// node's 8 MiB read limit. JSON does not need those escapes outside an HTML
// context, and no WS peer here embeds frames in HTML.
func marshalFrame(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	// Encoder.Encode appends a newline; the WS message does not need it.
	if buf.Len() > 0 {
		buf.Truncate(buf.Len() - 1)
	}
	return buf.Bytes(), nil
}

func (c *client) runOnce(ctx context.Context) (bool, error) {
	header := http.Header{}
	if c.cfg.PairCode != "" {
		// Pair mode chooses the X-Talon-Pair branch; sending an Authorization
		// header as well would make the hub use the token branch instead.
		header.Set("X-Talon-Pair", c.cfg.PairCode)
	} else {
		header.Set("Authorization", "Bearer "+c.cfg.Token)
	}

	ws, resp, err := c.dialer.DialContext(ctx, c.cfg.HubURL, header)
	if err != nil {
		if resp != nil {
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				// The hub refuses invalid tokens and banned peers at the HTTP
				// layer. Retrying only burns the failure budget, so stop.
				return false, fmt.Errorf("%w (HTTP %d)", ErrAuth, resp.StatusCode)
			}
			return false, fmt.Errorf("dial %s: HTTP %s: %w", c.cfg.HubURL, resp.Status, err)
		}
		return false, fmt.Errorf("dial %s: %w", c.cfg.HubURL, err)
	}
	c.running = make(map[string]context.CancelFunc)
	c.inputs = make(map[string]*executor.PTYInput)
	s := &session{ws: ws}
	defer func() {
		c.runMu.Lock()
		for _, cancel := range c.running {
			cancel()
		}
		c.running = nil
		c.inputs = nil
		c.runMu.Unlock()
		_ = ws.Close()
	}()

	// 与 hub 侧一致：容下 fs.write 的 3 MiB 内容（base64 后 ~4 MiB）装在
	// 一个 exec.start 帧里。
	ws.SetReadLimit(8 << 20)

	// Reload the local policy before every hello so a capability toggled in the
	// settings window is reflected in the advertised Capabilities list on the
	// next connection (and in every local invocation immediately).
	c.loadPolicy()

	hello := protocol.Hello{
		Type: "hello",
		Node: protocol.NodeInfo{
			Name:     c.cfg.Name,
			NodeID:   c.cfg.NodeID,
			OS:       runtime.GOOS,
			Arch:     runtime.GOARCH,
			Version:  protocol.Version,
			Protocol: protocol.Protocol,
			Caps:     executor.Caps(),
			Tags:     c.loadTags(),
		},
	}
	if err := s.send(hello); err != nil {
		return false, err
	}
	// The WebSocket is established and the hub accepted the handshake. Pending
	// approval is still "connected" for the tray: the transport is healthy.
	c.cfg.notifyStatus(true, nil)

	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-ctx.Done():
			_ = ws.Close()
		case <-stopWatch:
		}
	}()

	for {
		_ = ws.SetReadDeadline(time.Now().Add(45 * time.Second))
		_, payload, err := ws.ReadMessage()
		if err != nil {
			return true, err
		}

		var env protocol.Envelope
		if err := json.Unmarshal(payload, &env); err != nil {
			log.Printf("talon node: ignoring malformed frame: %v", err)
			continue
		}
		switch env.Type {
		case "ping":
			var ping protocol.Ping
			if err := json.Unmarshal(payload, &ping); err != nil {
				continue
			}
			if err := s.send(protocol.Pong{Type: "pong", TS: ping.TS}); err != nil {
				return true, err
			}
		case "welcome":
			var w protocol.Welcome
			if err := json.Unmarshal(payload, &w); err == nil {
				log.Printf("talon node: connected as %s (approved=%v)", w.NodeID, w.Approved)
				if w.NodeToken != "" {
					if err := c.adoptDedicatedToken(w.NodeToken); err != nil {
						log.Printf("talon node: cannot save the dedicated token: %v", err)
					}
				}
			}
		case "pending":
			var p protocol.Pending
			_ = json.Unmarshal(payload, &p)
			log.Printf("talon node: waiting for hub approval: %s", p.Message)
		case "error":
			var e protocol.ErrorFrame
			_ = json.Unmarshal(payload, &e)
			log.Printf("talon node: hub error %s: %s", e.Code, e.Message)
		case "exec.start":
			var req protocol.ExecStart
			if err := json.Unmarshal(payload, &req); err != nil {
				log.Printf("talon node: bad exec.start: %v", err)
				continue
			}
			var ptyIn *executor.PTYInput
			if req.Action == "shell.exec" && executor.IsPTY(req.Params) {
				ptyIn = executor.NewPTYInput()
				c.registerInput(req.ID, ptyIn)
			}
			go c.handleExec(s, req, ptyIn)
		case "exec.input":
			var f protocol.ExecInput
			if err := json.Unmarshal(payload, &f); err != nil {
				log.Printf("talon node: bad exec.input: %v", err)
				continue
			}
			data, err := base64.StdEncoding.DecodeString(f.Data)
			if err != nil {
				log.Printf("talon node: bad exec.input base64 for %s: %v", f.ID, err)
				continue
			}
			in := c.lookupInput(f.ID)
			if in == nil {
				log.Printf("talon node: ignoring exec.input for non-pty or unknown exec %s", f.ID)
				continue
			}
			if err := in.Write(data); err != nil {
				log.Printf("talon node: exec.input for %s rejected: %v", f.ID, err)
			}
		case "exec.signal":
			var sig protocol.ExecSignal
			if err := json.Unmarshal(payload, &sig); err == nil {
				c.cancelExec(sig.ID)
			}
		case "exec.resize":
			var f protocol.ExecResize
			if err := json.Unmarshal(payload, &f); err != nil {
				log.Printf("talon node: bad exec.resize: %v", err)
				continue
			}
			in := c.lookupInput(f.ID)
			if in == nil {
				log.Printf("talon node: ignoring exec.resize for non-pty or unknown exec %s", f.ID)
				continue
			}
			if err := in.Resize(f.Cols, f.Rows); err != nil {
				log.Printf("talon node: exec.resize for %s rejected: %v", f.ID, err)
			}
		case "pong":
			// hub is alive; read deadline already extended
		}
	}
}

// adoptDedicatedToken promotes the token delivered by the hub's welcome frame
// into the node's long-term credential. The pair code is cleared in memory so
// any reconnect uses the dedicated token instead of replaying a consumed code;
// the token is then persisted to config.toml for the next process start.
func (c *client) adoptDedicatedToken(token string) error {
	if !strings.HasPrefix(token, "tln_p_") {
		return fmt.Errorf("unexpected node token format")
	}
	c.cfg.Token = token
	c.cfg.PairCode = ""
	if c.cfg.DataDir == "" {
		return nil
	}
	if err := config.SaveNodeToken(c.cfg.DataDir, token); err != nil {
		return err
	}
	log.Printf("talon node: dedicated token saved to config.toml")
	return nil
}

// maxExecDataBytes 是每个 exec.data 帧承载的原始输出字节数。
//
// 按 50 KB/s 的弱网反推：64 KiB 原始数据 base64 后约 85 KiB，在 50 KB/s
// 下约 1.7 秒，10 秒写超时内有充足余量；即使链路掉到 20 KB/s 也只需约
// 4.3 秒。旧值 512 KiB 编码后约 683 KiB，按 50 KB/s 要 13.6 秒，必然撞上
// 写超时，连接被判死、正在执行的 run 以 NODE_OFFLINE 结束。
//
// 帧数会变多（1.9 MB 截图输出约 23 帧），但每帧都很快，总耗时反而更可控。
// 按帧切片是协议 §4 规定的分片语义（exec.data 按序拼），hub 的 /invoke
// 会按到达顺序拼回完整输出。
const maxExecDataBytes = 64 << 10

func sendExecData(s *session, id, stream string, data []byte) {
	for len(data) > 0 {
		n := len(data)
		if n > maxExecDataBytes {
			n = maxExecDataBytes
		}
		_ = s.send(protocol.ExecData{
			Type:   "exec.data",
			ID:     id,
			Stream: stream,
			Data:   base64.StdEncoding.EncodeToString(data[:n]),
		})
		data = data[n:]
	}
}

// loadTags returns the tags reported in the next hello. It prefers the live
// config.toml (so a tag edit saved from the settings window is picked up on
// the next reconnect) and falls back to the startup Config.Tags.
func (c *client) loadTags() []string {
	if c.cfg.DataDir != "" {
		if _, err := os.Stat(config.Path(c.cfg.DataDir)); err == nil {
			if values, err := config.Load(c.cfg.DataDir); err == nil {
				return append([]string{}, values.Tags...)
			}
		}
	}
	return config.CleanTags(c.cfg.Tags)
}

// loadPolicy reloads config.toml into the process-wide executor policy and
// returns it. The node reads the file on every invocation so switching a
// capability in the settings window takes effect on the very next call without
// restarting the node.
func (c *client) loadPolicy() *executor.Policy {
	var values config.Values
	if c.cfg.DataDir != "" {
		if loaded, err := config.Load(c.cfg.DataDir); err == nil {
			values = loaded
		}
	}
	p := executor.PolicyFromValues(values, nil)
	executor.SetPolicy(p)
	return p
}

// auditSource identifies the caller for the local audit trail. Remote nodes
// are driven by the Hub; local-branch calls are recorded by the Hub itself as
// "local".
func (c *client) auditSource() string {
	if c.cfg.NodeID != "" {
		return "hub:" + c.cfg.NodeID
	}
	return "hub"
}

func (c *client) handleExec(s *session, req protocol.ExecStart, ptyIn *executor.PTYInput) {
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	defer c.unregisterInput(req.ID)
	if ptyIn != nil {
		runCtx = executor.WithPTYInput(runCtx, ptyIn)
	}

	c.runMu.Lock()
	if c.running == nil {
		c.runMu.Unlock()
		return
	}
	c.running[req.ID] = cancel
	c.runMu.Unlock()
	defer func() {
		c.runMu.Lock()
		delete(c.running, req.ID)
		c.runMu.Unlock()
	}()

	policy := c.loadPolicy()
	runCtx = executor.WithPolicy(runCtx, policy)

	start := time.Now()
	res, err := executor.Run(runCtx, req.Action, req.Params, func(ch executor.Chunk) {
		sendExecData(s, req.ID, ch.Stream, ch.Data)
	})
	if err != nil {
		if errors.Is(err, executor.ErrCapNotSupported) {
			res.ExitCode = 127
		} else if res.ExitCode == 0 {
			res.ExitCode = 1
		}
	}
	if res.DurationMS == 0 {
		res.DurationMS = time.Since(start).Milliseconds()
	}
	if c.cfg.DataDir != "" {
		_ = audit.Append(c.cfg.DataDir, audit.Entry{
			Time:     start,
			Source:   c.auditSource(),
			Action:   req.Action,
			Duration: res.DurationMS,
			Result:   executor.ResultLabel(res, err),
		})
	}
	_ = s.send(protocol.ExecExit{
		Type:       "exec.exit",
		ID:         req.ID,
		Code:       res.ExitCode,
		DurationMS: res.DurationMS,
	})
}

func (c *client) cancelExec(id string) {
	c.runMu.Lock()
	cancel := c.running[id]
	c.runMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *client) registerInput(id string, in *executor.PTYInput) {
	c.runMu.Lock()
	if c.inputs != nil {
		c.inputs[id] = in
	}
	c.runMu.Unlock()
}

func (c *client) lookupInput(id string) *executor.PTYInput {
	c.runMu.Lock()
	in := c.inputs[id]
	c.runMu.Unlock()
	return in
}

func (c *client) unregisterInput(id string) {
	c.runMu.Lock()
	delete(c.inputs, id)
	c.runMu.Unlock()
}
