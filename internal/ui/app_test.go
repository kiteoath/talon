package ui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"talon/internal/config"
)

func writeConfig(t *testing.T, dir string, v config.Values) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveNode(dir, v); err != nil {
		t.Fatal(err)
	}
}

func TestGetOverviewUnconfigured(t *testing.T) {
	c := NewCore(t.TempDir())
	o := c.GetOverview()
	if o.State != "unconfigured" {
		t.Fatalf("state = %q, want unconfigured (%s)", o.State, o.StatusDetail)
	}
	if o.Version == "" {
		t.Fatal("version is empty")
	}
}

func TestGetOverviewOnline(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, config.Values{Hub: "ws://127.0.0.1:18790/hub", Token: "tln_test", Name: "box"})

	now := time.Now().Unix()
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "version": "0.3.0", "protocol": 1})
	})
	mux.HandleFunc("/nodes", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tln_test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"id": "n_abc", "name": "box", "online": true, "status": "approved",
			"last_seen": now, "approved": true,
		}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := NewCore(dir)
	c.HubAPI = srv.URL
	o := c.GetOverview()
	if o.State != "online" {
		t.Fatalf("state = %q, want online (%s)", o.State, o.StatusDetail)
	}
	if o.NodeID != "n_abc" || o.NodeName != "box" {
		t.Fatalf("identity = %q/%q", o.NodeID, o.NodeName)
	}
	if o.HubVersion != "0.3.0" || !o.HubReachable {
		t.Fatalf("hub info missing: %+v", o)
	}
	if o.LastSeen == "" || o.LastSeenUnix != now {
		t.Fatalf("last seen = %q (%d)", o.LastSeen, o.LastSeenUnix)
	}
}

func TestGetOverviewPendingAndOffline(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, config.Values{Hub: "ws://127.0.0.1:18790/hub", Token: "tln_test", Name: "box"})
	var mu sync.Mutex
	status := "pending"
	online := true
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "version": "0.3.0", "protocol": 1})
	})
	mux.HandleFunc("/nodes", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		st, on := status, online
		mu.Unlock()
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"id": "n_abc", "name": "box", "online": on, "status": st, "last_seen": 1,
		}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := NewCore(dir)
	c.HubAPI = srv.URL
	if o := c.GetOverview(); o.State != "pending" {
		t.Fatalf("pending state = %q", o.State)
	}
	mu.Lock()
	status, online = "approved", false
	mu.Unlock()
	if o := c.GetOverview(); o.State != "offline" {
		t.Fatalf("offline state = %q", o.State)
	}
}

func TestSaveConnectionPreservesHubToken(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, config.Values{Hub: "ws://old/hub", Token: "tln_old", Name: "old"})
	// Add the hub token that SaveNode must not drop.
	path := config.Path(dir)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append([]byte("node_token = \"tln_hub\"\n"), data...), 0o600); err != nil {
		t.Fatal(err)
	}

	c := NewCore(dir)
	res := c.SaveConnection("ws://new/hub", "tln_new", "new-name")
	if !res.OK {
		t.Fatalf("save failed: %s", res.Message)
	}
	v, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if v.Hub != "ws://new/hub" || v.Token != "tln_new" || v.Name != "new-name" {
		t.Fatalf("node values not written: %+v", v)
	}
	if v.NodeToken != "tln_hub" {
		t.Fatalf("hub token lost: %q", v.NodeToken)
	}
}

func TestSaveConnectionValidation(t *testing.T) {
	c := NewCore(t.TempDir())
	cases := []struct{ hub, token, name string }{
		{"", "tln_x", "n"},
		{"http://example/hub", "tln_x", "n"},
		{"ws://example/hub", "", "n"},
	}
	for _, tc := range cases {
		if res := c.SaveConnection(tc.hub, tc.token, tc.name); res.OK {
			t.Fatalf("SaveConnection(%q,%q,%q) unexpectedly succeeded", tc.hub, tc.token, tc.name)
		}
	}
}

