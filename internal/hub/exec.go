package hub

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"talon/internal/audit"
	"talon/internal/executor"
	"talon/internal/protocol"
)

// InvokeRequest is the body of POST /invoke and POST /invoke/stream.
type InvokeRequest struct {
	Host      string          `json:"host"`
	Action    string          `json:"action"`
	Params    json.RawMessage `json:"params"`
	TimeoutMS int64           `json:"timeout_ms"`
	Session   string          `json:"session"`

	// noTimeout distinguishes /exec/start's explicit timeout_ms:0 (interactive
	// session, run forever) from /invoke's omitted/zero timeout, which keeps
	// its historical 20s default. Unexported so it never appears on the wire.
	noTimeout bool

	// enforceLease is set only by /invoke and /invoke/stream. /exec/* keeps
	// its historical behaviour byte-for-byte, including screen calls.
	enforceLease bool
	// autoLeaseID is the implicit short lease created when a guarded call has
	// no lease_id. The handler releases it when the invocation returns.
	autoLeaseID string
}

// AuditEntry is one row of GET /audit.
type AuditEntry struct {
	TS           int64  `json:"ts"`
	Session      string `json:"session"`
	Host         string `json:"host"`
	Action       string `json:"action"`
	ParamsDigest string `json:"params_digest"`
	DurationMS   int64  `json:"duration_ms"`
	ExitCode     int    `json:"exit_code"`
}

// ExecChunk is the /exec/{id}/log representation of one output frame.
type ExecChunk struct {
	Seq    int    `json:"seq"`
	Stream string `json:"stream"`
	Data   string `json:"data"` // base64
}

const (
	// 保留 /exec/{id}/log 的历史，但必须有上限：v0.2 的 fs.read /
	// screen.snapshot 单次结果就有 5~15 MiB，按 run 无上限保留会随使用量
	// 线性吃满 hub 内存。
	maxRetainedExecs    = 128
	maxRetainedLogBytes = 64 << 20
)

// ExecRun tracks one execution from dispatch to exec.exit. Callbacks are
// serialized by the producer (hub read loop, or executor for local).
type ExecRun struct {
	ID           string
	NodeID       string
	Action       string
	Session      string
	Params       json.RawMessage
	ParamsDigest string
	Started      time.Time
	Pty          bool
	// input is only set for local pty runs; it bridges /exec/{id}/input into
	// the executor session without changing executor.Run's signature.
	input   *executor.PTYInput
	onChunk func(stream string, data []byte)

	done       chan struct{}
	once       sync.Once
	claimed    atomic.Bool
	finished   atomic.Bool
	mu         sync.Mutex
	chunks     []ExecChunk
	logBytes   int64
	code       int
	durationMS int64
	errCode    string

	// outputLimit caps decoded stdout+stderr bytes for /invoke and
	// /invoke/stream only. It is 0 for /exec/* and when the cap is disabled.
	// receivedBytes counts every byte the node produced, including the chunk
	// that crossed the limit; that crossing chunk is not retained/forwarded.
	outputLimit   int64
	receivedBytes int64
	limitExceeded bool
	limitHit      chan struct{}
	limitOnce     sync.Once

	cancelMu sync.Mutex
	cancel   context.CancelFunc
}

func newExecRun(nodeID string, req *InvokeRequest) *ExecRun {
	digest := sha256.Sum256(req.Params)
	return &ExecRun{
		ID:           newExecID(),
		NodeID:       nodeID,
		Action:       req.Action,
		Session:      req.Session,
		Params:       req.Params,
		ParamsDigest: hex.EncodeToString(digest[:8]),
		Started:      time.Now(),
		done:         make(chan struct{}),
		limitHit:     make(chan struct{}),
	}
}

func newExecID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("e_%d", time.Now().UnixNano())
	}
	return "e_" + hex.EncodeToString(b[:])
}

