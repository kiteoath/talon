package mcp

// MCP server core: JSON-RPC dispatch, result shaping, output limits and error
// mapping. The transport (stdio) lives in stdio.go; tool schemas and handlers
// live in tools.go.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"talon/internal/protocol"
)

// ProtocolVersion is the MCP revision this server implements.
const ProtocolVersion = "2025-06-18"

// Config is the runtime configuration derived from `talon mcp` flags.
type Config struct {
	Hub       string
	Token     string
	Session   string
	TimeoutMS int
	MaxOutput int
	Disabled  map[string]bool
}

// Server answers MCP requests and proxies tool calls to the hub.
type Server struct {
	cfg    Config
	client *Client
	tools  []*Tool
	byName map[string]*Tool
}

// New builds a server. Defaults match MCP.md §1 so a Config with only Hub and
// Token set is still usable.
func New(cfg Config) *Server {
	if cfg.Session == "" {
		cfg.Session = "mcp"
	}
	if cfg.TimeoutMS <= 0 {
		cfg.TimeoutMS = 30_000
	}
	if cfg.MaxOutput <= 0 {
		cfg.MaxOutput = 1 << 20
	}
	if cfg.Disabled == nil {
		cfg.Disabled = map[string]bool{}
	}
	s := &Server{cfg: cfg, client: NewClient(cfg.Hub, cfg.Token)}
	s.tools = builtinTools()
	s.byName = make(map[string]*Tool, len(s.tools))
	for _, t := range s.tools {
		s.byName[t.Name] = t
	}
	return s
}

// rpcRequest is one inbound JSON-RPC message. ID is raw so numeric and string
// ids are echoed byte-for-byte.
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Content is one MCP content item. Text is a pointer so an image item omits
// "text" while an empty text result still serializes as {"type":"text","text":""}.
type Content struct {
	Type     string  `json:"type"`
	Text     *string `json:"text,omitempty"`
	Data     string  `json:"data,omitempty"`
	MimeType string  `json:"mimeType,omitempty"`
}

// CallResult is the tools/call result object from MCP.md §4.
type CallResult struct {
	Content           []Content      `json:"content"`
	StructuredContent map[string]any `json:"structuredContent"`
	IsError           bool           `json:"isError"`
}

func textContent(s string) Content {
	return Content{Type: "text", Text: &s}
}

func imageContent(data, mimeType string) Content {
	return Content{Type: "image", Data: data, MimeType: mimeType}
}

// Handle processes one newline-delimited JSON-RPC message. It returns nil for
// notifications (messages without an id), which must never be answered.
func (s *Server) Handle(ctx context.Context, line []byte) *rpcResponse {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return nil
	}
	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return rpcFailure(nil, -32700, "Parse error")
	}
	hasID := len(req.ID) > 0
	if req.Method == "" {
		if hasID {
			return rpcFailure(req.ID, -32600, "Invalid Request")
		}
		return nil
	}
	if !hasID {
		// JSON-RPC notifications never get a response, including unknown
		// notifications/initialized variants.
		return nil
	}

	result, rerr := s.dispatch(ctx, req.Method, req.Params)
	if rerr != nil {
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rerr}
	}
	return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result}
}

func rpcFailure(id json.RawMessage, code int, message string) *rpcResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: message},
	}
}

func (s *Server) dispatch(ctx context.Context, method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "initialize":
		return s.initialize(params), nil
	case "notifications/initialized":
		return map[string]any{}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return s.listTools(), nil
	case "tools/call":
		return s.callTool(ctx, params)
	default:
		return nil, &rpcError{Code: -32601, Message: "Method not found: " + method}
	}
}

func (s *Server) initialize(params json.RawMessage) map[string]any {
	version := ProtocolVersion
	if len(params) > 0 {
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if err := json.Unmarshal(params, &p); err == nil && strings.TrimSpace(p.ProtocolVersion) != "" {
			// Echo the client's version verbatim (MCP.md §2).
			version = p.ProtocolVersion
		}
	}
	return map[string]any{
		"protocolVersion": version,
		"serverInfo": map[string]any{
			"name":    "talon",
			"version": protocol.Version,
		},
		"capabilities": map[string]any{"tools": map[string]any{}},
	}
}

func (s *Server) listTools() map[string]any {
	list := make([]*Tool, 0, len(s.tools))
	for _, t := range s.tools {
		if s.cfg.Disabled[t.Name] {
			continue
		}
		list = append(list, t)
	}
	return map[string]any{"tools": list}
}

