package mcp

// Tool dispatch and hub-action mapping, following MCP.md §3–§6.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// ---------------------------------------------------------------- dispatch

func (s *Server) execute(ctx context.Context, name string, args map[string]any) *CallResult {
	switch name {
	case "talon_nodes":
		return s.toolNodes(ctx)
	case "talon_sys_info":
		return s.toolSysInfo(ctx, args)
	case "talon_exec":
		return s.toolExec(ctx, args)
	case "talon_exec_log":
		return s.toolExecLog(ctx, args)
	case "talon_fs_list":
		return s.toolFSList(ctx, args)
	case "talon_fs_read":
		return s.toolFSRead(ctx, args)
	case "talon_fs_write":
		return s.toolFSWrite(ctx, args)
	case "talon_screenshot":
		return s.toolScreenshot(ctx, args)
	case "talon_computer":
		return s.toolComputer(ctx, args)
	case "talon_browser":
		return s.toolBrowser(ctx, args)
	case "talon_process":
		return s.toolProcess(ctx, args)
	case "talon_notify":
		return s.toolNotify(ctx, args)
	default:
		// callTool already rejects unknown names; this is defensive.
		return s.invalidParams("unknown tool: " + name)
	}
}

func (s *Server) requestContext(ctx context.Context, timeoutMS int) (context.Context, context.CancelFunc) {
	base := timeoutMS
	if base <= 0 {
		base = s.cfg.TimeoutMS
	}
	if base <= 0 {
		base = 30_000
	}
	// MCP.md §4: tool timeout plus 20s of margin for hub/transport overhead.
	return context.WithTimeout(ctx, time.Duration(base)*time.Millisecond+20*time.Second)
}

func (s *Server) wireTimeout(timeoutMS int) int {
	if timeoutMS <= 0 {
		return s.cfg.TimeoutMS
	}
	return timeoutMS
}

// invokeResponse runs one non-exec capability through POST /invoke and returns
// the raw hub response, its decoded output text, and an MCP error result on
// transport/executor failure. It is the shared core of invokeOutput; the
// browser tool also inspects the top-level ok flag.
func (s *Server) invokeResponse(ctx context.Context, host, action string, params map[string]any, timeoutMS int) (map[string]any, string, *CallResult) {
	rctx, cancel := s.requestContext(ctx, timeoutMS)
	defer cancel()

	body := map[string]any{
		"host":       host,
		"action":     action,
		"params":     params,
		"timeout_ms": s.wireTimeout(timeoutMS),
		"session":    s.cfg.Session,
	}
	resp, err := s.client.Invoke(rctx, body)
	if err != nil {
		return nil, "", s.hubErrorResult(err)
	}
	out := stringOf(resp["output"])
	if intOf(resp["exit_code"]) != 0 {
		return resp, out, s.execFailureResult(out)
	}
	return resp, out, nil
}

// invokeOutput runs one non-exec capability through POST /invoke and returns
// the decoded payload, its raw text, and an MCP error result on failure.
func (s *Server) invokeOutput(ctx context.Context, host, action string, params map[string]any, timeoutMS int) (map[string]any, string, *CallResult) {
	_, out, fail := s.invokeResponse(ctx, host, action, params, timeoutMS)
	if fail != nil {
		return nil, out, fail
	}
	var payload map[string]any
	if json.Unmarshal([]byte(out), &payload) == nil && payload != nil {
		return payload, out, nil
	}
	return nil, out, nil
}

