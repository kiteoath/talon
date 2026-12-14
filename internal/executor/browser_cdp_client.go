package executor

// browser.cdp 的传输层：Chromium 的调试端口由两半组成——
//   - HTTP：GET /json/list 发现页面目标，拿 webSocketDebuggerUrl；
//   - WebSocket：页面级 JSON-RPC，发 {id,method,params}，收 {id,result|error}，
//     以及没有 id 的事件帧（Page.loadEventFired 等）。
//
// 这里刻意不做连接池：每次 browser.cdp 调用都是临时连一次、用完即关。
// 浏览器可能重启、页面可能被关，跨调用的长连接只会把失效状态带进下一次调用。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

const (
	cdpDefaultEndpoint = "http://127.0.0.1:9222"

	cdpHTTPTimeout  = 10 * time.Second
	cdpDialTimeout  = 10 * time.Second
	cdpCallTimeout  = 20 * time.Second
	cdpWriteTimeout = 10 * time.Second
	cdpMaxListBytes = 4 << 20
)

// 对外错误码。jsonResult 会把 error.Error() 原样写进 {"error": "..."}，
// 所以每个错误串都必须以这些前缀开头。
const (
	cdpCodeUnreachable = "CDP_UNREACHABLE"
	cdpCodeNoTarget    = "CDP_NO_TARGET"
	cdpCodeError       = "CDP_ERROR"
	cdpCodeBadParams   = "BAD_PARAMS"
)

func cdpErrorf(code, format string, args ...any) error {
	return fmt.Errorf("%s: %s", code, fmt.Sprintf(format, args...))
}

func cdpBadParams(format string, args ...any) error {
	return cdpErrorf(cdpCodeBadParams, format, args...)
}

// cdpTarget 是 /json/list 的一项。只保留对外暴露和连必需的字段。
type cdpTarget struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	Title                string `json:"title"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

func cdpListTargets(ctx context.Context, endpoint string) ([]cdpTarget, error) {
	ctx, cancel := context.WithTimeout(ctx, cdpHTTPTimeout)
	defer cancel()

	listURL := strings.TrimRight(endpoint, "/") + "/json/list"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
	if err != nil {
		return nil, cdpErrorf(cdpCodeUnreachable, "GET %s: %v", listURL, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, cdpErrorf(cdpCodeUnreachable, "GET %s: %v", listURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// 读掉一点响应体，方便连接复用；内容本身不对外暴露。
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, cdpErrorf(cdpCodeUnreachable, "GET %s: HTTP %d", listURL, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, cdpMaxListBytes))
	if err != nil {
		return nil, cdpErrorf(cdpCodeUnreachable, "GET %s: read body: %v", listURL, err)
	}
	var targets []cdpTarget
	if err := json.Unmarshal(body, &targets); err != nil {
		// 端口上不是 CDP，或返回了 /json/version 之类的对象。
		return nil, cdpErrorf(cdpCodeUnreachable, "GET %s: invalid target list: %v", listURL, err)
	}
	return targets, nil
}

// cdpPickTarget 按任务约定只认 type == "page" 的目标：browser target
// （type == "browser"）的 WebSocket 不能直接执行 Page/Input 域命令，
// service_worker / iframe 也不是用户看到的那个页面。
func cdpPickTarget(targets []cdpTarget, targetID string) (cdpTarget, error) {
	if targetID != "" {
		for _, t := range targets {
			if t.Type == "page" && t.ID == targetID && t.WebSocketDebuggerURL != "" {
				return t, nil
			}
		}
		return cdpTarget{}, cdpErrorf(cdpCodeNoTarget,
			"target %q is not a page target with webSocketDebuggerUrl", targetID)
	}
	for _, t := range targets {
		if t.Type == "page" && t.WebSocketDebuggerURL != "" {
			return t, nil
		}
	}
	return cdpTarget{}, cdpErrorf(cdpCodeNoTarget,
		"no page target with webSocketDebuggerUrl in /json/list")
}

type cdpSession struct {
	target cdpTarget
	client *cdpClient
}

func openCDPSession(ctx context.Context, endpoint, targetID string) (*cdpSession, error) {
	targets, err := cdpListTargets(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	target, err := cdpPickTarget(targets, targetID)
	if err != nil {
		return nil, err
	}
	client, err := cdpDial(ctx, target.WebSocketDebuggerURL)
	if err != nil {
		return nil, err
	}
	return &cdpSession{target: target, client: client}, nil
}

func (s *cdpSession) close() {
	if s != nil && s.client != nil {
		s.client.close()
	}
}

func cdpDial(ctx context.Context, wsURL string) (*cdpClient, error) {
	ctx, cancel := context.WithTimeout(ctx, cdpDialTimeout)
	defer cancel()

	dialer := websocket.Dialer{HandshakeTimeout: cdpDialTimeout}
	conn, resp, err := dialer.DialContext(ctx, wsURL, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, cdpErrorf(cdpCodeUnreachable, "dial %s: %v", wsURL, err)
	}
	return &cdpClient{conn: conn}, nil
}

type cdpEvent struct {
	method string
	params json.RawMessage
}

type cdpClient struct {
	conn   *websocket.Conn
	nextID int64
	// events 缓存 call 在等待自己的响应期间读到的事件帧。navigate 需要
	// Page.loadEventFired，但它可能先于/晚于 Page.navigate 的响应到达。
	events []cdpEvent
}

type cdpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data"`
}

