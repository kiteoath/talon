package ui

// 第六期 6.2/6.3 的契约测试：节点标签编辑 + 审计日志。主 agent 编写，实现方不许改。
//
// 覆盖：审计条目映射与过滤参数、hub 不可达时的降级、标签 PATCH 的动词/路径/body、
// 后端错误透传、空数组表示清空。

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type extraCall struct {
	Method string
	Path   string
	Query  string
	Body   string
}

type extraHub struct {
	mu     sync.Mutex
	calls  []extraCall
	audit  string
	patch  int // PATCH /nodes/* 的返回码
	errMsg string
}

func (f *extraHub) record(r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, extraCall{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: string(body)})
}

func (f *extraHub) last() extraCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return extraCall{}
	}
	return f.calls[len(f.calls)-1]
}

func newExtraHub(t *testing.T) (*extraHub, *httptest.Server) {
	t.Helper()
	f := &extraHub{
		patch:  http.StatusOK,
		errMsg: "node not found: n_missing",
		audit: `[{"ts":1797046690,"session":"hermes","host":"local","action":"shell.exec",
		          "params_digest":"ab12cd","duration_ms":42,"exit_code":0},
		         {"ts":1797046000,"session":"cron","host":"n_138","action":"fs.read",
		          "params_digest":"ee99","duration_ms":7,"exit_code":1}]`,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/audit", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, f.audit)
	})
	mux.HandleFunc("/nodes/", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		if f.patch != http.StatusOK {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(f.patch)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": "NODE_OFFLINE", "message": f.errMsg})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv
}

func TestGetAuditMapsEntries(t *testing.T) {
	f, srv := newExtraHub(t)
	h := newHubForTest(t, srv.URL)

	got := h.GetAudit(50, "", "")
	if !got.Running {
		t.Fatalf("Running=false，期望 true（%s）", got.Message)
	}
	if len(got.Entries) != 2 {
		t.Fatalf("条目数 = %d, want 2", len(got.Entries))
	}
	first := got.Entries[0]
	if first.Host != "local" || first.Action != "shell.exec" || first.Session != "hermes" {
		t.Fatalf("字段映射不对：%+v", first)
	}
	if first.DurationMS != 42 || first.ExitCode != 0 {
		t.Fatalf("duration/exit 映射不对：%+v", first)
	}
	if first.ParamsDigest != "ab12cd" {
		t.Fatalf("params_digest 映射不对：%q", first.ParamsDigest)
	}
	if first.TimeLabel == "" {
		t.Fatal("TimeLabel 为空——列表要能直接显示时间")
	}
	if call := f.last(); !strings.Contains(call.Query, "limit=50") {
		t.Fatalf("limit 没传到后端：%q", call.Query)
	}
}

func TestGetAuditPassesFilters(t *testing.T) {
	f, srv := newExtraHub(t)
	h := newHubForTest(t, srv.URL)

	h.GetAudit(10, "local", "shell.exec")
	q := f.last().Query
	for _, want := range []string{"limit=10", "host=local", "action=shell.exec"} {
		if !strings.Contains(q, want) {
			t.Fatalf("查询串缺 %s：%q", want, q)
		}
	}
}

func TestGetAuditHubDown(t *testing.T) {
	h := newHubForTest(t, "http://127.0.0.1:1")

	got := h.GetAudit(20, "", "")
	if got.Running {
		t.Fatal("hub 不可达却报 Running=true")
	}
	if strings.TrimSpace(got.Message) == "" {
		t.Fatal("hub 不可达时必须给出原因")
	}
	if len(got.Entries) != 0 {
		t.Fatalf("hub 不可达时条目应为空，得到 %d", len(got.Entries))
	}
}

func TestPatchNodeTagsSendsPatch(t *testing.T) {
	f, srv := newExtraHub(t)
	h := newHubForTest(t, srv.URL)

	res := h.PatchNodeTags("n_aaa", []string{"prod", "builder"})
	if !res.OK {
		t.Fatalf("打标签失败：%s", res.Message)
	}
	call := f.last()
	if call.Method != http.MethodPatch {
		t.Fatalf("动词 = %s, want PATCH", call.Method)
	}
	if call.Path != "/nodes/n_aaa" {
		t.Fatalf("路径 = %s", call.Path)
	}
	var body struct {
		Tags *[]string `json:"tags"`
	}
	if err := json.Unmarshal([]byte(call.Body), &body); err != nil {
		t.Fatalf("body 不是 JSON：%q", call.Body)
	}
	if body.Tags == nil || len(*body.Tags) != 2 || (*body.Tags)[0] != "prod" {
		t.Fatalf("tags 没进 body：%q", call.Body)
	}
}

// 空数组 = 清空标签，必须显式传 "tags":[]，不能省略字段。
func TestPatchNodeTagsEmptyClears(t *testing.T) {
	f, srv := newExtraHub(t)
	h := newHubForTest(t, srv.URL)

	if res := h.PatchNodeTags("n_aaa", []string{}); !res.OK {
		t.Fatalf("清空标签失败：%s", res.Message)
	}
	if body := f.last().Body; !strings.Contains(body, `"tags":[]`) {
		t.Fatalf("空标签要显式传 []，得到 %q", body)
	}
}

func TestPatchNodeTagsSurfacesError(t *testing.T) {
	f, srv := newExtraHub(t)
	f.patch = http.StatusNotFound
	h := newHubForTest(t, srv.URL)

	res := h.PatchNodeTags("n_missing", []string{"x"})
	if res.OK {
		t.Fatal("404 必须报失败")
	}
	if !strings.Contains(res.Message, "not found") && !strings.Contains(res.Message, "不存在") {
		t.Fatalf("应把后端原因带给用户，得到 %q", res.Message)
	}
}
