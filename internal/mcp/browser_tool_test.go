package mcp

// talon_browser 工具契约（批次 2：把 browser.cdp 接到 MCP 出口）。
// 主 agent 编写，实现方不许改这个文件。
//
// 参数形状对齐 OpenClaw 的 `browser action=... kind=... ref=...`，
// 内部映射到 Talon 的七个原语 op。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type browserCall struct {
	Action string
	Host   string
	Params map[string]any
}

type fakeBrowserHub struct {
	mu    sync.Mutex
	calls []browserCall
	reply string
}

func newFakeBrowserHub(t *testing.T) (*fakeBrowserHub, *httptest.Server) {
	t.Helper()
	f := &fakeBrowserHub{reply: `{"op":"targets","targets":[{"id":"P1","url":"https://e.com/","title":"E","type":"page"}]}`}
	mux := http.NewServeMux()
	mux.HandleFunc("/invoke", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		params, _ := body["params"].(map[string]any)
		f.mu.Lock()
		f.calls = append(f.calls, browserCall{
			Action: str(body["action"]),
			Host:   str(body["host"]),
			Params: params,
		})
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"exec_id": "e_1", "ok": true, "exit_code": 0,
			"output": f.reply, "duration_ms": 3,
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeBrowserHub) last(t *testing.T) browserCall {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		t.Fatal("hub 没收到任何调用")
	}
	return f.calls[len(f.calls)-1]
}

func newBrowserServer(t *testing.T, hubURL string) *Server {
	t.Helper()
	return New(Config{Hub: hubURL, Token: "tln_test"})
}

func TestBrowserToolIsInCatalog(t *testing.T) {
	var found *Tool
	for _, tool := range builtinTools() {
		if tool.Name == "talon_browser" {
			found = tool
		}
	}
	if found == nil {
		t.Fatal("tools/list 里没有 talon_browser")
	}
	if found.Description == "" {
		t.Fatal("talon_browser 缺 description")
	}
	props, _ := found.InputSchema["properties"].(map[string]any)
	if props == nil {
		t.Fatal("talon_browser 缺 inputSchema.properties")
	}
	for _, key := range []string{"host", "action"} {
		if _, ok := props[key]; !ok {
			t.Fatalf("inputSchema 缺 %q", key)
		}
	}
}

// OpenClaw 的 `action=open` 映射到 Talon 的 navigate。
func TestBrowserToolOpenMapsToNavigate(t *testing.T) {
	f, srv := newFakeBrowserHub(t)
	s := newBrowserServer(t, srv.URL)

	res := callTool(t, s, "talon_browser", map[string]any{
		"action": "open", "url": "https://example.com/x",
	})
	if res["isError"] == true {
		t.Fatalf("open 报错：%v", res)
	}
	call := f.last(t)
	if call.Action != "browser.cdp" {
		t.Fatalf("后端 action = %q，期望 browser.cdp", call.Action)
	}
	if call.Params["op"] != "navigate" {
		t.Fatalf("op = %v，期望 navigate", call.Params["op"])
	}
	if call.Params["url"] != "https://example.com/x" {
		t.Fatalf("url = %v", call.Params["url"])
	}
}

// OpenClaw 的 `action=act kind=click ref=...` 映射到 click。
func TestBrowserToolActClick(t *testing.T) {
	f, srv := newFakeBrowserHub(t)
	s := newBrowserServer(t, srv.URL)

	res := callTool(t, s, "talon_browser", map[string]any{
		"action": "act", "kind": "click", "ref": "12",
	})
	if res["isError"] == true {
		t.Fatalf("act/click 报错：%v", res)
	}
	p := f.last(t).Params
	if p["op"] != "click" {
		t.Fatalf("op = %v，期望 click", p["op"])
	}
	if str(p["ref"]) != "12" {
		t.Fatalf("ref = %v", p["ref"])
	}
}

func TestBrowserToolActType(t *testing.T) {
	f, srv := newFakeBrowserHub(t)
	s := newBrowserServer(t, srv.URL)

	callTool(t, s, "talon_browser", map[string]any{
		"action": "act", "kind": "type", "ref": "5", "text": "你好",
	})
	p := f.last(t).Params
	if p["op"] != "type" || str(p["ref"]) != "5" || p["text"] != "你好" {
		t.Fatalf("type 映射不对：%v", p)
	}
}

func TestBrowserToolSnapshotAndScreenshot(t *testing.T) {
	f, srv := newFakeBrowserHub(t)
	s := newBrowserServer(t, srv.URL)

	callTool(t, s, "talon_browser", map[string]any{"action": "snapshot"})
	if f.last(t).Params["op"] != "snapshot" {
		t.Fatalf("snapshot 映射不对：%v", f.last(t).Params)
	}

	callTool(t, s, "talon_browser", map[string]any{"action": "screenshot", "format": "png"})
	p := f.last(t).Params
	if p["op"] != "screenshot" || p["format"] != "png" {
		t.Fatalf("screenshot 映射不对：%v", p)
	}
}

// tabs / list 都映射到 targets。
func TestBrowserToolTabsMapsToTargets(t *testing.T) {
	f, srv := newFakeBrowserHub(t)
	s := newBrowserServer(t, srv.URL)

	for _, action := range []string{"tabs", "list"} {
		callTool(t, s, "talon_browser", map[string]any{"action": action})
		if f.last(t).Params["op"] != "targets" {
			t.Fatalf("%s 应映射到 targets，实际 %v", action, f.last(t).Params["op"])
		}
	}
}

// 未知 action 和 act 缺 kind 都要明确报错，不能静默发出去。
func TestBrowserToolRejectsBadArgs(t *testing.T) {
	f, srv := newFakeBrowserHub(t)
	s := newBrowserServer(t, srv.URL)

	res := callTool(t, s, "talon_browser", map[string]any{"action": "teleport"})
	if res["isError"] != true {
		t.Fatalf("未知 action 应报错，得到 %v", res)
	}

	res = callTool(t, s, "talon_browser", map[string]any{"action": "act"})
	if res["isError"] != true {
		t.Fatalf("act 缺 kind 应报错，得到 %v", res)
	}

	f.mu.Lock()
	n := len(f.calls)
	f.mu.Unlock()
	if n != 0 {
		t.Fatalf("参数错误时不该请求 hub，实际发了 %d 次", n)
	}
}

// host 要原样透传，默认 local。
func TestBrowserToolPassesHost(t *testing.T) {
	f, srv := newFakeBrowserHub(t)
	s := newBrowserServer(t, srv.URL)

	callTool(t, s, "talon_browser", map[string]any{"action": "snapshot", "host": "n_abc"})
	if f.last(t).Host != "n_abc" {
		t.Fatalf("host = %q", f.last(t).Host)
	}

	callTool(t, s, "talon_browser", map[string]any{"action": "snapshot"})
	if f.last(t).Host != "local" {
		t.Fatalf("默认 host = %q，期望 local", f.last(t).Host)
	}
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return strings.Trim(string(b), `"`)
}