func (r *ExecRun) pushData(stream string, data []byte) {
	if r.finished.Load() {
		return
	}
	r.mu.Lock()
	if r.outputLimit > 0 {
		if r.limitExceeded {
			r.mu.Unlock()
			return
		}
		r.receivedBytes += int64(len(data))
		if r.receivedBytes > r.outputLimit {
			r.limitExceeded = true
			r.mu.Unlock()
			if r.limitHit != nil {
				r.limitOnce.Do(func() { close(r.limitHit) })
			}
			return
		}
	}
	enc := base64.StdEncoding.EncodeToString(data)
	r.chunks = append(r.chunks, ExecChunk{Seq: len(r.chunks) + 1, Stream: stream, Data: enc})
	r.logBytes += int64(len(enc))
	cb := r.onChunk
	r.mu.Unlock()
	if cb != nil {
		cb(stream, data)
	}
}

// setOutputLimit arms the cap for a run before it is launched. 0 disables it.
func (r *ExecRun) setOutputLimit(limit int64) {
	r.mu.Lock()
	r.outputLimit = limit
	r.mu.Unlock()
}

func (r *ExecRun) outputLimitState() (limit, received int64, exceeded bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.outputLimit, r.receivedBytes, r.limitExceeded
}

func (r *ExecRun) finish(code int, durationMS int64, errCode string) {
	r.once.Do(func() {
		r.mu.Lock()
		r.code = code
		r.durationMS = durationMS
		r.errCode = errCode
		r.mu.Unlock()
		r.finished.Store(true)
		close(r.done)
	})
}

func (r *ExecRun) result() ([]ExecChunk, int, int64, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	chunks := append([]ExecChunk(nil), r.chunks...)
	return chunks, r.code, r.durationMS, r.errCode
}

// logSize is the approximate number of bytes retained for /exec/{id}/log.
func (r *ExecRun) logSize() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.logBytes
}

func (r *ExecRun) setCancel(cancel context.CancelFunc) {
	r.cancelMu.Lock()
	r.cancel = cancel
	r.cancelMu.Unlock()
}

