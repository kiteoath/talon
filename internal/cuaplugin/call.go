package cuaplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// callOutput is a tolerant view of cua-driver's MCP tool result. The CLI emits
// {content:[...], structuredContent:{...}, isError:bool}; older wrappers or a
// direct structured payload are accepted too.
type callOutput struct {
	Raw      string
	Payload  map[string]any
	All      map[string]any
	Text     string
	Images   []string
	IsError  bool
	Code     string
	Message  string
	Stderr   string
	ParseErr error
}

// cliCallRawWithInfo is the one-shot `cua-driver call <tool> <json>` fallback
// used only when the MCP transport cannot be established and only for
// read-only window discovery / get_window_state. Element tokens minted here
// are intentionally not reusable: the process exits and the daemon drops its
// snapshot, which is exactly why this is not the main path.
func (m *Manager) cliCallRawWithInfo(ctx context.Context, info *driverInfo, timeoutMs int, tool string, args map[string]any) (*callOutput, error) {
	if !mcpCLIFallbackTools[tool] {
		return nil, pluginError(CodeUnavailable,
			"cua-driver MCP is unavailable and "+tool+" is not allowed on the one-shot CLI fallback")
	}
	timeout := m.opts.Timeout
	if timeoutMs > 0 {
		timeout = time.Duration(timeoutMs) * time.Millisecond
	}
	timeout = m.timeoutFor(timeout)
	payload, err := json.Marshal(args)
	if err != nil {
		return nil, fmt.Errorf("cannot encode cua-driver %s args: %w", tool, err)
	}
	res := m.run(ctx, timeout, info.exePath, "call", tool, string(payload))
	out := parseCallOutput(res.stdout, res.stderr)
	if res.timedOut {
		stderr := snippet(res.stderr)
		return out, &Error{
			Code:   CodeTimeout,
			Detail: fmt.Sprintf("cua-driver call %s exceeded timeout_ms=%d", tool, timeout.Milliseconds()),
			Stderr: stderr,
		}
	}
	if res.err != nil {
		msg := ""
		if out != nil {
			msg = out.Message
			out.IsError = true
		}
		if msg == "" {
			msg = firstNonEmpty(snippet(res.stderr), snippet(res.stdout), res.err.Error())
		}
		if out != nil && out.Code == "" {
			if strings.Contains(strings.ToLower(msg), "stale") {
				out.Code = "stale_element_token"
			}
		}
		return out, fmt.Errorf("cua-driver %s failed: %s", tool, msg)
	}
	if out == nil {
		return nil, fmt.Errorf("cua-driver %s returned no output", tool)
	}
	if out.ParseErr != nil {
		return out, fmt.Errorf("cua-driver %s returned invalid JSON: %v", tool, out.ParseErr)
	}
	if out.IsError {
		msg := out.Message
		if msg == "" {
			msg = out.Code
		}
		if msg == "" {
			msg = "tool reported isError"
		}
		return out, fmt.Errorf("cua-driver %s: %s", tool, msg)
	}
	return out, nil
}

func parseCallOutput(stdout, stderr []byte) *callOutput {
	out := &callOutput{
		Raw:    strings.TrimSpace(string(stdout)),
		Stderr: snippet(stderr),
	}
	if out.Raw == "" {
		return out
	}
	var value any
	if err := decodeJSON([]byte(out.Raw), &value); err != nil {
		// Some builds prepend a banner/warning. Try the first JSON object.
		if start := strings.IndexAny(out.Raw, "{["); start >= 0 {
			var retry any
			if err2 := decodeJSON([]byte(out.Raw[start:]), &retry); err2 == nil {
				value = retry
				out.Raw = out.Raw[start:]
			} else {
				out.ParseErr = err
				return out
			}
		} else {
			out.ParseErr = err
			return out
		}
	}

	top, ok := value.(map[string]any)
	if !ok {
		if items, ok := value.([]any); ok {
			top = map[string]any{"items": items}
		} else {
			out.ParseErr = errors.New("top-level JSON is not an object or array")
			return out
		}
	}
	out.All = top
	out.Payload = top

	if raw, ok := lookup(top, "structuredContent", "structured_content", "structured"); ok {
		switch sc := raw.(type) {
		case map[string]any:
			out.Payload = sc
		case string:
			var decoded any
			if err := decodeJSON([]byte(sc), &decoded); err == nil {
				if m, ok := decoded.(map[string]any); ok {
					out.Payload = m
				}
			}
		}
	}

	if blocks, ok := lookup(top, "content"); ok {
		if list, ok := blocks.([]any); ok {
			var texts []string
			for _, block := range list {
				m, ok := block.(map[string]any)
				if !ok {
					continue
				}
				typ := lowerString(m["type"])
				switch typ {
				case "text":
					if text := stringValue(m["text"]); text != "" {
						texts = append(texts, text)
					}
				case "image":
					if data := stringValue(m["data"]); data != "" {
						out.Images = append(out.Images, data)
					}
				}
			}
			out.Text = strings.TrimSpace(strings.Join(texts, "\n"))
		}
	}

	out.IsError = boolField(top, "isError") || boolField(top, "is_error") ||
		boolField(out.Payload, "isError") || boolField(out.Payload, "is_error")
	out.Code = firstNonEmpty(
		stringField(out.Payload, "code", "error_code"),
		stringField(top, "code", "error_code"),
	)
	if out.Code == "" {
		if nested, ok := out.Payload["error"].(map[string]any); ok {
			out.Code = firstNonEmpty(stringField(nested, "code", "error_code"))
		}
	}
	out.Message = firstNonEmpty(
		extractMessage(out.Payload),
		extractMessage(top),
		out.Text,
		out.Stderr,
	)
	return out
}