// execFailureResult turns an executor-level {"error":...} (exit code 1) into a
// tool error. MCP.md §5 does not name this source, so documented codes are
// reused: INVALID_PARAMS for validation errors, the ALL_CAPS token for known
// failures (DESKTOP_LOCKED, ...), INTERNAL otherwise.
func (s *Server) execFailureResult(output string) *CallResult {
	code := "INTERNAL"
	message := strings.TrimSpace(output)

	var obj map[string]any
	if json.Unmarshal([]byte(output), &obj) == nil && obj != nil {
		if e := stringOf(obj["error"]); e != "" {
			message = e
		} else if c := stringOf(obj["code"]); c != "" {
			code = c
			if m := stringOf(obj["message"]); m != "" {
				message = m
			}
		}
	}
	lower := strings.ToLower(message)
	// 执行器把错误写成 "CODE: 细节" 的形态（CDP_NO_TARGET: nope、
	// LEASE_HELD: session busy…）。不把冒号前的 token 提出来，具体错误
	// 会被压成 INTERNAL，调用方就分不清「没有页面目标」和「内部故障」。
	if idx := strings.Index(message, ":"); idx > 0 {
		if token := strings.TrimSpace(message[:idx]); isErrorToken(token) {
			code = token
		}
	}
	switch {
	case isErrorToken(message):
		code = message
	case strings.HasPrefix(lower, "invalid params"),
		strings.Contains(lower, " is required"),
		strings.Contains(lower, "required"),
		strings.Contains(lower, "must be"),
		strings.Contains(lower, "unknown encoding"),
		strings.HasPrefix(lower, "bad "):
		code = "INVALID_PARAMS"
	}
	body := map[string]any{"ok": false, "code": code, "message": message}
	return s.errorBody(code, compactJSON(body))
}