func TestTestConnectionHandshake(t *testing.T) {
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	url := "ws" + strings.TrimPrefix(srv.URL, "http")

	c := NewCore(t.TempDir())
	if r := c.TestConnection(url, "good"); !r.OK {
		t.Fatalf("good token: %+v", r)
	}
	if r := c.TestConnection(url, "bad"); r.OK || !strings.Contains(r.Message, "401") {
		t.Fatalf("bad token: %+v", r)
	}
	if r := c.TestConnection("http://example/hub", "good"); r.OK {
		t.Fatalf("bad scheme accepted: %+v", r)
	}
}

func TestResolveTokenValue(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		existing string
		want     string
		ok       bool
	}{
		{"新令牌覆盖旧值", "tln_new", "tln_old", "tln_new", true},
		{"空串沿用已存令牌", "", "tln_old", "tln_old", true},
		{"掩码沿用已存令牌", "tln_p_abc…", "tln_p_abcdef", "tln_p_abcdef", true},
		{"三点省略号也算掩码", "tln_p_abc...", "tln_p_abcdef", "tln_p_abcdef", true},
		{"空串且无存量才算失败", "", "", "", false},
		{"掩码且无存量也算失败", "tln_x…", "", "", false},
		{"前后空白被裁掉", "  tln_new  ", "tln_old", "tln_new", true},
	}
	for _, tc := range cases {
		got, ok := resolveTokenValue(tc.input, tc.existing)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("%s: resolveTokenValue(%q,%q) = (%q,%v), want (%q,%v)",
				tc.name, tc.input, tc.existing, got, ok, tc.want, tc.ok)
		}
	}
}

// 配对令牌在界面上只显示前 10 位 + …，用户改 Hub / 名字时前端传的就是空串
// （老版本）或那串掩码（手抖/旧产物）。两种都不能把真令牌覆盖掉。
func TestSaveConnectionKeepsStoredTokenWhenMasked(t *testing.T) {
	const stored = "tln_p_abcdefghijklmnop"
	dir := t.TempDir()
	writeConfig(t, dir, config.Values{Hub: "ws://old/hub", Token: stored, Name: "old"})
	c := NewCore(dir)

	for _, tokenArg := range []string{"", maskToken(stored)} {
		res := c.SaveConnection("ws://new/hub", tokenArg, "new-name")
		if !res.OK {
			t.Fatalf("tokenArg %q: save failed: %s", tokenArg, res.Message)
		}
		v, err := config.Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		if v.Token != stored {
			t.Fatalf("tokenArg %q: token = %q, want stored %q — 掩码绝不能覆盖真令牌", tokenArg, v.Token, stored)
		}
		if v.Hub != "ws://new/hub" || v.Name != "new-name" {
			t.Fatalf("tokenArg %q: hub/name 没写进去: %+v", tokenArg, v)
		}
	}
}

// TestConnection 也要能靠已存令牌跑通，否则配对令牌的机器没法验证新 Hub 地址。
func TestTestConnectionFallsBackToStoredToken(t *testing.T) {
	var got string
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if got != "tln_stored" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		_ = ws.Close()
	}))
	defer srv.Close()
	url := "ws" + strings.TrimPrefix(srv.URL, "http")

	dir := t.TempDir()
	writeConfig(t, dir, config.Values{Hub: url, Token: "tln_stored", Name: "n"})
	c := NewCore(dir)
	for _, tokenArg := range []string{"", "tln_stored…"} {
		got = ""
		if r := c.TestConnection(url, tokenArg); !r.OK {
			t.Fatalf("tokenArg %q: %+v", tokenArg, r)
		}
		if got != "tln_stored" {
			t.Fatalf("tokenArg %q: 用了 %q 而不是已存令牌", tokenArg, got)
		}
	}
}

