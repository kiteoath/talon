package mcp

// talon_browser 的错误码透传 + 截图返回形态契约（批次 2 补充）。
// 主 agent 编写，实现方不许改。
//
// 节点把错误写成 "CODE: 细节"（如 CDP_NO_TARGET: nope）。MCP 层必须把 CODE
// 提到 structuredContent.code —— 压成 INTERNAL 的话，调用方分不清
// 「没有页面目标」和「内部故障」，排障全靠猜。

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBrowserErrorCodePassThrough(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = body
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"exec_id": "e", "ok": false, "exit_code": 1,
			"output":      `{"error":"CDP_NO_TARGET: nope"}`,
			"duration_ms": 1,
		})
	}))
	defer srv.Close()

	s := New(Config{Hub: srv.URL, Token: "t"})
	res := callTool(t, s, "talon_browser", map[string]any{
		"action": "act", "kind": "click", "ref": 12,
		"endpoint": "http://127.0.0.1:1", "target_id": "T",
	})
	if res["isError"] != true {
		t.Fatalf("应报错：%v", res)
	}
	if code := resultStructured(t, res)["code"]; code != "CDP_NO_TARGET" {
		t.Fatalf("code = %v，期望 CDP_NO_TARGET（不许压成 INTERNAL）", code)
	}

	params, _ := got["params"].(map[string]any)
	if params["ref"] != "12" || params["op"] != "click" {
		t.Fatalf("ref/op 映射不对：%v", params)
	}
	if params["endpoint"] != "http://127.0.0.1:1" || params["target_id"] != "T" {
		t.Fatalf("endpoint/target_id 没透传：%v", params)
	}
}

func TestBrowserScreenshotReturnsImageContent(t *testing.T) {
	// 1x1 PNG 头足够让实现解析出尺寸
	png := []byte{
		0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n',
		0, 0, 0, 13, 'I', 'H', 'D', 'R',
		0, 0, 0, 1, 0, 0, 0, 1, 8, 6, 0, 0, 0, 0x1f, 0x15, 0xc4, 0x89,
	}
	b64 := base64.StdEncoding.EncodeToString(png)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out, _ := json.Marshal(map[string]any{
			"op": "screenshot", "format": "png", "data": b64,
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"exec_id": "e", "ok": true, "exit_code": 0,
			"output": string(out), "duration_ms": 1,
		})
	}))
	defer srv.Close()

	s := New(Config{Hub: srv.URL, Token: "t"})
	res := callTool(t, s, "talon_browser", map[string]any{"action": "screenshot"})
	if res["isError"] == true {
		t.Fatalf("截图报错：%v", res)
	}

	content, _ := res["content"].([]any)
	var sawImage bool
	for _, item := range content {
		m, _ := item.(map[string]any)
		if m["type"] != "image" {
			continue
		}
		sawImage = true
		if m["data"] != b64 {
			t.Fatalf("image data 与节点返回的不一致")
		}
		if m["mimeType"] != "image/png" {
			t.Fatalf("mimeType = %v，期望 image/png", m["mimeType"])
		}
	}
	if !sawImage {
		t.Fatalf("content 里没有 image 项：%v", content)
	}
}