func isErrorToken(s string) bool {
	if len(s) < 3 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------- tools

func (s *Server) toolNodes(ctx context.Context) *CallResult {
	rctx, cancel := s.requestContext(ctx, 0)
	defer cancel()
	nodes, err := s.client.Nodes(rctx)
	if err != nil {
		return s.hubErrorResult(err)
	}
	visible := make([]map[string]any, 0, len(nodes))
	online := 0
	for _, n := range nodes {
		if stringOf(n["status"]) == "rejected" {
			continue
		}
		visible = append(visible, n)
		if boolOf(n["online"]) {
			online++
		}
	}
	summary := fmt.Sprintf("%d nodes, %d online", len(visible), online)
	return s.textResult(compactJSON(visible), map[string]any{"summary": summary})
}

func (s *Server) toolSysInfo(ctx context.Context, args map[string]any) *CallResult {
	host, err := stringArg(args, "host", "local")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	payload, text, fail := s.invokeOutput(ctx, host, "sys.info", map[string]any{}, 0)
	if fail != nil {
		return fail
	}
	if payload == nil {
		return s.textResult(text, map[string]any{})
	}
	return s.textResult(compactJSON(payload), payload)
}

func (s *Server) toolExec(ctx context.Context, args map[string]any) *CallResult {
	host, err := stringArg(args, "host", "local")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	command, err := stringArg(args, "command", "")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	if strings.TrimSpace(command) == "" {
		return s.invalidParams("command is required")
	}
	timeoutMS, err := intArg(args, "timeout_ms", s.cfg.TimeoutMS)
	if err != nil {
		return s.invalidParams(err.Error())
	}
	if timeoutMS < 0 || timeoutMS > 3_600_000 {
		return s.invalidParams("timeout_ms must be between 0 and 3600000")
	}
	cwd, err := stringArg(args, "cwd", "")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	pty, err := boolArg(args, "pty", false)
	if err != nil {
		return s.invalidParams(err.Error())
	}
	async, err := boolArg(args, "async", false)
	if err != nil {
		return s.invalidParams(err.Error())
	}

	params := map[string]any{"command": command, "timeout_ms": timeoutMS}
	if cwd != "" {
		params["cwd"] = cwd
	}
	if pty {
		params["pty"] = true
	}

	if async || pty {
		rctx, cancel := s.requestContext(ctx, timeoutMS)
		defer cancel()
		resp, err := s.client.ExecStart(rctx, map[string]any{
			"host":       host,
			"action":     "shell.exec",
			"params":     params,
			"timeout_ms": timeoutMS,
			"session":    s.cfg.Session,
		})
		if err != nil {
			return s.hubErrorResult(err)
		}
		execID := stringOf(resp["exec_id"])
		out := map[string]any{"exec_id": execID, "async": true}
		return s.textResult(compactJSON(out), out)
	}

	rctx, cancel := s.requestContext(ctx, timeoutMS)
	defer cancel()
	resp, err := s.client.Invoke(rctx, map[string]any{
		"host":       host,
		"action":     "shell.exec",
		"params":     params,
		"timeout_ms": timeoutMS,
		"session":    s.cfg.Session,
	})
	if err != nil {
		return s.hubErrorResult(err)
	}
	structured := map[string]any{
		"exec_id":     stringOf(resp["exec_id"]),
		"exit_code":   intOf(resp["exit_code"]),
		"duration_ms": intOf(resp["duration_ms"]),
		"truncated":   false,
	}
	// A non-zero exit code is NOT a tool error (MCP.md §6/§8 item 5).
	return s.textResult(stringOf(resp["output"]), structured)
}

func (s *Server) toolExecLog(ctx context.Context, args map[string]any) *CallResult {
	execID, err := stringArg(args, "exec_id", "")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	if strings.TrimSpace(execID) == "" {
		return s.invalidParams("exec_id is required")
	}
	offset, err := intArg(args, "offset", 0)
	if err != nil {
		return s.invalidParams(err.Error())
	}
	if offset < 0 {
		return s.invalidParams("offset must be >= 0")
	}

	rctx, cancel := s.requestContext(ctx, 0)
	defer cancel()
	resp, err := s.client.ExecLog(rctx, execID, offset)
	if err != nil {
		return s.hubErrorResult(err)
	}

	var text strings.Builder
	next := offset
	if chunks, ok := resp["chunks"].([]any); ok {
		for _, raw := range chunks {
			chunk, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if seq := intOf(chunk["seq"]); seq+1 > next {
				next = seq + 1
			}
			if data := stringOf(chunk["data"]); data != "" {
				if decoded, derr := base64.StdEncoding.DecodeString(data); derr == nil {
					text.Write(decoded)
				}
			}
		}
	}
	structured := map[string]any{
		"exited":      boolOf(resp["exited"]),
		"code":        intOf(resp["code"]),
		"next_offset": next,
	}
	return s.textResult(text.String(), structured)
}

func (s *Server) toolFSList(ctx context.Context, args map[string]any) *CallResult {
	host, err := stringArg(args, "host", "local")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	path, err := stringArg(args, "path", "")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	payload, text, fail := s.invokeOutput(ctx, host, "fs.list", map[string]any{"path": path}, 0)
	if fail != nil {
		return fail
	}
	if payload == nil {
		return s.textResult(text, map[string]any{})
	}
	return s.textResult(compactJSON(payload), payload)
}

func (s *Server) toolFSRead(ctx context.Context, args map[string]any) *CallResult {
	host, err := stringArg(args, "host", "local")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	path, err := stringArg(args, "path", "")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	offset, err := intArg(args, "offset", 0)
	if err != nil {
		return s.invalidParams(err.Error())
	}
	limit, err := intArg(args, "limit", 0)
	if err != nil {
		return s.invalidParams(err.Error())
	}
	if offset < 0 || limit < 0 {
		return s.invalidParams("offset and limit must be >= 0")
	}

	payload, text, fail := s.invokeOutput(ctx, host, "fs.read", map[string]any{
		"path": path, "offset": offset, "limit": limit,
	}, 0)
	if fail != nil {
		return fail
	}
	if payload == nil {
		return s.textResult(text, map[string]any{})
	}
	structured := make(map[string]any, len(payload)+1)
	for k, v := range payload {
		structured[k] = v
	}
	if data, ok := payload["data"]; ok {
		if decoded, derr := base64.StdEncoding.DecodeString(stringOf(data)); derr == nil {
			// verify-mcp.py (and human readers) expect the decoded text here;
			// the hub's base64 field stays untouched in text/structured.data.
			structured["content"] = string(decoded)
		}
	}
	return s.textResult(compactJSON(payload), structured)
}

func (s *Server) toolFSWrite(ctx context.Context, args map[string]any) *CallResult {
	host, err := stringArg(args, "host", "local")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	path, err := stringArg(args, "path", "")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	content, err := stringArg(args, "content", "")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	encoding, err := stringArg(args, "encoding", "")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	appendMode, err := boolArg(args, "append", false)
	if err != nil {
		return s.invalidParams(err.Error())
	}
	mkdirs, err := boolArg(args, "mkdirs", false)
	if err != nil {
		return s.invalidParams(err.Error())
	}

	params := map[string]any{
		"path": path, "content": content, "append": appendMode, "mkdirs": mkdirs,
	}
	if encoding != "" {
		params["encoding"] = encoding
	}
	payload, text, fail := s.invokeOutput(ctx, host, "fs.write", params, 0)
	if fail != nil {
		return fail
	}
	if payload == nil {
		return s.textResult(text, map[string]any{})
	}
	return s.textResult(compactJSON(payload), payload)
}

func (s *Server) toolScreenshot(ctx context.Context, args map[string]any) *CallResult {
	host, err := stringArg(args, "host", "local")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	format, err := stringArg(args, "format", "png")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	switch format {
	case "png", "jpeg":
	default:
		return s.invalidParams("format must be png or jpeg")
	}
	maxWidth, err := intArg(args, "max_width", 0)
	if err != nil {
		return s.invalidParams(err.Error())
	}
	if maxWidth < 0 {
		return s.invalidParams("max_width must be >= 0")
	}
	quality, err := intArg(args, "quality", 80)
	if err != nil {
		return s.invalidParams(err.Error())
	}
	if quality < 1 || quality > 100 {
		return s.invalidParams("quality must be between 1 and 100")
	}

	payload, _, fail := s.invokeOutput(ctx, host, "screen.snapshot", map[string]any{
		"format": format, "max_width": maxWidth, "quality": quality,
	}, 0)
	if fail != nil {
		return fail
	}
	if payload == nil {
		return s.resultError("INTERNAL", "hub returned no screenshot payload")
	}
	data := stringOf(payload["data"])
	if data == "" {
		return s.resultError("INTERNAL", "hub returned an empty screenshot")
	}
	actualFormat := stringOf(payload["format"])
	if actualFormat == "" {
		actualFormat = format
	}
	mime := "image/png"
	if actualFormat == "jpeg" {
		mime = "image/jpeg"
	}
	width, height, size := intOf(payload["width"]), intOf(payload["height"]), intOf(payload["bytes"])
	summary := fmt.Sprintf("%dx%d %d", width, height, size)
	return &CallResult{
		Content: []Content{
			imageContent(data, mime),
			textContent(summary),
		},
		StructuredContent: map[string]any{
			"width": width, "height": height, "format": actualFormat,
			"scaled": boolOf(payload["scaled"]), "bytes": size,
		},
		IsError: false,
	}
}

func (s *Server) toolComputer(ctx context.Context, args map[string]any) *CallResult {
	host, err := stringArg(args, "host", "local")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	action, err := stringArg(args, "action", "")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	action = strings.ToLower(strings.TrimSpace(action))

	params := map[string]any{"action": action}
	switch action {
	case "click":
		if !hasArg(args, "x") || !hasArg(args, "y") {
			return s.invalidParams("click requires x and y")
		}
		x, xerr := intArg(args, "x", 0)
		y, yerr := intArg(args, "y", 0)
		if xerr != nil {
			return s.invalidParams(xerr.Error())
		}
		if yerr != nil {
			return s.invalidParams(yerr.Error())
		}
		params["x"], params["y"] = x, y
	case "type":
		if !hasArg(args, "text") {
			return s.invalidParams("type requires text")
		}
		text, terr := stringArg(args, "text", "")
		if terr != nil {
			return s.invalidParams(terr.Error())
		}
		params["text"] = text
	case "key":
		key, kerr := stringArg(args, "key", "")
		if kerr != nil {
			return s.invalidParams(kerr.Error())
		}
		if strings.TrimSpace(key) == "" {
			return s.invalidParams("key requires a non-empty key")
		}
		params["keys"] = key
	case "scroll":
		direction, derr := stringArg(args, "direction", "")
		if derr != nil {
			return s.invalidParams(derr.Error())
		}
		amount, aerr := intArg(args, "amount", 0)
		if aerr != nil {
			return s.invalidParams(aerr.Error())
		}
		if direction == "" && !hasArg(args, "amount") {
			return s.invalidParams("scroll requires direction or amount")
		}
		switch strings.ToLower(direction) {
		case "":
			// amount is the signed delta
		case "up":
			amount = absInt(amount)
			if amount == 0 {
				amount = 1
			}
		case "down":
			amount = -absInt(amount)
			if amount == 0 {
				amount = -1
			}
		default:
			return s.invalidParams("direction must be up or down")
		}
		if amount == 0 {
			return s.invalidParams("scroll amount must not be 0")
		}
		params["delta"] = amount
		if hasArg(args, "x") != hasArg(args, "y") {
			return s.invalidParams("scroll x and y must be supplied together or both omitted")
		}
		if hasArg(args, "x") {
			x, xerr := intArg(args, "x", 0)
			y, yerr := intArg(args, "y", 0)
			if xerr != nil {
				return s.invalidParams(xerr.Error())
			}
			if yerr != nil {
				return s.invalidParams(yerr.Error())
			}
			params["x"], params["y"] = x, y
		}
	case "drag":
		if !hasArg(args, "x") || !hasArg(args, "y") || !hasArg(args, "to_x") || !hasArg(args, "to_y") {
			return s.invalidParams("drag requires x, y, to_x and to_y")
		}
		fx, e1 := intArg(args, "x", 0)
		fy, e2 := intArg(args, "y", 0)
		tx, e3 := intArg(args, "to_x", 0)
		ty, e4 := intArg(args, "to_y", 0)
		for _, e := range []error{e1, e2, e3, e4} {
			if e != nil {
				return s.invalidParams(e.Error())
			}
		}
		params["from_x"], params["from_y"] = fx, fy
		params["to_x"], params["to_y"] = tx, ty
	default:
		return s.invalidParams("action must be click, type, key, scroll or drag")
	}

	payload, text, fail := s.invokeOutput(ctx, host, "computer.act", params, 0)
	if fail != nil {
		return fail
	}
	if payload == nil {
		return s.textResult(text, map[string]any{})
	}
	return s.textResult(compactJSON(payload), payload)
}

func (s *Server) toolProcess(ctx context.Context, args map[string]any) *CallResult {
	host, err := stringArg(args, "host", "local")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	action, err := stringArg(args, "action", "")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	action = strings.ToLower(strings.TrimSpace(action))

	var capability string
	params := map[string]any{}
	switch action {
	case "start":
		command, cerr := stringArg(args, "command", "")
		if cerr != nil {
			return s.invalidParams(cerr.Error())
		}
		if strings.TrimSpace(command) == "" {
			return s.invalidParams("command is required for process start")
		}
		cwd, cerr := stringArg(args, "cwd", "")
		if cerr != nil {
			return s.invalidParams(cerr.Error())
		}
		capability = "process.start"
		params["command"] = command
		if cwd != "" {
			params["cwd"] = cwd
		}
	case "list":
		capability = "process.list"
	case "log":
		processID, perr := stringArg(args, "process_id", "")
		if perr != nil {
			return s.invalidParams(perr.Error())
		}
		if strings.TrimSpace(processID) == "" {
			return s.invalidParams("process_id is required for process log")
		}
		offset, oerr := intArg(args, "offset", 0)
		if oerr != nil {
			return s.invalidParams(oerr.Error())
		}
		if offset < 0 {
			return s.invalidParams("offset must be >= 0")
		}
		capability = "process.log"
		params["process_id"] = processID
		params["offset"] = offset
	case "kill":
		processID, perr := stringArg(args, "process_id", "")
		if perr != nil {
			return s.invalidParams(perr.Error())
		}
		if strings.TrimSpace(processID) == "" {
			return s.invalidParams("process_id is required for process kill")
		}
		capability = "process.kill"
		params["process_id"] = processID
	default:
		return s.invalidParams("action must be start, list, log or kill")
	}

	payload, text, fail := s.invokeOutput(ctx, host, capability, params, 0)
	if fail != nil {
		return fail
	}
	if payload == nil {
		return s.textResult(text, map[string]any{})
	}
	switch action {
	case "start":
		// MCP.md §3.3: {"process_id":"p_x"}.
		out := map[string]any{"process_id": payload["process_id"]}
		return s.textResult(compactJSON(out), out)
	case "list":
		// MCP.md §3.3: an array of {process_id, command, pid, running, started_at}.
		rawList, _ := payload["processes"].([]any)
		processes := make([]map[string]any, 0, len(rawList))
		for _, raw := range rawList {
			proc, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			processes = append(processes, map[string]any{
				"process_id": proc["process_id"],
				"command":    proc["command"],
				"pid":        intOf(proc["pid"]),
				"running":    boolOf(proc["running"]),
				"started_at": intOf(proc["started_at"]),
			})
		}
		return s.textResult(compactJSON(processes), map[string]any{"processes": processes})
	case "log":
		// MCP.md §3.3: chunks + next_offset + exited.
		chunks, ok := payload["chunks"]
		if !ok || chunks == nil {
			chunks = []any{}
		}
		out := map[string]any{
			"chunks":      chunks,
			"next_offset": intOf(payload["next_offset"]),
			"exited":      !boolOf(payload["running"]),
		}
		return s.textResult(compactJSON(out), out)
	default: // kill
		out := map[string]any{"ok": boolOf(payload["ok"])}
		return s.textResult(compactJSON(out), out)
	}
}

func (s *Server) toolNotify(ctx context.Context, args map[string]any) *CallResult {
	host, err := stringArg(args, "host", "local")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	title, err := stringArg(args, "title", "")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	body, err := stringArg(args, "body", "")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	kind, err := stringArg(args, "type", "")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	if strings.TrimSpace(title) == "" {
		return s.invalidParams("title is required")
	}
	if strings.TrimSpace(body) == "" {
		return s.invalidParams("body is required")
	}

	params := map[string]any{"title": title, "body": body}
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "short":
		params["duration"] = "short"
	case "long":
		params["duration"] = "long"
	case "silent":
		params["sound"] = false
	}

	payload, text, fail := s.invokeOutput(ctx, host, "notify", params, 0)
	if fail != nil {
		return fail
	}
	if payload == nil {
		return s.textResult(text, map[string]any{})
	}
	return s.textResult(compactJSON(payload), payload)
}

