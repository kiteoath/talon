package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"talon/internal/config"
)

func writeHubConfig(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.Path(dir), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newHubForTest(t *testing.T, base string) *Hub {
	t.Helper()
	dir := t.TempDir()
	if err := config.SaveHub(dir, "tln_test"); err != nil {
		t.Fatal(err)
	}
	h := NewHub(NewCore(dir))
	h.HubBaseURL = base
	return h
}

func TestHubListNodesDecoratesRows(t *testing.T) {
	var sawAuth string
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "version": "0.4.0", "protocol": 1})
	})
	mux.HandleFunc("/nodes", func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "local", "name": "local", "platform": "windows", "online": true,
				"status": "approved", "approved": true, "builtin": true, "last_seen": 100,
				"caps": []string{"sys.info", "shell.exec"}, "tags": []string{"builtin"}},
			{"id": "n_abc", "name": "box", "platform": "windows", "online": true,
				"status": "pending", "approved": false, "last_seen": 200,
				"caps": []string{"shell.exec"}, "disabled_caps": []string{"fs.write"}, "tags": []string{}},
			{"id": "n_def", "name": "old", "platform": "linux", "online": false,
				"status": "approved", "approved": true, "last_seen": 0, "caps": []string{}},
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	h := newHubForTest(t, srv.URL)
	list := h.ListNodes()
	if !list.Running {
		t.Fatalf("running=false: %s", list.Message)
	}
	if sawAuth != "Bearer tln_test" {
		t.Fatalf("auth header = %q", sawAuth)
	}
	if list.Total != 3 || list.Online != 2 || list.Pending != 1 || list.Offline != 1 {
		t.Fatalf("stats = total %d online %d pending %d offline %d",
			list.Total, list.Online, list.Pending, list.Offline)
	}
	if len(list.Nodes) != 3 {
		t.Fatalf("nodes = %d", len(list.Nodes))
	}
	local := list.Nodes[0]
	if local.IP != "127.0.0.1" || local.CanRemove || local.RemoveHint != "内置节点不能移除" {
		t.Fatalf("local decoration = %+v", local)
	}
	pending := list.Nodes[1]
	if pending.StatusLabel != "待批准" || !pending.CanApprove || pending.CanRemove == false {
		t.Fatalf("pending decoration = %+v", pending)
	}
	if pending.CapsCount != 1 || len(pending.Caps) != 1 || len(pending.DisabledCaps) != 1 {
		t.Fatalf("caps decoration = %+v", pending)
	}
	offline := list.Nodes[2]
	if offline.StatusLabel != "离线" || offline.LastSeenLabel != "—" {
		t.Fatalf("offline decoration = %+v", offline)
	}
}

func TestHubListNodesHubDownIsEmptyState(t *testing.T) {
	h := newHubForTest(t, "http://127.0.0.1:1")
	list := h.ListNodes()
	if list.Running {
		t.Fatal("expected running=false")
	}
	if len(list.Nodes) != 0 {
		t.Fatalf("nodes = %d", len(list.Nodes))
	}
	if !strings.Contains(list.Message, "Hub 未运行") {
		t.Fatalf("message = %q", list.Message)
	}
}

func TestHubNodeActionsAndLocalGuard(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	for _, path := range []string{"/nodes/n_abc/approve", "/nodes/n_abc/reject", "/nodes/n_def"} {
		p := path
		mux.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			calls = append(calls, r.Method+" "+p)
			mu.Unlock()
			if r.Header.Get("Authorization") != "Bearer tln_test" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		})
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()

	h := newHubForTest(t, srv.URL)
	if r := h.ApproveNode("n_abc"); !r.OK {
		t.Fatalf("approve: %+v", r)
	}
	if r := h.RejectNode("n_abc"); !r.OK {
		t.Fatalf("reject: %+v", r)
	}
	if r := h.RemoveNode("n_def"); !r.OK {
		t.Fatalf("remove: %+v", r)
	}
	if r := h.RemoveNode("local"); r.OK || !strings.Contains(r.Message, "内置节点不能移除") {
		t.Fatalf("local remove = %+v", r)
	}

	mu.Lock()
	got := strings.Join(calls, " | ")
	mu.Unlock()
	want := "POST /nodes/n_abc/approve | POST /nodes/n_abc/reject | DELETE /nodes/n_def"
	if got != want {
		t.Fatalf("calls = %q", got)
	}
}

func TestHubActionUnauthorizedFriendly(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	mux.HandleFunc("/nodes/n_abc/approve", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"ok":false,"code":"UNAUTHORIZED","message":"bad token"}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	h := newHubForTest(t, srv.URL)
	r := h.ApproveNode("n_abc")
	if r.OK || !strings.Contains(r.Message, "401") || strings.Contains(r.Message, "tln_test") {
		t.Fatalf("result = %+v", r)
	}
}

