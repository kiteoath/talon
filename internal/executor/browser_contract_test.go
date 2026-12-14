package executor

// browser.cdp 契约测试（第七期）。主 agent 编写，实现方不许改这个文件。
//
// 覆盖：目标发现、导航、AX 快照、JS 求值、按 ref 点击、按 ref 输入、截图，
// 以及三类失败（连不上 / 没有页面目标 / 未知 op）。
//
// 假 CDP 服务端模拟真实 Chromium 的两半：
//   - HTTP：/json/version、/json/list
//   - WebSocket：/{id,method,params} → {id,result} 或 {id,error}

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gorilla/websocket"
)

type cdpReq struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type pageSpec struct{ ID, URL, Title string }

type fakeCDP struct {
	mu    sync.Mutex
	reqs  []cdpReq
	reply map[string]any
	errs  map[string]string
	pages []pageSpec
}

func writeJSONRaw(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func newFakeCDP(t *testing.T) (*fakeCDP, *httptest.Server) {
	t.Helper()
	f := &fakeCDP{
		reply: map[string]any{},
		errs:  map[string]string{},
		pages: []pageSpec{{ID: "P1", URL: "https://example.com/", Title: "Example"}},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/json/version", func(w http.ResponseWriter, r *http.Request) {
		writeJSONRaw(w, map[string]any{
			"Browser":              "Chrome/999.0",
			"webSocketDebuggerUrl": "ws://" + r.Host + "/devtools/browser/BR",
		})
	})
	mux.HandleFunc("/json/list", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		pages := append([]pageSpec{}, f.pages...)
		f.mu.Unlock()
		out := make([]map[string]any, 0, len(pages))
		for _, p := range pages {
			out = append(out, map[string]any{
				"id":                   p.ID,
				"type":                 "page",
				"url":                  p.URL,
				"title":                p.Title,
				"webSocketDebuggerUrl": "ws://" + r.Host + "/devtools/page/" + p.ID,
			})
		}
		writeJSONRaw(w, out)
	})
	mux.HandleFunc("/devtools/", f.serveWS)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeCDP) serveWS(w http.ResponseWriter, r *http.Request) {
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	c, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer c.Close()
	for {
		var req cdpReq
		if err := c.ReadJSON(&req); err != nil {
			return
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, req)
		reply, hasReply := f.reply[req.Method]
		errMsg, hasErr := f.errs[req.Method]
		f.mu.Unlock()

		switch {
		case hasErr:
			_ = c.WriteJSON(map[string]any{
				"id":    req.ID,
				"error": map[string]any{"code": -32000, "message": errMsg},
			})
		default:
			result := map[string]any{}
			if hasReply {
				result = reply.(map[string]any)
			}
			_ = c.WriteJSON(map[string]any{"id": req.ID, "result": result})
			// 真实 Chromium 在导航完成后主动推 load 事件；不等它，
			// 任何「等加载」的实现在这里都会超时。
			if req.Method == "Page.navigate" {
				_ = c.WriteJSON(map[string]any{
					"method": "Page.loadEventFired",
					"params": map[string]any{"timestamp": 1},
				})
			}
		}
	}
}

// find 返回某个 method 的全部请求（按发出顺序）。
func (f *fakeCDP) find(method string) []cdpReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []cdpReq
	for _, r := range f.reqs {
		if r.Method == method {
			out = append(out, r)
		}
	}
	return out
}

func (f *fakeCDP) has(method string) bool { return len(f.find(method)) > 0 }

// paramsOf 解出某个请求的 params。
func paramsOf(t *testing.T, r cdpReq) map[string]any {
	t.Helper()
	var m map[string]any
	if len(r.Params) > 0 {
		if err := json.Unmarshal(r.Params, &m); err != nil {
			t.Fatalf("%s 的 params 不是 JSON：%s", r.Method, r.Params)
		}
	}
	return m
}

// runBrowser 走真实分发入口，返回解析后的输出与错误。
func runBrowser(t *testing.T, params map[string]any) (map[string]any, error) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("params 不能序列化：%v", err)
	}
	var buf []byte
	res, err := Run(context.Background(), "browser.cdp", raw, func(ch Chunk) {
		buf = append(buf, ch.Data...)
	})
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit code = %d，期望 0；输出：%s", res.ExitCode, buf)
	}
	var out map[string]any
	if err := json.Unmarshal(buf, &out); err != nil {
		t.Fatalf("输出不是 JSON 对象：%s", buf)
	}
	return out, nil
}