// ---------------------------------------------------------------- browser

// toolBrowser exposes browser.cdp through an OpenClaw-shaped surface:
// action=... kind=... ref=..., mapped onto Talon's seven CDP primitives.
func (s *Server) toolBrowser(ctx context.Context, args map[string]any) *CallResult {
	host, err := stringArg(args, "host", "local")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	action, err := stringArg(args, "action", "")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	action = strings.ToLower(strings.TrimSpace(action))

	endpoint, err := stringArg(args, "endpoint", "")
	if err != nil {
		return s.invalidParams(err.Error())
	}
	targetID, err := stringArg(args, "target_id", "")
	if err != nil {
		return s.invalidParams(err.Error())
	}

	params := map[string]any{}
	switch action {
	case "tabs", "list":
		params["op"] = "targets"
	case "open", "navigate":
		url, uerr := stringArg(args, "url", "")
		if uerr != nil {
			return s.invalidParams(uerr.Error())
		}
		if strings.TrimSpace(url) == "" {
			return s.invalidParams("url is required for " + action)
		}
		params["op"] = "navigate"
		params["url"] = url
	case "snapshot":
		params["op"] = "snapshot"
		if hasArg(args, "max_chars") {
			maxChars, merr := intArg(args, "max_chars", 0)
			if merr != nil {
				return s.invalidParams(merr.Error())
			}
			if maxChars < 0 {
				return s.invalidParams("max_chars must be >= 0")
			}
			params["max_chars"] = maxChars
		}
	case "screenshot":
		format, ferr := stringArg(args, "format", "png")
		if ferr != nil {
			return s.invalidParams(ferr.Error())
		}
		format = strings.ToLower(strings.TrimSpace(format))
		if format == "" {
			format = "png"
		}
		switch format {
		case "png", "jpeg":
		default:
			return s.invalidParams("format must be png or jpeg")
		}
		params["op"] = "screenshot"
		params["format"] = format
		if hasArg(args, "quality") {
			quality, qerr := intArg(args, "quality", 80)
			if qerr != nil {
				return s.invalidParams(qerr.Error())
			}
			if quality < 1 || quality > 100 {
				return s.invalidParams("quality must be between 1 and 100")
			}
			params["quality"] = quality
		}
	case "evaluate":
		expression, eerr := stringArg(args, "expression", "")
		if eerr != nil {
			return s.invalidParams(eerr.Error())
		}
		if strings.TrimSpace(expression) == "" {
			return s.invalidParams("expression is required for evaluate")
		}
		params["op"] = "evaluate"
		params["expression"] = expression
	case "act":
		kind, kerr := stringArg(args, "kind", "")
		if kerr != nil {
			return s.invalidParams(kerr.Error())
		}
		kind = strings.ToLower(strings.TrimSpace(kind))
		switch kind {
		case "click", "type":
		case "":
			return s.invalidParams("kind is required for act (click or type)")
		default:
			return s.invalidParams("kind must be click or type")
		}
		ref, rerr := browserRef(args)
		if rerr != nil {
			return s.invalidParams(rerr.Error())
		}
		if kind == "click" {
			params["op"] = "click"
			params["ref"] = ref
			break
		}
		text, terr := stringArg(args, "text", "")
		if terr != nil {
			return s.invalidParams(terr.Error())
		}
		if text == "" {
			return s.invalidParams("text is required for act kind=type")
		}
		params["op"] = "type"
		params["ref"] = ref
		params["text"] = text
	default:
		return s.invalidParams("action must be tabs, open, navigate, snapshot, screenshot, evaluate or act")
	}

	if endpoint != "" {
		params["endpoint"] = endpoint
	}
	if targetID != "" {
		params["target_id"] = targetID
	}

	if action == "screenshot" {
		return s.browserScreenshot(ctx, host, params)
	}

	resp, text, fail := s.invokeResponse(ctx, host, "browser.cdp", params, 0)
	if fail != nil {
		return fail
	}
	if ok, present := resp["ok"].(bool); present && !ok {
		return s.browserFailure(resp, text)
	}
	var payload map[string]any
	if json.Unmarshal([]byte(text), &payload) == nil && payload != nil {
		return s.textResult(compactJSON(payload), payload)
	}
	return s.textResult(text, map[string]any{})
}

