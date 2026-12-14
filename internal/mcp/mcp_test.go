package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeHub is a minimal management API used by the unit tests. It never listens
// on a fixed port (httptest picks a free one).
type fakeHub struct {
	t          *testing.T
	token      string
	execOutput string
	execExit   int
	server     *httptest.Server
}

func newFakeHub(t *testing.T) *fakeHub {
	t.Helper()
	f := &fakeHub{t: t, token: "tln_test_token", execOutput: "HOST\n"}
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	auth := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") != "Bearer "+f.token {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"ok": false, "code": "UNAUTHORIZED", "message": "missing or invalid bearer token",
			})
			return false
		}
		return true
	}

	mux.HandleFunc("/nodes", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		writeJSON(w, http.StatusOK, []map[string]any{
			{"id": "local", "name": "local", "platform": "windows", "online": true, "status": "approved", "caps": []string{"shell.exec"}},
			{"id": "n_bad", "name": "bad", "online": false, "status": "rejected", "caps": []string{}},
			{"id": "n2", "name": "two", "online": false, "status": "approved", "caps": []string{}},
		})
	})

	mux.HandleFunc("/invoke", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "code": "INTERNAL", "message": err.Error()})
			return
		}
		host := stringOf(body["host"])
		action := stringOf(body["action"])
		if host == "n_nope" {
			writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "code": "NODE_OFFLINE", "message": "node not found: n_nope"})
			return
		}
		var output any
		switch action {
		case "shell.exec":
			output = f.execOutput
			writeJSON(w, http.StatusOK, map[string]any{
				"exec_id": "e_1", "ok": f.execExit == 0, "exit_code": f.execExit,
				"output": output, "duration_ms": 5,
			})
			return
		case "sys.info":
			output = map[string]any{"hostname": "fake-host", "cpu": map[string]any{"cores": 4}}
		case "fs.read":
			data := base64.StdEncoding.EncodeToString([]byte("hello 世界"))
			output = map[string]any{
				"path": "x", "size": 12, "offset": 0, "data": data,
				"encoding": "base64", "truncated": false,
			}
		case "fs.write":
			output = map[string]any{"path": "x", "written": 3, "created": true}
		case "screen.snapshot":
			output = map[string]any{
				"width": 10, "height": 20, "format": "png", "scaled": false,
				"data": base64.StdEncoding.EncodeToString([]byte("png")), "bytes": 3,
			}
		case "process.start":
			output = map[string]any{"process_id": "p_1", "pid": 42, "started_at": 1700000000, "name": "echo"}
		case "process.list":
			output = map[string]any{"processes": []any{
				map[string]any{
					"process_id": "p_1", "pid": 42, "name": "echo", "command": "echo hi",
					"started_at": 1700000000, "running": true, "exit_code": nil, "log_bytes": 5,
				},
			}}
		case "process.log":
			output = map[string]any{
				"process_id": "p_1",
				"chunks": []any{
					map[string]any{"seq": 1, "stream": "stdout", "data": base64.StdEncoding.EncodeToString([]byte("hi"))},
				},
				"next_offset": 1, "running": false, "exit_code": 0, "truncated": false,
			}
		case "process.kill":
			output = map[string]any{"ok": true, "already_exited": false}
		default:
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "code": "CAP_NOT_SUPPORTED", "message": action})
			return
		}
		raw, _ := json.Marshal(output)
		writeJSON(w, http.StatusOK, map[string]any{
			"exec_id": "e_1", "ok": true, "exit_code": 0, "output": string(raw), "duration_ms": 1,
		})
	})

	mux.HandleFunc("/exec/start", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"exec_id": "e_async"})
	})

	mux.HandleFunc("/exec/e_async/log", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		offset := r.URL.Query().Get("offset")
		if offset != "" && offset != "0" {
			writeJSON(w, http.StatusOK, map[string]any{
				"exec_id": "e_async", "chunks": []any{}, "exited": true, "code": 0, "duration_ms": 9,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"exec_id": "e_async",
			"chunks": []any{
				map[string]any{"seq": 1, "stream": "stdout", "data": base64.StdEncoding.EncodeToString([]byte("he"))},
				map[string]any{"seq": 2, "stream": "stdout", "data": base64.StdEncoding.EncodeToString([]byte("llo"))},
			},
			"exited": true, "code": 0, "duration_ms": 9,
		})
	})

	mux.HandleFunc("/exec/e_missing/log", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]any{
			"ok": false, "code": "NOT_FOUND", "message": "unknown exec: e_missing",
		})
	})

	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeHub) serverFor(t *testing.T, mutate func(*Config)) *Server {
	t.Helper()
	cfg := Config{
		Hub: f.server.URL, Token: f.token, Session: "mcp",
		TimeoutMS: 30_000, MaxOutput: 1 << 20,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	return New(cfg)
}

func rpcCall(t *testing.T, s *Server, method string, params any) map[string]any {
	t.Helper()
	req := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	if params != nil {
		req["params"] = params
	}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	resp := s.Handle(context.Background(), data)
	if resp == nil {
		t.Fatalf("%s: no response", method)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	return out
}

func callTool(t *testing.T, s *Server, name string, args map[string]any) map[string]any {
	t.Helper()
	resp := rpcCall(t, s, "tools/call", map[string]any{"name": name, "arguments": args})
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("%s: expected result, got %v", name, resp)
	}
	return result
}

func resultText(t *testing.T, result map[string]any) string {
	t.Helper()
	content, ok := result["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("missing content: %v", result)
	}
	first, ok := content[0].(map[string]any)
	if !ok {
		t.Fatalf("bad content item: %v", content[0])
	}
	text, _ := first["text"].(string)
	return text
}

func resultStructured(t *testing.T, result map[string]any) map[string]any {
	t.Helper()
	structured, ok := result["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("missing structuredContent: %v", result)
	}
	return structured
}

func requireCode(t *testing.T, resp map[string]any, want int) {
	t.Helper()
	rpcErr, ok := resp["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected rpc error %d, got %v", want, resp)
	}
	if got := intOf(rpcErr["code"]); got != want {
		t.Fatalf("rpc error code = %d, want %d (%v)", got, want, resp)
	}
}