func (r *ExecRun) callCancel() {
	r.cancelMu.Lock()
	cancel := r.cancel
	r.cancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// prepareExec validates the request and registers a run. It does not dispatch
// yet, so SSE can emit its `start` event before the node receives exec.start.
func (h *Hub) prepareExec(req *InvokeRequest, onChunk func(stream string, data []byte)) (*ExecRun, *APIError) {
	// 后台进程的 session 缺省值是 "default"（协议 §9），与 hub 其它请求
	// 历史沿用的 "main" 不同。这里保留调用方是否显式传了 session 的信息。
	requestedSession := req.Session
	if req.TimeoutMS <= 0 && !req.noTimeout {
		req.TimeoutMS = 20_000
	}
	if req.Session == "" {
		req.Session = "main"
	}
	if len(req.Params) == 0 || string(req.Params) == "null" {
		req.Params = json.RawMessage("{}")
	}
	// 后台进程按 session 隔离。executor.Run 的签名不能改，node 从
	// params.session 读；hub 在派发前注入调用方的 session，已有同名字段
	// 则尊重调用方。本机 local 节点同样走这里，因此两条路径一致。
	if strings.HasPrefix(req.Action, "process.") {
		processSession := requestedSession
		if processSession == "" {
			processSession = "default"
		}
		req.Params = injectProcessSession(req.Params, processSession)
	}
	if req.Host == "" || req.Action == "" {
		return nil, apiError("INTERNAL", "host and action are required", 400)
	}

	h.mu.RLock()
	var rec *NodeRecord
	if req.Host == "local" {
		rec = h.nodes["local"]
	} else {
		rec = h.nodes[req.Host]
		if rec == nil {
			for _, cand := range h.nodes {
				if cand.Name == req.Host {
					rec = cand
					break
				}
			}
		}
	}
	if rec == nil {
		h.mu.RUnlock()
		return nil, apiError("NODE_OFFLINE", "node not found: "+req.Host, 404)
	}
	snap := snapshot(rec)
	_, connected := h.conns[snap.ID]
	h.mu.RUnlock()

	if snap.ID != "local" {
		if snap.Status != "approved" || !snap.Approved {
			return nil, apiError("NODE_PENDING", "node is waiting for approval", 409)
		}
		if !snap.Online || !connected {
			return nil, apiError("NODE_OFFLINE", "node is offline", 503)
		}
	}
	if err := checkCapability(&snap, req.Action); err != nil {
		if snap.ID == "local" && err.Code == "CAP_DISABLED" {
			_ = audit.Append(h.DataDir, audit.Entry{
				Time:   time.Now(),
				Source: "local",
				Action: req.Action,
				Result: "denied: " + err.Message,
			})
		}
		return nil, err
	}
	if req.enforceLease {
		if apiErr := h.gateInvokeLease(req); apiErr != nil {
			return nil, apiErr
		}
	}

	run := newExecRun(snap.ID, req)
	run.onChunk = onChunk
	run.Pty = req.Action == "shell.exec" && executor.IsPTY(req.Params)
	if run.Pty && snap.ID == "local" {
		run.input = executor.NewPTYInput()
	}

	h.mu.Lock()
	if current := h.nodes[snap.ID]; current != nil {
		current.Stats.Invocations++
	}
	h.execs[run.ID] = run
	h.execOrder = append(h.execOrder, run.ID)
	h.mu.Unlock()
	return run, nil
}

func checkCapability(rec *NodeRecord, action string) *APIError {
	// process.manage 一个能力覆盖 process.start/list/log/kill 四个 action，
	// 避免 hello.caps 里塞四条。
	required := action
	if strings.HasPrefix(action, "process.") {
		required = "process.manage"
	}
	for _, c := range rec.DisabledCaps {
		if c == required || c == action {
			return apiError("CAP_DISABLED", "capability disabled on this node: "+required, 403)
		}
	}
	for _, c := range rec.Caps {
		if c == required {
			return nil
		}
	}
	return apiError("CAP_NOT_SUPPORTED", "node does not advertise capability: "+required, 501)
}

// injectProcessSession adds the request session to a JSON-object params body
// without overwriting an explicit params.session.
func injectProcessSession(raw json.RawMessage, session string) json.RawMessage {
	if session == "" || len(raw) == 0 {
		return raw
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return raw
	}
	if _, exists := obj["session"]; exists {
		return raw
	}
	value, err := json.Marshal(session)
	if err != nil {
		return raw
	}
	obj["session"] = value
	out, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return out
}

// launchExec dispatches a prepared run. Local runs execute in-process; remote
// runs get an exec.start frame.
func (h *Hub) launchExec(ctx context.Context, run *ExecRun, req *InvokeRequest) {
	if run.NodeID == "local" {
		go h.runLocalExec(ctx, run)
		return
	}
	h.mu.RLock()
	c := h.conns[run.NodeID]
	h.mu.RUnlock()
	if c == nil {
		h.finishExec(run, -1, 0, "NODE_OFFLINE")
		return
	}
	err := c.send(protocol.ExecStart{
		Type:    "exec.start",
		ID:      run.ID,
		Action:  run.Action,
		Session: run.Session,
		Params:  run.Params,
	})
	if err != nil {
		c.close()
		h.finishExec(run, -1, 0, "NODE_OFFLINE")
	}
}

func (h *Hub) runLocalExec(ctx context.Context, run *ExecRun) {
	runCtx, cancel := context.WithCancel(ctx)
	run.setCancel(cancel)
	defer cancel()

	if run.input != nil {
		runCtx = executor.WithPTYInput(runCtx, run.input)
		defer run.input.Exit()
	}

	// The built-in local node runs in-process: load its node-side policy from
	// the shared config.toml on every invocation so capability switches apply
	// without restarting the hub.
	policy := executor.PolicyForDataDir(h.DataDir, nil)
	runCtx = executor.WithPolicy(runCtx, policy)

	start := time.Now()
	res, err := executor.Run(runCtx, run.Action, run.Params, func(ch executor.Chunk) {
		run.pushData(ch.Stream, ch.Data)
	})
	duration := res.DurationMS
	if duration <= 0 {
		duration = time.Since(start).Milliseconds()
	}
	if h.DataDir != "" {
		_ = audit.Append(h.DataDir, audit.Entry{
			Time:     start,
			Source:   "local",
			Action:   run.Action,
			Duration: duration,
			Result:   executor.ResultLabel(res, err),
		})
	}
	// If the producer finished before the handler could claim the run, record
	// the cap violation as the run's failure instead of a successful exit.
	if run.outputLimitError() != nil {
		h.finishExec(run, -1, 0, "OUTPUT_LIMIT")
		return
	}
	switch {
	case err == nil:
		h.finishExec(run, res.ExitCode, res.DurationMS, "")
	case errors.Is(err, executor.ErrCapNotSupported):
		h.finishExec(run, 127, res.DurationMS, "CAP_NOT_SUPPORTED")
	default:
		code := res.ExitCode
		if code == 0 {
			code = 1
		}
		h.finishExec(run, code, res.DurationMS, "")
	}
}

func (h *Hub) handleRemoteData(nodeID, id, stream, encoded string) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return
	}
	h.mu.RLock()
	run := h.execs[id]
	h.mu.RUnlock()
	if run == nil || run.NodeID != nodeID {
		return
	}
	run.pushData(stream, data)
}