func (s *Server) callTool(ctx context.Context, params json.RawMessage) (any, *rpcError) {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: "Invalid params: " + err.Error()}
		}
	}
	if strings.TrimSpace(p.Name) == "" {
		return nil, &rpcError{Code: -32602, Message: "Invalid params: tools/call requires name"}
	}
	tool := s.byName[p.Name]
	if tool == nil {
		return nil, &rpcError{Code: -32602, Message: "Invalid params: unknown tool " + p.Name}
	}
	if p.Arguments == nil {
		p.Arguments = map[string]any{}
	}

	start := time.Now()
	result := s.runTool(ctx, tool, p.Arguments)
	log.Printf("talon mcp: tool=%s duration_ms=%d is_error=%v code=%s",
		tool.Name, time.Since(start).Milliseconds(), result.IsError, resultCode(result))
	return result, nil
}

func resultCode(r *CallResult) string {
	if r == nil || r.StructuredContent == nil {
		return ""
	}
	return stringOf(r.StructuredContent["code"])
}

func (s *Server) runTool(ctx context.Context, tool *Tool, args map[string]any) *CallResult {
	// Disabled wins over validation: MCP.md §7 requires the specific
	// TOOL_DISABLED code even if the caller omitted arguments.
	if s.cfg.Disabled[tool.Name] {
		return s.resultError("TOOL_DISABLED", "tool is disabled: "+tool.Name)
	}
	for _, key := range tool.Required {
		v, ok := args[key]
		if !ok || v == nil {
			return s.invalidParams(fmt.Sprintf("%s is required", key))
		}
	}
	return s.execute(ctx, tool.Name, args)
}

// ---------------------------------------------------------------- results

func (s *Server) textResult(text string, structured map[string]any) *CallResult {
	if structured == nil {
		structured = map[string]any{}
	}
	limited, truncated := s.limitText(text)
	if truncated {
		structured["truncated"] = true
	}
	return &CallResult{
		Content:           []Content{textContent(limited)},
		StructuredContent: structured,
	}
}

func (s *Server) invalidParams(message string) *CallResult {
	return s.resultError("INVALID_PARAMS", message)
}

func (s *Server) resultError(code, message string) *CallResult {
	body := map[string]any{"ok": false, "code": code, "message": message}
	return s.errorBody(code, compactJSON(body))
}

func (s *Server) errorBody(code, text string) *CallResult {
	limited, truncated := s.limitText(text)
	structured := map[string]any{"code": code}
	if truncated {
		structured["truncated"] = true
	}
	return &CallResult{
		Content:           []Content{textContent(limited)},
		StructuredContent: structured,
		IsError:           true,
	}
}

// hubErrorResult maps a client-side failure to MCP.md §5. Hub bodies are echoed
// verbatim (compact) so callers see code, message and detail.
func (s *Server) hubErrorResult(err error) *CallResult {
	var he *HubError
	if errors.As(err, &he) {
		body := he.Body
		if body == nil {
			body = map[string]any{"ok": false, "code": he.Code, "message": he.Message}
		}
		return s.errorBody(he.Code, compactJSON(body))
	}
	return s.resultError("INTERNAL", err.Error())
}

// limitText enforces --max-output on text results. The cut is moved back to a
// UTF-8 rune boundary so a multi-byte character is never split.
func (s *Server) limitText(text string) (string, bool) {
	limit := s.cfg.MaxOutput
	if limit <= 0 || len(text) <= limit {
		return text, false
	}
	cut := limit
	for cut > 0 && cut < len(text) && !utf8.RuneStart(text[cut]) {
		cut--
	}
	removed := len(text) - cut
	return text[:cut] + fmt.Sprintf("\n… [truncated %d bytes]", removed), true
}

// ---------------------------------------------------------------- arg helpers

func stringArg(args map[string]any, key, def string) (string, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return def, nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string", key)
	}
	return s, nil
}

func intArg(args map[string]any, key string, def int) (int, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return def, nil
	}
	switch n := v.(type) {
	case int:
		return n, nil
	case int64:
		return int(n), nil
	case float64:
		if n != float64(int(n)) {
			return 0, fmt.Errorf("%s must be an integer", key)
		}
		return int(n), nil
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, fmt.Errorf("%s must be an integer", key)
		}
		return int(i), nil
	default:
		return 0, fmt.Errorf("%s must be an integer", key)
	}
}

func boolArg(args map[string]any, key string, def bool) (bool, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return def, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("%s must be a boolean", key)
	}
	return b, nil
}