// browserRef accepts both snapshot-style strings ("12") and JSON numbers (12)
// and always forwards a string, which the node side accepts.
func browserRef(args map[string]any) (string, error) {
	v, ok := args["ref"]
	if !ok || v == nil {
		return "", fmt.Errorf("ref is required for act")
	}
	switch n := v.(type) {
	case string:
		if strings.TrimSpace(n) == "" {
			return "", fmt.Errorf("ref is required for act")
		}
		return strings.TrimSpace(n), nil
	case json.Number:
		return n.String(), nil
	case int:
		return strconv.Itoa(n), nil
	case int64:
		return strconv.FormatInt(n, 10), nil
	case float64:
		if n == math.Trunc(n) {
			return strconv.FormatInt(int64(n), 10), nil
		}
		return strconv.FormatFloat(n, 'f', -1, 64), nil
	default:
		return fmt.Sprint(v), nil
	}
}

// browserFailure maps an ok=false response that did not carry a non-zero exit
// code. The body follows the same shape as execFailureResult.
func (s *Server) browserFailure(resp map[string]any, output string) *CallResult {
	if strings.TrimSpace(output) != "" {
		return s.execFailureResult(output)
	}
	code := stringOf(resp["code"])
	if code == "" {
		code = "INTERNAL"
	}
	message := stringOf(resp["message"])
	if message == "" {
		message = "browser.cdp failed"
	}
	return s.resultError(code, message)
}