func (h *Hub) handleRemoteExit(nodeID, id string, code int, durationMS int64) {
	h.mu.RLock()
	run := h.execs[id]
	h.mu.RUnlock()
	if run == nil || run.NodeID != nodeID {
		return
	}
	if run.outputLimitError() != nil {
		h.finishExec(run, -1, 0, "OUTPUT_LIMIT")
		return
	}
	h.finishExec(run, code, durationMS, "")
}

// finishExec performs one-time bookkeeping. Safe to call from several goroutines.
func (h *Hub) finishExec(run *ExecRun, code int, durationMS int64, errCode string) {
	if !run.claimed.CompareAndSwap(false, true) {
		return
	}
	if durationMS <= 0 {
		durationMS = time.Since(run.Started).Milliseconds()
	}
	run.finish(code, durationMS, errCode)

	h.mu.Lock()
	h.pruneExecsLocked()
	if rec := h.nodes[run.NodeID]; rec != nil {
		if errCode == "" && code == 0 {
			rec.Stats.Succeeded++
		} else {
			rec.Stats.Failed++
		}
		exit := code
		rec.Stats.LastExitCode = &exit
	}
	h.audits = append(h.audits, AuditEntry{
		TS:           time.Now().Unix(),
		Session:      run.Session,
		Host:         run.NodeID,
		Action:       run.Action,
		ParamsDigest: run.ParamsDigest,
		DurationMS:   durationMS,
		ExitCode:     code,
	})
	if len(h.audits) > 1000 {
		h.audits = append([]AuditEntry(nil), h.audits[len(h.audits)-1000:]...)
	}
	h.mu.Unlock()
}

// pruneExecsLocked keeps a bounded history so /exec/{id}/log still works after
// an execution exits. Caller holds h.mu.
func (h *Hub) pruneExecsLocked() {
	// v0.2 的 fs.read / screen.snapshot 结果很大，只按条数裁剪不够：
	// 128 个 10 MiB 的 run 就是 1.3 GiB。这里同时按保留字节数裁剪。
	var total int64
	finished := 0
	for _, id := range h.execOrder {
		if run := h.execs[id]; run != nil {
			total += run.logSize()
			if run.finished.Load() {
				finished++
			}
		}
	}
	if len(h.execOrder) <= maxRetainedExecs && total <= maxRetainedLogBytes {
		return
	}
	keep := h.execOrder[:0]
	for _, id := range h.execOrder {
		run := h.execs[id]
		if run == nil {
			continue
		}
		if run.finished.Load() && (finished > maxRetainedExecs || total > maxRetainedLogBytes) {
			finished--
			total -= run.logSize()
			delete(h.execs, id)
			continue
		}
		keep = append(keep, id)
	}
	h.execOrder = keep
}

func (h *Hub) signalExec(run *ExecRun, signal string) {
	if run.NodeID == "local" {
		run.callCancel()
		return
	}
	h.mu.RLock()
	c := h.conns[run.NodeID]
	h.mu.RUnlock()
	if c != nil {
		_ = c.send(protocol.ExecSignal{Type: "exec.signal", ID: run.ID, Signal: signal})
	}
}
