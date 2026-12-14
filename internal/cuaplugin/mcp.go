package cuaplugin

// MCP over stdio to `cua-driver mcp`.
//
// cua-driver owns per-process state (accessibility snapshots, cursor overlay,
// recording ownership). `cua-driver call` starts a throwaway process for every
// tool invocation, so an element_token produced by one call can never be used
// by the next one: the daemon has already discarded the snapshot. The MCP
// transport keeps ONE child process alive for the whole Talon run and speaks
// JSON-RPC 2.0 with it over stdin/stdout, which is the only way element tokens
// stay valid across get_window_state -> click.
//
// This file implements the transport by hand (no MCP/JSON-RPC dependency):
//
//	initialize -> notifications/initialized -> start_session -> tools/call...
//
// The logical session id is allocated once by NewManager and sent on every
// tools/call. A broken transport is rebuilt lazily before the next non
// lifecycle call and start_session is replayed with the same id. Read-only
// tools are replayed once after a rebuild; mutating tools (click/type/key/
// drag/scroll) are never replayed because a lost response does not prove the
// action did not run.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	mcpProtocolVersion = "2025-06-18"
	mcpClientName      = "talon"
	mcpClientVersion   = "0.4.0"
)

var (
	errMCPTimeout = errors.New("cua-driver MCP call timed out")
	errMCPClosed  = errors.New("cua-driver MCP transport closed")
)

// mcpReadOnlyTools is the replay whitelist from the task contract.
var mcpReadOnlyTools = map[string]bool{
	"get_window_state":    true,
	"list_apps":           true,
	"list_windows":        true,
	"get_cursor_position": true,
	"get_displays":        true,
	"get_screen_size":     true,
}

// mcpCLIFallbackTools is the subset of read-only tools the one-shot
// `cua-driver call` fallback may serve when the MCP transport cannot be
// established. Mutations are never in this set: in particular click.
var mcpCLIFallbackTools = map[string]bool{
	"get_window_state": true,
	"list_windows":     true,
	"list_apps":        true,
}

func isLifecycleTool(name string) bool {
	return name == "start_session" || name == "end_session"
}

func isReadOnlyTool(name string) bool {
	return mcpReadOnlyTools[name]
}

type mcpTransportError struct {
	err error
}

func (e *mcpTransportError) Error() string { return e.err.Error() }
func (e *mcpTransportError) Unwrap() error { return e.err }

func wrapTransport(err error) error {
	if err == nil {
		return nil
	}
	var te *mcpTransportError
	if errors.As(err, &te) {
		return err
	}
	return &mcpTransportError{err: err}
}

// mcpRPCError is a JSON-RPC protocol error (not a tool-level isError result).
type mcpRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *mcpRPCError) Error() string {
	return fmt.Sprintf("JSON-RPC error %d: %s", e.Code, e.Message)
}

type mcpRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      *int64 `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type mcpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *mcpRPCError    `json:"error,omitempty"`
}

// stderrTail keeps the last few KiB of the child's stderr. stdout belongs to
// JSON-RPC exclusively; every diagnostic line is written there.
type stderrTail struct {
	mu   sync.Mutex
	data []byte
}

func (t *stderrTail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, p...)
	const limit = 8192
	if len(t.data) > limit {
		t.data = append([]byte(nil), t.data[len(t.data)-limit:]...)
	}
	return len(p), nil
}

func (t *stderrTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return snippet(t.data)
}

// mcpConn is one live `cua-driver mcp` child.
type mcpConn struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	stderr *stderrTail
	nextID atomic.Int64

	// writeMu serializes writes. Manager.callMu serializes whole calls, but
	// notifications and lifecycle writes still go through this lock.
	writeMu sync.Mutex

	broken atomic.Bool
	closed atomic.Bool

	waitOnce sync.Once
	waitDone chan struct{}
}

func newMCPConn(cmd *exec.Cmd, stdin io.WriteCloser, stdout io.Reader, stderr io.Reader) *mcpConn {
	conn := &mcpConn{
		cmd:      cmd,
		stdin:    stdin,
		stdout:   bufio.NewReaderSize(stdout, 256*1024),
		stderr:   &stderrTail{},
		waitDone: make(chan struct{}),
	}
	go func() {
		_, _ = io.Copy(conn.stderr, stderr)
	}()
	return conn
}

func (c *mcpConn) nextRequestID() int64 {
	return c.nextID.Add(1)
}

func (c *mcpConn) write(req mcpRequest) error {
	req.JSONRPC = "2.0"
	data, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("encode JSON-RPC request: %w", err)
	}
	data = append(data, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.broken.Load() {
		return wrapTransport(errMCPClosed)
	}
	if _, err := c.stdin.Write(data); err != nil {
		c.broken.Store(true)
		return wrapTransport(fmt.Errorf("%w: write: %v", errMCPClosed, err))
	}
	return nil
}

func (c *mcpConn) notify(method string, params any) error {
	return c.write(mcpRequest{Method: method, Params: params})
}

// call writes one request and waits for the matching response. A timeout is
// returned as errMCPTimeout; the caller kills the child so a late response can
// never be mistaken for the next call's response.
func (c *mcpConn) call(ctx context.Context, method string, params any, timeout time.Duration) (*mcpResponse, error) {
	id := c.nextRequestID()
	if err := c.write(mcpRequest{ID: &id, Method: method, Params: params}); err != nil {
		return nil, err
	}
	type result struct {
		resp *mcpResponse
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		resp, err := c.readResponse(id)
		ch <- result{resp: resp, err: err}
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		c.broken.Store(true)
		return nil, errMCPTimeout
	case <-timer.C:
		c.broken.Store(true)
		return nil, errMCPTimeout
	case got := <-ch:
		if got.err != nil {
			c.broken.Store(true)
			return nil, got.err
		}
		return got.resp, nil
	}
}

// readResponse skips blank lines, banners and unrelated notifications. stdout
// is JSON-RPC only in theory; in practice drivers occasionally emit a banner,
// so a line that is not a JSON object is ignored rather than fatal.
func (c *mcpConn) readResponse(id int64) (*mcpResponse, error) {
	for {
		line, err := c.stdout.ReadString('\n')
		if err != nil {
			if len(strings.TrimSpace(line)) > 0 {
				if resp := decodeMCPResponseLine(line); resp != nil && responseIDMatches(resp.ID, id) {
					return resp, nil
				}
			}
			return nil, wrapTransport(fmt.Errorf("%w: read: %v", errMCPClosed, err))
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed[0] != '{' {
			continue
		}
		resp := decodeMCPResponseLine(trimmed)
		if resp == nil {
			continue
		}
		if !responseIDMatches(resp.ID, id) {
			// Server-to-client notification or a response to something we do
			// not pipeline. Ignore it and keep reading.
			continue
		}
		return resp, nil
	}
}

func decodeMCPResponseLine(line string) *mcpResponse {
	var resp mcpResponse
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &resp); err != nil {
		return nil
	}
	if resp.Result == nil && resp.Error == nil {
		return nil
	}
	return &resp
}

func responseIDMatches(raw json.RawMessage, id int64) bool {
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return false
	}
	if text == strconv.FormatInt(id, 10) {
		return true
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil {
		return n.String() == strconv.FormatInt(id, 10)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s == strconv.FormatInt(id, 10)
	}
	return false
}

// initialize performs the MCP handshake and the explicit logical session
// declaration. The session id is owned by the Manager and stays fixed for the
// life of the process.
func (c *mcpConn) initialize(ctx context.Context, session string, timeout time.Duration) error {
	resp, err := c.call(ctx, "initialize", map[string]any{
		"protocolVersion": mcpProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    mcpClientName,
			"version": mcpClientVersion,
		},
	}, timeout)
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return fmt.Errorf("initialize rejected: %w", resp.Error)
	}
	if len(resp.Result) == 0 {
		return fmt.Errorf("initialize returned no result")
	}
	if err := c.notify("notifications/initialized", map[string]any{}); err != nil {
		return err
	}
	out, err := c.callTool(ctx, "start_session", map[string]any{"session": session}, timeout)
	if err != nil {
		if out != nil && out.IsError {
			return fmt.Errorf("start_session rejected: %s", firstNonEmpty(out.Message, out.Code))
		}
		return fmt.Errorf("start_session failed: %w", err)
	}
	if out == nil || out.IsError {
		return fmt.Errorf("start_session was not acknowledged")
	}
	return nil
}

// callTool sends one MCP tools/call and returns the parsed result. A tool
// isError is returned as output+error so the caller can inspect the
// structuredContent.code (stale_element_token and friends).
func (c *mcpConn) callTool(ctx context.Context, name string, args map[string]any, timeout time.Duration) (*callOutput, error) {
	resp, err := c.call(ctx, "tools/call", map[string]any{
		"name":      name,
		"arguments": args,
	}, timeout)
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return nil, resp.Error
	}
	out := parseCallOutput(resp.Result, nil)
	out.Stderr = c.stderr.String()
	if out.ParseErr != nil {
		return out, fmt.Errorf("cua-driver %s returned invalid JSON: %v", name, out.ParseErr)
	}
	if out.IsError {
		msg := firstNonEmpty(out.Message, out.Code, "tool reported isError")
		return out, fmt.Errorf("cua-driver %s: %s", name, msg)
	}
	return out, nil
}

func (c *mcpConn) closeInput() {
	_ = c.stdin.Close()
}

// waitExit waits for the child to be reaped. `cmd.Wait` may only be called
// once, so the goroutine is guarded by sync.Once.
func (c *mcpConn) waitExit(timeout time.Duration) bool {
	c.waitOnce.Do(func() {
		go func() {
			_ = c.cmd.Wait()
			close(c.waitDone)
		}()
	})
	select {
	case <-c.waitDone:
		return true
	case <-time.After(timeout):
		return false
	}
}

func (c *mcpConn) kill() {
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
}

// terminate closes stdin, kills the child and reaps it. Safe to call more than
// once and from a path where a read goroutine is still blocked.
func (c *mcpConn) terminate() {
	if c.closed.Swap(true) {
		return
	}
	c.broken.Store(true)
	c.closeInput()
	c.kill()
	_ = c.waitExit(2 * time.Second)
}

func (c *mcpConn) stderrText() string {
	return c.stderr.String()
}

// ------------------------------------------------------------------ Manager

// startMCP spawns `cua-driver mcp` and completes the handshake plus
// start_session. Any failure cleans the child up before returning.
func (m *Manager) startMCP(ctx context.Context, info *driverInfo, timeout time.Duration) (*mcpConn, error) {
	if info == nil {
		return nil, fmt.Errorf("cua-driver MCP: no resolved driver")
	}
	cmd := exec.Command(info.exePath, "mcp")
	cmd.Env = append(os.Environ(), "CUA_DRIVER_RS_UPDATE_CHECK=false")
	hideChildWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("cua-driver MCP stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("cua-driver MCP stdout: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("cua-driver MCP stderr: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("cannot start cua-driver mcp: %w", err)
	}
	conn := newMCPConn(cmd, stdin, stdout, stderr)

	handshakeTimeout := timeout
	if handshakeTimeout <= 0 || handshakeTimeout > 30*time.Second {
		handshakeTimeout = 30 * time.Second
	}
	handshakeCtx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	if err := conn.initialize(handshakeCtx, m.session, handshakeTimeout); err != nil {
		tail := conn.stderrText()
		conn.terminate()
		if errors.Is(err, errMCPTimeout) {
			return nil, &Error{
				Code:   CodeTimeout,
				Detail: fmt.Sprintf("cua-driver MCP handshake exceeded timeout_ms=%d", handshakeTimeout.Milliseconds()),
				Stderr: tail,
			}
		}
		detail := "cua-driver MCP handshake failed: " + err.Error()
		if tail != "" {
			detail += "; stderr: " + tail
		}
		return nil, pluginError(CodeUnavailable, detail)
	}
	return conn, nil
}

// ensureConn returns the live connection, rebuilding a broken or suspect one.
// The caller must hold m.callMu.
func (m *Manager) ensureConn(ctx context.Context, info *driverInfo, timeout time.Duration) (*mcpConn, error) {
	m.connMu.Lock()
	defer m.connMu.Unlock()
	if m.shutdown {
		return nil, fmt.Errorf("%w: manager is shut down", errMCPClosed)
	}
	if m.conn != nil && !m.conn.broken.Load() {
		return m.conn, nil
	}
	if m.conn != nil {
		m.conn.terminate()
		m.conn = nil
	}
	conn, err := m.startMCP(ctx, info, timeout)
	if err != nil {
		return nil, err
	}
	m.conn = conn
	return conn, nil
}

// isShutdown reports whether Close has run. It must be called without holding
// connMu (callRawWithInfo invokes it outside ensureConn).
func (m *Manager) isShutdown() bool {
	m.connMu.Lock()
	defer m.connMu.Unlock()
	return m.shutdown
}

// callRawWithInfo is the MCP replacement for the old `cua-driver call`
// subprocess. Its signature and return shape are deliberately unchanged so the
// probe/snapshot/matching/error layers above it do not move.
func (m *Manager) callRawWithInfo(ctx context.Context, info *driverInfo, timeoutMs int, tool string, args map[string]any) (*callOutput, error) {
	timeout := m.opts.Timeout
	if timeoutMs > 0 {
		timeout = time.Duration(timeoutMs) * time.Millisecond
	}
	timeout = m.timeoutFor(timeout)

	// Every non-lifecycle call carries the same fixed session id. Use a copy so
	// callers can keep reusing their argument maps.
	callArgs := make(map[string]any, len(args)+1)
	for k, v := range args {
		callArgs[k] = v
	}
	if _, ok := callArgs["session"]; !ok {
		callArgs["session"] = m.session
	}

	lifecycle := isLifecycleTool(tool)
	readOnly := isReadOnlyTool(tool)
	replayed := false
	rebuilt := false
	fallbackTried := false

	for {
		conn, err := m.ensureConn(ctx, info, timeout)
		if err != nil {
			var pluginErr *Error
			if errors.As(err, &pluginErr) && pluginErr.Code == CodeTimeout {
				return nil, pluginErr
			}
			// The MCP transport could not be established at all. Preserve one
			// read-only `cua-driver call` attempt for window discovery and
			// snapshots; mutations (click/type/key/drag/scroll) never fall
			// back because their tokens cannot outlive a one-shot process.
			if !m.isShutdown() && !lifecycle && readOnly && mcpCLIFallbackTools[tool] && !fallbackTried {
				fallbackTried = true
				return m.cliCallRawWithInfo(ctx, info, timeoutMs, tool, callArgs)
			}
			return nil, pluginError(CodeUnavailable, "cua-driver MCP unavailable: "+err.Error())
		}

		out, callErr := conn.callTool(ctx, tool, callArgs, timeout)
		if callErr == nil {
			return out, nil
		}
		if errors.Is(callErr, errMCPTimeout) || errors.Is(callErr, context.DeadlineExceeded) || errors.Is(callErr, context.Canceled) {
			// A wedged connection must never poison the next call: mark it
			// suspect and kill it. The next non-lifecycle call rebuilds.
			conn.broken.Store(true)
			conn.kill()
			return nil, &Error{
				Code:   CodeTimeout,
				Detail: fmt.Sprintf("cua-driver MCP %s exceeded timeout_ms=%d", tool, timeout.Milliseconds()),
				Stderr: conn.stderrText(),
			}
		}

		var transportErr *mcpTransportError
		if !errors.As(callErr, &transportErr) {
			// Tool-level isError or JSON-RPC protocol error: no transport
			// replay. window.go inspects stale_element_token and retries the
			// click through a fresh snapshot instead.
			return out, callErr
		}

		conn.broken.Store(true)
		if lifecycle {
			return nil, pluginError(CodeUnavailable, fmt.Sprintf("cua-driver MCP transport failed during %s: %v", tool, callErr))
		}
		if !readOnly {
			// Fail closed. The request was written; the response was lost. The
			// action may already have executed, so replaying it could click or
			// type twice.
			return nil, pluginError(CodeUnavailable, fmt.Sprintf(
				"cua-driver MCP transport failed during %s; the action outcome is unknown, so it was not replayed: %v",
				tool, callErr))
		}
		if replayed || rebuilt {
			return nil, pluginError(CodeUnavailable, fmt.Sprintf(
				"cua-driver MCP transport failed during %s again after one reconnect/replay: %v", tool, callErr))
		}
		// Read-only: rebuild exactly once (start_session is replayed inside
		// ensureConn) and retry the idempotent call exactly once.
		rebuilt = true
		replayed = true
	}
}

// Close ends the logical session and then closes stdin, in that order. The
// child is reaped (or killed after a short grace period) so Talon does not
// leave a `cua-driver mcp` process behind.
func (m *Manager) Close() error {
	m.callMu.Lock()
	defer m.callMu.Unlock()

	m.connMu.Lock()
	m.shutdown = true
	conn := m.conn
	m.conn = nil
	m.connMu.Unlock()

	if conn == nil {
		return nil
	}
	if !conn.broken.Load() {
		// end_session must be sent while the transport is still open.
		_, _ = conn.callTool(context.Background(), "end_session",
			map[string]any{"session": m.session}, 3*time.Second)
	}
	conn.closeInput()
	if !conn.waitExit(2 * time.Second) {
		conn.kill()
		_ = conn.waitExit(time.Second)
	}
	conn.broken.Store(true)
	return nil
}