func extractMessage(m map[string]any) string {
	if m == nil {
		return ""
	}
	for _, key := range []string{"message", "detail", "reason"} {
		if v := stringValue(m[key]); v != "" {
			return v
		}
	}
	switch v := m["error"].(type) {
	case string:
		if v != "" {
			return v
		}
	case map[string]any:
		if msg := extractMessage(v); msg != "" {
			return msg
		}
	}
	return ""
}

func isStale(out *callOutput, err error) bool {
	if out != nil {
		text := strings.ToLower(out.Code + "\n" + out.Message + "\n" + out.Text + "\n" + out.Raw)
		if strings.Contains(text, "stale") || strings.Contains(text, "generation_mismatch") {
			return true
		}
		if len(invalidatedSnapshotIDs(out.All)) > 0 {
			return true
		}
	}
	if err != nil {
		text := strings.ToLower(err.Error())
		return strings.Contains(text, "stale") || strings.Contains(text, "generation_mismatch")
	}
	return false
}

func invalidatedSnapshotIDs(v any) []string {
	var out []string
	var walk func(any)
	walk = func(node any) {
		switch n := node.(type) {
		case map[string]any:
			for key, value := range n {
				if strings.EqualFold(key, "invalidated_snapshot_ids") {
					if list, ok := value.([]any); ok {
						for _, item := range list {
							if s, ok := item.(string); ok && s != "" {
								out = append(out, s)
							}
						}
					}
				}
				walk(value)
			}
		case []any:
			for _, item := range n {
				walk(item)
			}
		}
	}
	walk(v)
	return out
}

// mapCallError converts an internal call failure into one of the five new
// error codes. Stale errors are handled by the click retry loop before this is
// called.
func mapCallError(tool string, out *callOutput, err error) error {
	if err == nil {
		return nil
	}
	var ce *Error
	if errors.As(err, &ce) {
		return ce
	}
	text := strings.ToLower(err.Error())
	if out != nil {
		text += " " + strings.ToLower(out.Text+" "+out.Message+" "+out.Stderr)
	}
	if strings.Contains(text, "daemon is not running") ||
		strings.Contains(text, "daemon not running") ||
		strings.Contains(text, "daemon isn't running") {
		return pluginError(CodeUnavailable, "cua-driver daemon is not running")
	}
	detail := fmt.Sprintf("cua-driver %s failed: %s", tool, err.Error())
	if out != nil && out.Stderr != "" {
		detail += "; stderr: " + out.Stderr
	}
	return pluginError(CodeUnavailable, detail)
}

// ------------------------------------------------------------------ helpers

func decodeJSON(data []byte, v any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return decoder.Decode(v)
}

func lookup(m map[string]any, keys ...string) (any, bool) {
	if m == nil {
		return nil, false
	}
	for _, key := range keys {
		if v, ok := m[key]; ok {
			return v, true
		}
	}
	return nil, false
}

func stringField(m map[string]any, keys ...string) string {
	v, ok := lookup(m, keys...)
	if !ok {
		return ""
	}
	return stringValue(v)
}

func boolField(m map[string]any, keys ...string) bool {
	v, ok := lookup(m, keys...)
	if !ok {
		return false
	}
	switch b := v.(type) {
	case bool:
		return b
	case string:
		return strings.EqualFold(strings.TrimSpace(b), "true")
	}
	return false
}

func stringValue(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case json.Number:
		return s.String()
	case float64:
		if s == float64(int64(s)) {
			return fmt.Sprintf("%d", int64(s))
		}
		return fmt.Sprintf("%v", s)
	case int:
		return fmt.Sprintf("%d", s)
	case int64:
		return fmt.Sprintf("%d", s)
	}
	return ""
}

func lowerString(v any) string {
	return strings.ToLower(strings.TrimSpace(stringValue(v)))
}

func intValue(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	case string:
		var i int
		if _, err := fmt.Sscanf(strings.TrimSpace(n), "%d", &i); err == nil {
			return i, true
		}
	}
	return 0, false
}