// browserScreenshot turns the node's base64 payload into MCP image content plus
// a text summary, mirroring toolScreenshot.
func (s *Server) browserScreenshot(ctx context.Context, host string, params map[string]any) *CallResult {
	resp, text, fail := s.invokeResponse(ctx, host, "browser.cdp", params, 0)
	if fail != nil {
		return fail
	}
	if ok, present := resp["ok"].(bool); present && !ok {
		return s.browserFailure(resp, text)
	}

	var payload map[string]any
	if json.Unmarshal([]byte(text), &payload) != nil || payload == nil {
		return s.resultError("INTERNAL", "hub returned no browser screenshot payload")
	}
	data := stringOf(payload["data"])
	if data == "" {
		return s.resultError("INTERNAL", "hub returned an empty browser screenshot")
	}

	actualFormat := strings.ToLower(strings.TrimSpace(stringOf(payload["format"])))
	if actualFormat == "" {
		actualFormat = stringOf(params["format"])
	}
	mime := "image/png"
	if actualFormat == "jpeg" {
		mime = "image/jpeg"
	}

	raw, decodeErr := base64.StdEncoding.DecodeString(data)
	size := intOf(payload["bytes"])
	if size <= 0 {
		if decodeErr == nil {
			size = len(raw)
		} else {
			size = len(data)
		}
	}
	width, height := intOf(payload["width"]), intOf(payload["height"])
	if width <= 0 || height <= 0 {
		width, height = browserImageSize(raw, actualFormat)
	}

	summary := fmt.Sprintf("%dx%d %d", width, height, size)
	return &CallResult{
		Content: []Content{
			imageContent(data, mime),
			textContent(summary),
		},
		StructuredContent: map[string]any{
			"width": width, "height": height, "format": actualFormat, "bytes": size,
		},
		IsError: false,
	}
}