func TestInitializeAndToolsList(t *testing.T) {
	f := newFakeHub(t)
	s := f.serverFor(t, nil)

	init := rpcCall(t, s, "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "test", "version": "1"},
	})
	result := init["result"].(map[string]any)
	if result["protocolVersion"] != "2025-06-18" {
		t.Fatalf("protocolVersion = %v", result["protocolVersion"])
	}
	info := result["serverInfo"].(map[string]any)
	if info["name"] != "talon" {
		t.Fatalf("serverInfo.name = %v", info["name"])
	}
	if _, ok := result["capabilities"].(map[string]any)["tools"]; !ok {
		t.Fatalf("capabilities.tools missing: %v", result["capabilities"])
	}

	// A client-reported version is echoed verbatim.
	init = rpcCall(t, s, "initialize", map[string]any{"protocolVersion": "2024-11-05"})
	if got := init["result"].(map[string]any)["protocolVersion"]; got != "2024-11-05" {
		t.Fatalf("protocolVersion was not echoed: %v", got)
	}

	list := rpcCall(t, s, "tools/list", map[string]any{})
	tools := list["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 12 {
		t.Fatalf("tools/list returned %d tools, want 12", len(tools))
	}
	seen := map[string]bool{}
	for _, raw := range tools {
		tool := raw.(map[string]any)
		name, _ := tool["name"].(string)
		if name == "" || seen[name] {
			t.Fatalf("bad/duplicate tool name %q", name)
		}
		seen[name] = true
		if desc, _ := tool["description"].(string); desc == "" {
			t.Fatalf("%s has no description", name)
		}
		if _, ok := tool["inputSchema"].(map[string]any); !ok {
			t.Fatalf("%s has no inputSchema", name)
		}
	}
}

