package mcp

// Hub management-API client used by the MCP facade. The MCP server is a normal
// authenticated HTTP client of `talon hub`; it never reaches into hub internals.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// HubError is a hub-reported failure (connection, HTTP status or protocol
// object). Body is the JSON object that should be echoed to the MCP caller.
type HubError struct {
	Code    string
	Message string
	Status  int
	Body    map[string]any
}

func (e *HubError) Error() string {
	if e == nil {
		return ""
	}
	return e.Code + ": " + e.Message
}

// Client calls the hub management API with a bearer token.
type Client struct {
	Base  string
	Token string
	HTTP  *http.Client
}

// NewClient normalizes the base URL and creates an HTTP client without a fixed
// timeout: every call derives its deadline from the tool's timeout_ms.
func NewClient(base, token string) *Client {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base != "" && !strings.Contains(base, "://") {
		base = "http://" + base
	}
	return &Client{Base: base, Token: token, HTTP: &http.Client{}}
}

func (c *Client) endpoint(path string) string { return c.Base + path }

// Nodes returns GET /nodes as decoded objects. The hub answers with an array.
func (c *Client) Nodes(ctx context.Context) ([]map[string]any, error) {
	var out []map[string]any
	if err := c.do(ctx, http.MethodGet, "/nodes", nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []map[string]any{}
	}
	return out, nil
}

// Invoke performs POST /invoke (synchronous execution).
func (c *Client) Invoke(ctx context.Context, body map[string]any) (map[string]any, error) {
	return c.postObject(ctx, "/invoke", body)
}

// ExecStart performs POST /exec/start (asynchronous / interactive execution).
func (c *Client) ExecStart(ctx context.Context, body map[string]any) (map[string]any, error) {
	return c.postObject(ctx, "/exec/start", body)
}

// ExecLog performs GET /exec/{id}/log?offset=N. Mapping a missing execution to
// EXEC_NOT_FOUND is an MCP-level rule (MCP.md §5), not a hub change.
func (c *Client) ExecLog(ctx context.Context, execID string, offset int) (map[string]any, error) {
	if offset < 0 {
		offset = 0
	}
	path := "/exec/" + url.PathEscape(execID) + "/log?offset=" + strconv.Itoa(offset)
	out, err := c.getObject(ctx, path)
	if err != nil {
		var he *HubError
		if errors.As(err, &he) && (he.Status == http.StatusNotFound || he.Code == "NOT_FOUND") {
			body := map[string]any{"ok": false, "code": "EXEC_NOT_FOUND", "message": he.Message}
			return nil, &HubError{
				Code: "EXEC_NOT_FOUND", Message: he.Message, Status: he.Status, Body: body,
			}
		}
		return nil, err
	}
	return out, nil
}

func (c *Client) getObject(ctx context.Context, path string) (map[string]any, error) {
	var out map[string]any
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

func (c *Client) postObject(ctx context.Context, path string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	if err := c.do(ctx, http.MethodPost, path, body, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

func (c *Client) do(ctx context.Context, method, path string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return newHubError("INTERNAL", "cannot encode hub request: "+err.Error(), 0)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint(path), body)
	if err != nil {
		return newHubError("HUB_UNREACHABLE", err.Error(), 0)
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		// Never echo the request (it carries the bearer token); err.Error()
		// only contains the URL and the transport failure.
		return newHubError("HUB_UNREACHABLE", err.Error(), 0)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return newHubError("HUB_UNREACHABLE", err.Error(), resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return parseHubHTTPError(resp.StatusCode, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return newHubError("INTERNAL", "hub returned invalid JSON: "+err.Error(), resp.StatusCode)
		}
	}
	// Defensive: a 2xx body can still be a protocol failure. /invoke uses
	// "ok":false for a non-zero exit without a code; that must not be treated
	// as an error, so only a body that also carries a code is mapped.
	if m, ok := out.(*map[string]any); ok && m != nil && *m != nil {
		if okValue, present := (*m)["ok"].(bool); present && !okValue {
			if code := stringOf((*m)["code"]); code != "" {
				return &HubError{
					Code:    code,
					Message: stringOf((*m)["message"]),
					Status:  resp.StatusCode,
					Body:    *m,
				}
			}
		}
	}
	return nil
}

func newHubError(code, message string, status int) *HubError {
	return &HubError{
		Code:    code,
		Message: message,
		Status:  status,
		Body:    map[string]any{"ok": false, "code": code, "message": message},
	}
}

func parseHubHTTPError(status int, raw []byte) error {
	var obj map[string]any
	_ = json.Unmarshal(raw, &obj)

	code, message := "", ""
	if obj != nil {
		code = stringOf(obj["code"])
		message = stringOf(obj["message"])
		// /exec/* mirrors the error in a nested object; accept either shape.
		if nested, ok := obj["error"].(map[string]any); ok {
			if code == "" {
				code = stringOf(nested["code"])
			}
			if message == "" {
				message = stringOf(nested["message"])
			}
		}
	}
	// 401 always means the caller's token is missing or wrong, even if a
	// proxy produced a non-standard body.
	if status == http.StatusUnauthorized {
		code = "UNAUTHORIZED"
	}
	if code == "" {
		code = "INTERNAL"
	}
	if message == "" {
		message = fmt.Sprintf("hub returned HTTP %d", status)
	}
	if obj == nil {
		obj = map[string]any{"ok": false, "code": code, "message": message}
	}
	return &HubError{Code: code, Message: message, Status: status, Body: obj}
}

// ---------------------------------------------------------------- value helpers

func stringOf(v any) string {
	s, _ := v.(string)
	return s
}

func intOf(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i)
		}
	}
	return 0
}

func boolOf(v any) bool {
	b, _ := v.(bool)
	return b
}

func compactJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(data)
}