func TestHubResetToken(t *testing.T) {
	var method, auth string
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	mux.HandleFunc("/admin/token/reset", func(w http.ResponseWriter, r *http.Request) {
		method, auth = r.Method, r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]string{"token": "tln_new_token"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	h := newHubForTest(t, srv.URL)
	r := h.ResetToken()
	if !r.OK || r.Token != "tln_new_token" {
		t.Fatalf("reset = %+v", r)
	}
	if method != http.MethodPost || auth != "Bearer tln_test" {
		t.Fatalf("request = %s auth=%q", method, auth)
	}
	if !strings.Contains(r.Message, "使用共享令牌的节点需配置新令牌") {
		t.Fatalf("warning missing: %q", r.Message)
	}
}

func TestHubConfigReadsOptionalKeys(t *testing.T) {
	dir := t.TempDir()
	writeHubConfig(t, dir, `node_token = "tln_cfg"
port = 19001
fail_threshold = 7
fail_window = "2m"
lockout = "30s"
trusted_proxies = ["127.0.0.1", "10.0.0.2"]
`)
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "version": "0.4.0", "protocol": 1})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	h := NewHub(NewCore(dir))
	if !strings.Contains(h.HubBaseURL, ":19001") {
		t.Fatalf("HubBaseURL = %q", h.HubBaseURL)
	}
	h.HubBaseURL = srv.URL
	cfg := h.GetHubConfig()
	if cfg.Port != 19001 || cfg.Token != "tln_cfg" || !cfg.TokenConfigured {
		t.Fatalf("config = %+v", cfg)
	}
	if cfg.FailThreshold != 7 || cfg.FailWindow != "2m" || cfg.Lockout != "30s" {
		t.Fatalf("limits = %+v", cfg)
	}
	if len(cfg.TrustedProxies) != 2 || cfg.TrustedProxies[1] != "10.0.0.2" {
		t.Fatalf("proxies = %+v", cfg.TrustedProxies)
	}
	if !cfg.Running || !strings.Contains(cfg.Source, "config.toml") {
		t.Fatalf("running/source = %v/%q", cfg.Running, cfg.Source)
	}
}

func TestHubConfigDefaults(t *testing.T) {
	dir := t.TempDir()
	if err := config.SaveHub(dir, "tln_cfg"); err != nil {
		t.Fatal(err)
	}
	h := NewHub(NewCore(dir))
	h.HubBaseURL = "http://127.0.0.1:1"
	cfg := h.GetHubConfig()
	if cfg.Port != DefaultHubPort || cfg.FailThreshold != DefaultFailThreshold ||
		cfg.FailWindow != DefaultFailWindow || cfg.Lockout != DefaultLockout {
		t.Fatalf("defaults = %+v", cfg)
	}
	if len(cfg.TrustedProxies) != 1 || cfg.TrustedProxies[0] != DefaultTrustedProxies {
		t.Fatalf("proxies = %+v", cfg.TrustedProxies)
	}
	if cfg.Running {
		t.Fatal("expected Running=false")
	}
}

func TestHubOverviewStatsAndUptime(t *testing.T) {
	dir := t.TempDir()
	if err := config.SaveHub(dir, "tln_test"); err != nil {
		t.Fatal(err)
	}
	logs := filepath.Join(dir, "logs")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	started := time.Now().Add(-95 * time.Minute)
	line := started.Format("2006/01/02 15:04:05") +
		" talon hub: listening on http://127.0.0.1:18790 (ws /hub), data-dir=x\n"
	if err := os.WriteFile(filepath.Join(logs, "talon-test.log"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "version": "0.4.0", "protocol": 1})
	})
	mux.HandleFunc("/nodes", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "local", "name": "local", "online": true, "status": "approved", "builtin": true},
			{"id": "n_a", "name": "a", "online": true, "status": "approved"},
			{"id": "n_b", "name": "b", "online": false, "status": "pending"},
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	h := NewHub(NewCore(dir))
	h.HubBaseURL = srv.URL
	o := h.GetHubOverview()
	if !o.Running || o.Version != "0.4.0" || o.Protocol != 1 {
		t.Fatalf("overview = %+v", o)
	}
	if o.Total != 3 || o.Online != 2 || o.Pending != 1 || o.Offline != 1 {
		t.Fatalf("stats = %+v", o)
	}
	if o.UptimeSeconds < 90*60 || o.Uptime == "—" || o.StartedAt == "" {
		t.Fatalf("uptime = %q (%d) started=%q", o.Uptime, o.UptimeSeconds, o.StartedAt)
	}
}

func TestHubOverviewHubDown(t *testing.T) {
	h := newHubForTest(t, "http://127.0.0.1:1")
	o := h.GetHubOverview()
	if o.Running {
		t.Fatal("expected running=false")
	}
	if o.StateLabel != "Hub 未运行" || !strings.Contains(o.Detail, "无法连接") {
		t.Fatalf("overview = %+v", o)
	}
}

func TestStartHubAlreadyRunning(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	h := newHubForTest(t, srv.URL)
	r := h.StartHub()
	if !r.OK || !r.Running || !strings.Contains(r.Message, "已在运行") {
		t.Fatalf("result = %+v", r)
	}
}

func TestHumanDuration(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{45 * time.Second, "45 秒"},
		{2*time.Minute + 3*time.Second, "2 分 03 秒"},
		{3*time.Hour + 4*time.Minute + 5*time.Second, "3 小时 04 分 05 秒"},
		{26*time.Hour + 3*time.Minute + 4*time.Second, "1 天 02:03:04"},
	}
	for _, tc := range cases {
		if got := humanDuration(tc.d); got != tc.want {
			t.Fatalf("humanDuration(%v) = %q want %q", tc.d, got, tc.want)
		}
	}
}