func TestBrowserCapsAdvertised(t *testing.T) {
	for _, goos := range []string{"windows", "linux", "darwin"} {
		found := false
		for _, c := range composeCaps(goos, false, false) {
			if c == "browser.cdp" {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s 上没有声明 browser.cdp", goos)
		}
	}
}

func TestBrowserTargetsListsPages(t *testing.T) {
	f, srv := newFakeCDP(t)
	f.pages = append(f.pages, pageSpec{ID: "P2", URL: "https://example.org/", Title: "Second"})

	out, err := runBrowser(t, map[string]any{"op": "targets", "endpoint": srv.URL})
	if err != nil {
		t.Fatalf("targets 失败：%v", err)
	}
	targets, ok := out["targets"].([]any)
	if !ok || len(targets) != 2 {
		t.Fatalf("targets 数量不对：%#v", out["targets"])
	}
	first, _ := targets[0].(map[string]any)
	if first["id"] != "P1" || first["url"] != "https://example.com/" || first["title"] != "Example" {
		t.Fatalf("第一条 target 字段不对：%#v", first)
	}
}

func TestBrowserNavigateSendsPageNavigate(t *testing.T) {
	f, srv := newFakeCDP(t)

	out, err := runBrowser(t, map[string]any{
		"op": "navigate", "endpoint": srv.URL, "url": "https://example.com/next",
	})
	if err != nil {
		t.Fatalf("navigate 失败：%v", err)
	}
	reqs := f.find("Page.navigate")
	if len(reqs) != 1 {
		t.Fatalf("Page.navigate 次数 = %d，期望 1（不是 Runtime.evaluate 里赋值 location）", len(reqs))
	}
	if got := paramsOf(t, reqs[0])["url"]; got != "https://example.com/next" {
		t.Fatalf("Page.navigate 的 url = %v", got)
	}
	if out["url"] != "https://example.com/next" {
		t.Fatalf("返回的 url = %v", out["url"])
	}
}

func TestBrowserEvaluateForcesUserGesture(t *testing.T) {
	f, srv := newFakeCDP(t)
	f.reply["Runtime.evaluate"] = map[string]any{
		"result": map[string]any{"type": "string", "value": "Hello"},
	}

	out, err := runBrowser(t, map[string]any{
		"op": "evaluate", "endpoint": srv.URL, "expression": "document.title",
	})
	if err != nil {
		t.Fatalf("evaluate 失败：%v", err)
	}
	reqs := f.find("Runtime.evaluate")
	if len(reqs) == 0 {
		t.Fatal("没有发出 Runtime.evaluate")
	}
	p := paramsOf(t, reqs[0])
	if p["expression"] != "document.title" {
		t.Fatalf("expression = %v", p["expression"])
	}
	// 缺 awaitPromise 拿不到 async 结果，缺 userGesture 点击类副作用不生效，
	// 缺 returnByValue 只能拿到 remote object 引用。三条都是硬要求。
	if p["awaitPromise"] != true {
		t.Fatal("Runtime.evaluate 必须带 awaitPromise:true")
	}
	if p["userGesture"] != true {
		t.Fatal("Runtime.evaluate 必须带 userGesture:true")
	}
	if p["returnByValue"] != true {
		t.Fatal("Runtime.evaluate 必须带 returnByValue:true")
	}
	if out["value"] != "Hello" {
		t.Fatalf("返回 value = %v", out["value"])
	}
}

func TestBrowserClickUsesBoxModelCenter(t *testing.T) {
	f, srv := newFakeCDP(t)
	f.reply["DOM.getBoxModel"] = map[string]any{
		"model": map[string]any{
			"content": []any{100.0, 200.0, 180.0, 200.0, 180.0, 240.0, 100.0, 240.0},
		},
	}

	if _, err := runBrowser(t, map[string]any{
		"op": "click", "endpoint": srv.URL, "ref": "123",
	}); err != nil {
		t.Fatalf("click 失败：%v", err)
	}

	boxes := f.find("DOM.getBoxModel")
	if len(boxes) == 0 {
		t.Fatal("没有发 DOM.getBoxModel —— ref 必须按 backendNodeId 解析出坐标")
	}
	if got := paramsOf(t, boxes[0])["backendNodeId"]; toFloat(got) != 123 {
		t.Fatalf("backendNodeId = %v，期望 123", got)
	}

	dispatches := f.find("Input.dispatchMouseEvent")
	if len(dispatches) < 2 {
		t.Fatalf("Input.dispatchMouseEvent 次数 = %d，期望至少 2（按下 + 抬起）", len(dispatches))
	}
	var types []string
	for _, d := range dispatches {
		p := paramsOf(t, d)
		if toFloat(p["x"]) != 140 || toFloat(p["y"]) != 220 {
			t.Fatalf("点击坐标 = (%v,%v)，期望框中心 (140,220)", p["x"], p["y"])
		}
		types = append(types, toStr(p["type"]))
	}
	joined := strings.Join(types, ",")
	if !strings.Contains(joined, "mousePressed") || !strings.Contains(joined, "mouseReleased") {
		t.Fatalf("点击事件序列不对：%v", types)
	}
}

func TestBrowserTypeFocusesThenInserts(t *testing.T) {
	f, srv := newFakeCDP(t)

	if _, err := runBrowser(t, map[string]any{
		"op": "type", "endpoint": srv.URL, "ref": "77", "text": "你好",
	}); err != nil {
		t.Fatalf("type 失败：%v", err)
	}

	if f.has("Input.insertText") {
		p := paramsOf(t, f.find("Input.insertText")[0])
		if p["text"] != "你好" {
			t.Fatalf("insertText 的 text = %v", p["text"])
		}
	} else if !f.has("Input.dispatchKeyEvent") {
		t.Fatal("type 既没走 Input.insertText 也没走 Input.dispatchKeyEvent")
	}

	// 先聚焦再输入：DOM.focus 或 Runtime.callFunctionOn 调 focus() 都算。
	focused := f.has("DOM.focus") || f.has("Runtime.callFunctionOn")
	if !focused {
		t.Fatal("type 之前必须先把焦点放到目标元素")
	}
}

func TestBrowserScreenshotReturnsBase64(t *testing.T) {
	f, srv := newFakeCDP(t)
	f.reply["Page.captureScreenshot"] = map[string]any{"data": "aGVsbG8="}

	out, err := runBrowser(t, map[string]any{"op": "screenshot", "endpoint": srv.URL})
	if err != nil {
		t.Fatalf("screenshot 失败：%v", err)
	}
	if !f.has("Page.captureScreenshot") {
		t.Fatal("没有发 Page.captureScreenshot")
	}
	if out["data"] != "aGVsbG8=" {
		t.Fatalf("返回 data = %v", out["data"])
	}
}

func TestBrowserSnapshotReturnsRefs(t *testing.T) {
	f, srv := newFakeCDP(t)
	f.reply["Accessibility.getFullAXTree"] = map[string]any{
		"nodes": []any{
			map[string]any{
				"nodeId": "1", "role": map[string]any{"value": "RootWebArea"},
				"name": map[string]any{"value": "Example"},
			},
			map[string]any{
				"nodeId": "2", "role": map[string]any{"value": "button"},
				"name":         map[string]any{"value": "提交"},
				"backendDOMNodeId": 4242.0,
			},
		},
	}

	out, err := runBrowser(t, map[string]any{"op": "snapshot", "endpoint": srv.URL})
	if err != nil {
		t.Fatalf("snapshot 失败：%v", err)
	}
	nodes, ok := out["nodes"].([]any)
	if !ok || len(nodes) == 0 {
		t.Fatalf("nodes 为空：%#v", out)
	}
	foundRef := false
	for _, n := range nodes {
		m, _ := n.(map[string]any)
		if toStr(m["name"]) == "提交" {
			if toFloat(m["ref"]) != 4242 {
				t.Fatalf("提交按钮的 ref = %v，期望 backendDOMNodeId 4242 —— click/type 拿它当坐标源", m["ref"])
			}
			foundRef = true
		}
	}
	if !foundRef {
		t.Fatalf("快照里找不到「提交」节点：%#v", nodes)
	}
}

func TestBrowserUnreachableIsExplicit(t *testing.T) {
	_, err := runBrowser(t, map[string]any{"op": "targets", "endpoint": "http://127.0.0.1:1"})
	if err == nil {
		t.Fatal("端点不可达时必须报错")
	}
	if !strings.Contains(err.Error(), "CDP_UNREACHABLE") {
		t.Fatalf("错误串要带 CDP_UNREACHABLE，得到 %q", err.Error())
	}
}

func TestBrowserNoPageTargetIsExplicit(t *testing.T) {
	f, srv := newFakeCDP(t)
	f.pages = nil

	_, err := runBrowser(t, map[string]any{"op": "evaluate", "endpoint": srv.URL, "expression": "1"})
	if err == nil {
		t.Fatal("没有页面目标时必须报错")
	}
	if !strings.Contains(err.Error(), "CDP_NO_TARGET") {
		t.Fatalf("错误串要带 CDP_NO_TARGET，得到 %q", err.Error())
	}
}

func TestBrowserUnknownOpRejected(t *testing.T) {
	_, srv := newFakeCDP(t)
	_, err := runBrowser(t, map[string]any{"op": "teleport", "endpoint": srv.URL})
	if err == nil {
		t.Fatal("未知 op 必须报错")
	}
	if !strings.Contains(err.Error(), "BAD_PARAMS") && !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("错误串要能看出是参数问题，得到 %q", err.Error())
	}
}

func toFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	case string:
		var f float64
		_ = json.Unmarshal([]byte(n), &f)
		return f
	}
	return -1
}

func toStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}