// browserImageSize reads the pixel dimensions from a PNG/JPEG header without
// pulling in an image-decoding dependency. Unknown data yields 0x0.
func browserImageSize(raw []byte, format string) (int, int) {
	switch format {
	case "png":
		return pngSize(raw)
	case "jpeg":
		return jpegSize(raw)
	}
	return 0, 0
}

func pngSize(b []byte) (int, int) {
	if len(b) < 24 || string(b[:8]) != "\x89PNG\r\n\x1a\n" || string(b[12:16]) != "IHDR" {
		return 0, 0
	}
	width := int(b[16])<<24 | int(b[17])<<16 | int(b[18])<<8 | int(b[19])
	height := int(b[20])<<24 | int(b[21])<<16 | int(b[22])<<8 | int(b[23])
	return width, height
}

func jpegSize(b []byte) (int, int) {
	if len(b) < 4 || b[0] != 0xff || b[1] != 0xd8 {
		return 0, 0
	}
	for i := 2; i+1 < len(b); {
		if b[i] != 0xff {
			i++
			continue
		}
		for i < len(b) && b[i] == 0xff {
			i++
		}
		if i >= len(b) {
			break
		}
		marker := b[i]
		i++
		// Standalone markers carry no payload length.
		if marker == 0x01 || (marker >= 0xd0 && marker <= 0xd7) {
			continue
		}
		if marker == 0xd9 || marker == 0xda {
			break
		}
		if i+1 >= len(b) {
			break
		}
		segmentLen := int(b[i])<<8 | int(b[i+1])
		if segmentLen < 2 || i+segmentLen > len(b) {
			break
		}
		if marker >= 0xc0 && marker <= 0xcf &&
			marker != 0xc4 && marker != 0xc8 && marker != 0xcc {
			if segmentLen < 7 {
				break
			}
			height := int(b[i+3])<<8 | int(b[i+4])
			width := int(b[i+5])<<8 | int(b[i+6])
			return width, height
		}
		i += segmentLen
	}
	return 0, 0
}

func hasArg(args map[string]any, key string) bool {
	v, ok := args[key]
	return ok && v != nil
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