func TestDisabledTool(t *testing.T) {
	f := newFakeHub(t)
	s := f.serverFor(t, func(cfg *Config) {
		cfg.Disabled = map[string]bool{"talon_exec": true}
	})

	list := rpcCall(t, s, "tools/list", map[string]any{})
	tools := list["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 11 {
		t.Fatalf("disabled tools/list = %d, want 11", len(tools))
	}
	for _, raw := range tools {
		if raw.(map[string]any)["name"] == "talon_exec" {
			t.Fatal("talon_exec still listed while disabled")
		}
	}

	result := callTool(t, s, "talon_exec", map[string]any{"command": "echo x"})
	if result["isError"] != true {
		t.Fatalf("disabled call isError = %v", result["isError"])
	}
	if code := resultStructured(t, result)["code"]; code != "TOOL_DISABLED" {
		t.Fatalf("disabled code = %v", code)
	}
}

func TestExecSyncAndErrors(t *testing.T) {
	f := newFakeHub(t)
	s := f.serverFor(t, nil)

	result := callTool(t, s, "talon_exec", map[string]any{"host": "local", "command": "hostname"})
	if result["isError"] != false {
		t.Fatalf("exec isError = %v (%v)", result["isError"], result)
	}
	if got := resultText(t, result); got != "HOST\n" {
		t.Fatalf("exec text = %q", got)
	}
	structured := resultStructured(t, result)
	if intOf(structured["exit_code"]) != 0 {
		t.Fatalf("exit_code = %v", structured["exit_code"])
	}
	if structured["exec_id"] != "e_1" {
		t.Fatalf("exec_id = %v", structured["exec_id"])
	}
	if structured["truncated"] != false {
		t.Fatalf("truncated = %v", structured["truncated"])
	}

	f.execExit = 3
	result = callTool(t, s, "talon_exec", map[string]any{"host": "local", "command": "exit 3"})
	if result["isError"] != false {
		t.Fatalf("non-zero exit must not be a tool error: %v", result)
	}
	if got := intOf(resultStructured(t, result)["exit_code"]); got != 3 {
		t.Fatalf("exit_code = %d, want 3", got)
	}

	result = callTool(t, s, "talon_exec", map[string]any{"host": "n_nope", "command": "echo h!"})
	if result["isError"] != true {
		t.Fatalf("missing node isError = %v", result["isError"])
	}
	if code := resultStructured(t, result)["code"]; code != "NODE_OFFLINE" {
		t.Fatalf("missing node code = %v", code)
	}

	requireCode(t, rpcCall(t, s, "tools/call", map[string]any{"name": "nope", "arguments": map[string]any{}}), -32602)
	result = callTool(t, s, "talon_exec", map[string]any{})
	if result["isError"] != true || resultStructured(t, result)["code"] != "INVALID_PARAMS" {
		t.Fatalf("missing command result = %v", result)
	}
}

func TestAsyncExecLog(t *testing.T) {
	f := newFakeHub(t)
	s := f.serverFor(t, nil)

	result := callTool(t, s, "talon_exec", map[string]any{
		"host": "local", "command": "slow", "async": true,
	})
	structured := resultStructured(t, result)
	if structured["exec_id"] != "e_async" {
		t.Fatalf("async exec_id = %v", structured["exec_id"])
	}

	result = callTool(t, s, "talon_exec_log", map[string]any{
		"host": "local", "exec_id": "e_async", "offset": 0,
	})
	if got := resultText(t, result); got != "hello" {
		t.Fatalf("exec_log text = %q", got)
	}
	structured = resultStructured(t, result)
	if structured["exited"] != true || intOf(structured["next_offset"]) != 3 {
		t.Fatalf("exec_log structured = %v", structured)
	}

	result = callTool(t, s, "talon_exec_log", map[string]any{"exec_id": "e_missing"})
	if result["isError"] != true || resultStructured(t, result)["code"] != "EXEC_NOT_FOUND" {
		t.Fatalf("missing exec result = %v", result)
	}
}