func TestCheckUpdateManifest(t *testing.T) {
	dir := t.TempDir()
	mux := http.NewServeMux()
	mux.HandleFunc("/talon-bin/version.json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": "9.9.9", "notes": "test release", "published_at": "2026-12-04",
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := NewCore(dir)
	c.UpdateBase = srv.URL + "/talon-bin/"
	u := c.CheckUpdate()
	if !u.Available || u.Latest != "9.9.9" || u.Source != "version.json" {
		t.Fatalf("update = %+v", u)
	}
	if !strings.Contains(u.DownloadURL, "/talon-bin/talon-win-amd64.exe") {
		t.Fatalf("download url = %q", u.DownloadURL)
	}
}

func TestCheckUpdateNoManifest(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/talon-bin/version.json", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.HandleFunc("/talon-bin/version.txt", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.HandleFunc("/talon-bin/latest.txt", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.HandleFunc("/talon-bin/talon-win-amd64.exe", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead {
			t.Errorf("expected HEAD, got %s", r.Method)
		}
		w.Header().Set("Content-Length", "1234567")
		w.Header().Set("Last-Modified", "Fri, 04 Dec 2026 08:11:59 GMT")
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := NewCore(t.TempDir())
	c.UpdateBase = srv.URL + "/talon-bin/"
	u := c.CheckUpdate()
	if u.Available || u.Latest != "" {
		t.Fatalf("update should be unavailable: %+v", u)
	}
	if !strings.Contains(u.Message, "version.json") || !strings.Contains(u.Message, "1.2 MB") {
		t.Fatalf("message = %q", u.Message)
	}
	if u.DownloadURL == "" {
		t.Fatal("download url missing")
	}
}

func TestCheckUpdateTextManifest(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/talon-bin/version.json", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.HandleFunc("/talon-bin/version.txt", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("v9.9.9\n"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := NewCore(t.TempDir())
	c.UpdateBase = srv.URL + "/talon-bin/"
	u := c.CheckUpdate()
	if !u.Available || u.Latest != "v9.9.9" || u.Source != "version.txt" {
		t.Fatalf("update = %+v", u)
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.4.0", "0.3.0", 1},
		{"0.3.0", "0.3.0", 0},
		{"v0.3.0", "0.3.1", -1},
		{"1.0", "1.0.0", 0},
		{"0.3.0-rc1", "0.3.0", 0},
	}
	for _, tc := range cases {
		got, ok := compareVersions(tc.a, tc.b)
		if !ok || got != tc.want {
			t.Fatalf("compare(%q,%q) = %d,%v want %d", tc.a, tc.b, got, ok, tc.want)
		}
	}
	if _, ok := compareVersions("dev", "0.3.0"); ok {
		t.Fatal("dev parsed as a version")
	}
}

func TestTailLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.log")
	var b strings.Builder
	for i := 1; i <= 300; i++ {
		fmt.Fprintf(&b, "line %03d\n", i)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	lines, truncated, err := tailLines(path, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 200 || !truncated {
		t.Fatalf("lines=%d truncated=%v", len(lines), truncated)
	}
	if lines[0] != "line 101" || lines[199] != "line 300" {
		t.Fatalf("first=%q last=%q", lines[0], lines[199])
	}
}

func TestGetLogsPicksNewest(t *testing.T) {
	dir := t.TempDir()
	logs := filepath.Join(dir, "logs")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(logs, "talon-20260101.log")
	newer := filepath.Join(logs, "talon-20260102.log")
	if err := os.WriteFile(old, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newer, []byte("new-1\nnew-2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	_ = os.Chtimes(old, now.Add(-time.Hour), now.Add(-time.Hour))
	_ = os.Chtimes(newer, now, now)

	c := NewCore(dir)
	l := c.GetLogs()
	if l.File != filepath.Base(newer) || len(l.Lines) != 2 || l.Lines[1] != "new-2" {
		t.Fatalf("logs = %+v", l)
	}
}

func TestAutostartCommandQuotesPaths(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "some dir", "talon.exe")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(dir, "data dir")
	c := NewCore(data)
	c.NodeExe = exe
	cmd, gotExe, err := c.autostartCommand()
	if err != nil {
		t.Fatal(err)
	}
	want := `"` + exe + `" node --data-dir "` + data + `"`
	if cmd != want {
		t.Fatalf("command = %q want %q", cmd, want)
	}
	if gotExe != exe {
		t.Fatalf("exe = %q", gotExe)
	}
}

func TestCapabilitiesComeFromExecutor(t *testing.T) {
	c := NewCore(t.TempDir())
	caps := c.GetCapabilities()
	if len(caps) == 0 {
		t.Fatal("no capabilities")
	}
	for _, cap := range caps {
		if cap.Name == "" || cap.Description == "" {
			t.Fatalf("incomplete capability: %+v", cap)
		}
	}
}