type cdpMessage struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *cdpRPCError    `json:"error"`
}

func (c *cdpClient) close() {
	if c == nil || c.conn == nil {
		return
	}
	_ = c.conn.Close()
	c.conn = nil
}

func (c *cdpClient) clearEvents() {
	c.events = nil
}

// call 发一条 JSON-RPC 命令并读到它的响应。读到的事件帧先放进 events，
// 由 waitEvent 消费；id 不匹配的响应直接忽略（本连接不会并发发命令）。
func (c *cdpClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if params == nil {
		params = map[string]any{}
	}
	c.nextID++
	id := c.nextID
	payload, err := json.Marshal(map[string]any{
		"id":     id,
		"method": method,
		"params": params,
	})
	if err != nil {
		return nil, cdpErrorf(cdpCodeError, "%s: encode params: %v", method, err)
	}

	deadline := time.Now().Add(cdpCallTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if !time.Now().Before(deadline) {
		return nil, cdpErrorf(cdpCodeUnreachable, "%s: context deadline exceeded", method)
	}

	writeDeadline := time.Now().Add(cdpWriteTimeout)
	if writeDeadline.After(deadline) {
		writeDeadline = deadline
	}
	_ = c.conn.SetWriteDeadline(writeDeadline)
	if err := c.conn.WriteMessage(websocket.TextMessage, payload); err != nil {
		return nil, cdpErrorf(cdpCodeUnreachable, "write %s: %v", method, err)
	}

	for {
		_ = c.conn.SetReadDeadline(deadline)
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			return nil, cdpErrorf(cdpCodeUnreachable, "read %s reply: %v", method, err)
		}
		var msg cdpMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			// 调试端口上偶尔混入非 JSON 帧不值得让整次调用失败；继续等响应，
			// 最终仍受 deadline 约束。
			continue
		}
		if msg.ID == 0 {
			if msg.Method != "" {
				c.events = append(c.events, cdpEvent{method: msg.Method, params: msg.Params})
			}
			continue
		}
		if msg.ID != id {
			continue
		}
		if msg.Error != nil {
			return nil, cdpErrorf(cdpCodeError, "%s: %s", method, cdpRPCErrorMessage(msg.Error))
		}
		return msg.Result, nil
	}
}

func cdpRPCErrorMessage(e *cdpRPCError) string {
	if e == nil {
		return "unknown CDP error"
	}
	if msg := strings.TrimSpace(e.Message); msg != "" {
		return msg
	}
	if data := strings.TrimSpace(e.Data); data != "" {
		return data
	}
	return fmt.Sprintf("CDP error %d", e.Code)
}

// waitEvent 等一个方法名匹配的事件。命中 events 缓存直接返回；否则继续
// 读连接。超时返回 (false, nil)——navigate 在慢站上要降级而不是失败。
//
// 注意：SetReadDeadline 超时后 gorilla/websocket 连接即不可再用，调用方
// （navigate）在收到 false 后必须关掉本连接再重连。
func (c *cdpClient) waitEvent(ctx context.Context, method string, timeout time.Duration) (bool, error) {
	for i, e := range c.events {
		if e.method == method {
			c.events = append(c.events[:i], c.events[i+1:]...)
			return true, nil
		}
	}

	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	for {
		if !time.Now().Before(deadline) {
			return false, nil
		}
		_ = c.conn.SetReadDeadline(deadline)
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			if cdpIsTimeout(err) {
				return false, nil
			}
			return false, cdpErrorf(cdpCodeUnreachable, "read event %s: %v", method, err)
		}
		var msg cdpMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if msg.Method == "" {
			// 没有 method 的帧不是事件（可能是某条命令的响应）；本连接
			// 按设计没有并发在途命令，忽略即可。
			continue
		}
		if msg.ID == 0 {
			if msg.Method == method {
				return true, nil
			}
			c.events = append(c.events, cdpEvent{method: msg.Method, params: msg.Params})
		}
	}
}

func cdpIsTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