func TestNodesAndFSCapabilities(t *testing.T) {
	f := newFakeHub(t)
	s := f.serverFor(t, nil)

	result := callTool(t, s, "talon_nodes", map[string]any{})
	var nodes []map[string]any
	if err := json.Unmarshal([]byte(resultText(t, result)), &nodes); err != nil {
		t.Fatalf("nodes text is not JSON: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("visible nodes = %d, want 2 (rejected filtered)", len(nodes))
	}
	if summary := resultStructured(t, result)["summary"]; summary != "2 nodes, 1 online" {
		t.Fatalf("summary = %v", summary)
	}

	result = callTool(t, s, "talon_fs_read", map[string]any{"host": "local", "path": "x"})
	if got := resultStructured(t, result)["content"]; got != "hello 世界" {
		t.Fatalf("fs.read content = %q", got)
	}

	result = callTool(t, s, "talon_fs_write", map[string]any{
		"host": "local", "path": "x", "content": "abc", "mkdirs": true,
	})
	if result["isError"] != false {
		t.Fatalf("fs.write isError = %v", result["isError"])
	}
	var written map[string]any
	if err := json.Unmarshal([]byte(resultText(t, result)), &written); err != nil {
		t.Fatalf("fs.write text = %q", resultText(t, result))
	}
	if intOf(written["written"]) != 3 {
		t.Fatalf("written = %v", written["written"])
	}
}

func TestScreenshotImageContent(t *testing.T) {
	f := newFakeHub(t)
	s := f.serverFor(t, nil)

	result := callTool(t, s, "talon_screenshot", map[string]any{"host": "local"})
	content := result["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("screenshot content items = %d, want 2", len(content))
	}
	image := content[0].(map[string]any)
	if image["type"] != "image" || image["mimeType"] != "image/png" || image["data"] != "cG5n" {
		t.Fatalf("image content = %v", image)
	}
	summary := content[1].(map[string]any)
	if summary["type"] != "text" || summary["text"] != "10x20 3" {
		t.Fatalf("summary content = %v", summary)
	}
	structured := resultStructured(t, result)
	if intOf(structured["width"]) != 10 || intOf(structured["height"]) != 20 {
		t.Fatalf("screenshot structured = %v", structured)
	}
}

func TestOutputLimitTruncatesText(t *testing.T) {
	f := newFakeHub(t)
	f.execOutput = "0123456789"
	s := f.serverFor(t, func(cfg *Config) { cfg.MaxOutput = 5 })

	result := callTool(t, s, "talon_exec", map[string]any{"command": "x"})
	want := "01234\n… [truncated 5 bytes]"
	if got := resultText(t, result); got != want {
		t.Fatalf("truncated text = %q, want %q", got, want)
	}
	if resultStructured(t, result)["truncated"] != true {
		t.Fatalf("structuredContent.truncated = %v", resultStructured(t, result)["truncated"])
	}
}

func TestUnauthorizedMapsToCode(t *testing.T) {
	f := newFakeHub(t)
	s := f.serverFor(t, func(cfg *Config) { cfg.Token = "wrong" })

	result := callTool(t, s, "talon_nodes", map[string]any{})
	if result["isError"] != true {
		t.Fatalf("401 isError = %v", result["isError"])
	}
	if code := resultStructured(t, result)["code"]; code != "UNAUTHORIZED" {
		t.Fatalf("401 code = %v", code)
	}
}

func TestUnreachableHub(t *testing.T) {
	// Bind and immediately close a local port so the client connection is
	// refused without depending on an external host.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	s := New(Config{Hub: "http://" + addr, Token: "t", TimeoutMS: 1000, MaxOutput: 1024})

	result := callTool(t, s, "talon_nodes", map[string]any{})
	if code := resultStructured(t, result)["code"]; result["isError"] != true || code != "HUB_UNREACHABLE" {
		t.Fatalf("unreachable result = %v (code=%v)", result, code)
	}
}

func TestProcessResultShapes(t *testing.T) {
	f := newFakeHub(t)
	s := f.serverFor(t, nil)

	var started map[string]any
	result := callTool(t, s, "talon_process", map[string]any{"action": "start", "command": "echo hi"})
	if err := json.Unmarshal([]byte(resultText(t, result)), &started); err != nil {
		t.Fatalf("process.start text: %v", err)
	}
	if len(started) != 1 || started["process_id"] != "p_1" {
		t.Fatalf("process.start shape = %v", started)
	}

	result = callTool(t, s, "talon_process", map[string]any{"action": "list"})
	var listed []map[string]any
	if err := json.Unmarshal([]byte(resultText(t, result)), &listed); err != nil {
		t.Fatalf("process.list text is not an array: %v", err)
	}
	if len(listed) != 1 || listed[0]["process_id"] != "p_1" || listed[0]["pid"] != float64(42) {
		t.Fatalf("process.list shape = %v", listed)
	}
	if _, ok := listed[0]["name"]; ok {
		t.Fatalf("process.list leaked extra fields: %v", listed[0])
	}

	result = callTool(t, s, "talon_process", map[string]any{"action": "log", "process_id": "p_1"})
	var logged map[string]any
	if err := json.Unmarshal([]byte(resultText(t, result)), &logged); err != nil {
		t.Fatalf("process.log text: %v", err)
	}
	if logged["exited"] != true || intOf(logged["next_offset"]) != 1 {
		t.Fatalf("process.log shape = %v", logged)
	}
	if _, ok := logged["process_id"]; ok {
		t.Fatalf("process.log leaked process_id: %v", logged)
	}

	result = callTool(t, s, "talon_process", map[string]any{"action": "kill", "process_id": "p_1"})
	var killed map[string]any
	if err := json.Unmarshal([]byte(resultText(t, result)), &killed); err != nil {
		t.Fatalf("process.kill text: %v", err)
	}
	if len(killed) != 1 || killed["ok"] != true {
		t.Fatalf("process.kill shape = %v", killed)
	}
}

func TestConcurrentCalls(t *testing.T) {
	f := newFakeHub(t)
	s := f.serverFor(t, nil)

	const n = 4
	done := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() {
			resp := s.Handle(context.Background(), []byte(
				`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"talon_exec","arguments":{"command":"x"}}}`))
			if resp == nil || resp.Error != nil {
				done <- fmt.Errorf("call failed: %+v", resp)
				return
			}
			done <- nil
		}()
	}
	for i := 0; i < n; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestServeEnvelope(t *testing.T) {
	f := newFakeHub(t)
	s := f.serverFor(t, nil)

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`,
		`{not json}`,
		`{"jsonrpc":"2.0","id":7,"method":"ping"}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := Serve(context.Background(), strings.NewReader(input), &out, s); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("responses = %d, want 2 (notification must be silent): %q", len(lines), out.String())
	}
	var parseErr, ping map[string]any
	for _, line := range lines {
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("stdout line is not JSON: %q", line)
		}
		if msg["id"] == nil {
			parseErr = msg
		} else if intOf(msg["id"]) == 7 {
			ping = msg
		}
	}
	if parseErr == nil || intOf(parseErr["error"].(map[string]any)["code"]) != -32700 {
		t.Fatalf("parse error response = %v", parseErr)
	}
	if ping == nil {
		t.Fatalf("ping response missing: %q", out.String())
	}

	resp := rpcCall(t, s, "no/such/method", map[string]any{})
	requireCode(t, resp, -32601)
}
