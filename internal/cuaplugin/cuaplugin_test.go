package cuaplugin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var fakeBuild struct {
	once sync.Once
	dir  string
	exe  string
	err  error
}

var fakeMCPBuild struct {
	once sync.Once
	dir  string
	exe  string
	err  error
}

func TestMain(m *testing.M) {
	code := m.Run()
	if fakeBuild.dir != "" {
		_ = os.RemoveAll(fakeBuild.dir)
	}
	if fakeMCPBuild.dir != "" {
		_ = os.RemoveAll(fakeMCPBuild.dir)
	}
	os.Exit(code)
}

// fakeDriver compiles the testdata Go program once per test binary. It is a
// real external executable, so manifest/status/call are exercised across the
// same process boundary production uses.
func fakeDriver(t *testing.T) string {
	t.Helper()
	fakeBuild.once.Do(func() {
		fakeBuild.dir, fakeBuild.exe, fakeBuild.err = buildFake(t, "fake-cua-driver")
	})
	if fakeBuild.err != nil {
		t.Fatalf("fake driver: %v", fakeBuild.err)
	}
	return fakeBuild.exe
}

// fakeMCPDriver builds the stdio JSON-RPC double used by the MCP contract
// tests. It also implements manifest/status so the unchanged probe layer sees
// a normal cua-driver.
func fakeMCPDriver(t *testing.T) string {
	t.Helper()
	fakeMCPBuild.once.Do(func() {
		fakeMCPBuild.dir, fakeMCPBuild.exe, fakeMCPBuild.err = buildFake(t, "fake-cua-mcp")
	})
	if fakeMCPBuild.err != nil {
		t.Fatalf("fake cua MCP driver: %v", fakeMCPBuild.err)
	}
	return fakeMCPBuild.exe
}

func buildFake(t *testing.T, name string) (string, string, error) {
	dir, err := os.MkdirTemp("", "talon-"+name+"-")
	if err != nil {
		return "", "", err
	}
	exe := filepath.Join(dir, name)
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", exe, "./testdata/"+name)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return dir, "", errors.New("go build " + name + ": " + err.Error() + "\n" + string(out))
	}
	return dir, exe, nil
}

type fakeState struct {
	Snapshot    int      `json:"snapshot"`
	TreeCalls   int      `json:"tree_calls"`
	ClickCalls  int      `json:"click_calls"`
	ClickTokens []string `json:"click_tokens"`

	Processes     int        `json:"mcp_processes"`
	StartCalls    int        `json:"start_session_calls"`
	EndCalls      int        `json:"end_session_calls"`
	StartSessions []string   `json:"start_session_ids"`
	Calls         []fakeCall `json:"mcp_calls"`
	Events        []string   `json:"events"`
	EOFCount      int        `json:"eof_count"`
}

type fakeCall struct {
	Process int    `json:"process"`
	Method  string `json:"method"`
	Tool    string `json:"tool,omitempty"`
	Session string `json:"session,omitempty"`
}

func newTestManager(t *testing.T, sc any) (*Manager, string) {
	t.Helper()
	return newTestManagerWithDriver(t, sc, fakeMCPDriver(t))
}

func newTestManagerWithDriver(t *testing.T, sc any, driver string) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "scenario.json")
	data, err := json.MarshalIndent(sc, "", "  ")
	if err != nil {
		t.Fatalf("marshal scenario: %v", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write scenario: %v", err)
	}
	t.Setenv("FAKE_CUA_SCENARIO", path)
	m := NewManager(Options{
		DataDir:    dir,
		DriverPath: driver,
		Timeout:    2 * time.Second,
		Session:    "talon-test",
	})
	t.Cleanup(func() { _ = m.Close() })
	return m, path
}

func readFakeState(t *testing.T, scenarioPath string) fakeState {
	t.Helper()
	data, err := os.ReadFile(scenarioPath + ".state.json")
	if err != nil {
		if os.IsNotExist(err) {
			return fakeState{}
		}
		t.Fatalf("read fake state: %v", err)
	}
	var state fakeState
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatalf("decode fake state: %v", err)
	}
	return state
}

func baseScenario() map[string]any {
	return map[string]any{
		"version": "0.52.0",
		"status":  "running",
		"windows": []any{
			map[string]any{"pid": 408, "window_id": 132214, "title": "uni-x-official/manifest.json - HBuilder X 5.38", "is_on_screen": true, "z_index": 20},
			map[string]any{"pid": 500, "window_id": 9001, "title": "Calculator", "is_on_screen": true, "z_index": 10},
		},
		"trees": map[string]any{
			"408:132214": map[string]any{
				"elements": []any{
					map[string]any{
						"index": 1, "role": "Button", "label": "重新获取", "value": "",
						"frame":   map[string]any{"x": 880, "y": 205, "width": 66, "height": 24},
						"actions": []any{"invoke"},
					},
					map[string]any{
						"index": 2, "role": "Button", "label": "刷新", "value": "",
						"frame":   map[string]any{"x": 700, "y": 205, "width": 50, "height": 24},
						"actions": []any{"invoke"},
					},
					map[string]any{
						"index": 3, "role": "StaticText", "label": "构建完成", "value": "ok",
						"frame":   map[string]any{"x": 20, "y": 30, "width": 100, "height": 20},
						"actions": []any{},
					},
				},
			},
		},
	}
}

func withDuplicateLabel(sc map[string]any) map[string]any {
	tree := sc["trees"].(map[string]any)["408:132214"].(map[string]any)
	elements := tree["elements"].([]any)
	tree["elements"] = append(elements, map[string]any{
		"index": 4, "role": "MenuItem", "label": "重新获取", "value": "",
		"frame":   map[string]any{"x": 880, "y": 300, "width": 66, "height": 24},
		"actions": []any{"invoke"},
	})
	return sc
}

func TestStatusProbeSuccessAndFailure(t *testing.T) {
	sc := baseScenario()
	m, _ := newTestManager(t, sc)
	status := m.Status(context.Background())
	if !status.Installed || status.Version != "0.52.0" || status.Daemon != "running" {
		t.Fatalf("status = %+v, want installed 0.52.0 running", status)
	}
	if !strings.Contains(strings.ToLower(status.Path), "fake-cua-") {
		t.Fatalf("status path = %q, want fake driver path", status.Path)
	}

	badManifest := baseScenario()
	badManifest["manifest_error"] = "boom"
	m2, _ := newTestManager(t, badManifest)
	status2 := m2.Status(context.Background())
	if status2.Installed || status2.Daemon != "unknown" || !strings.Contains(status2.Error, "manifest failed") {
		t.Fatalf("manifest failure status = %+v", status2)
	}

	missing := NewManager(Options{
		DataDir:    t.TempDir(),
		DriverPath: filepath.Join(t.TempDir(), "does-not-exist", "cua-driver.exe"),
	})
	status3 := missing.Status(context.Background())
	if status3.Installed || status3.Daemon != "unknown" || !strings.Contains(status3.Error, "not found") {
		t.Fatalf("missing driver status = %+v", status3)
	}

	old := baseScenario()
	old["version"] = "0.34.0"
	m4, _ := newTestManager(t, old)
	status4 := m4.Status(context.Background())
	if !status4.Installed || !strings.Contains(status4.Error, "too old") || status4.Daemon != "unknown" {
		t.Fatalf("old version status = %+v", status4)
	}
}

func TestProbeUsesConfigAndPluginDirectory(t *testing.T) {
	sc := baseScenario()
	dir := t.TempDir()
	scenarioPath := filepath.Join(dir, "scenario.json")
	data, _ := json.Marshal(sc)
	if err := os.WriteFile(scenarioPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_CUA_SCENARIO", scenarioPath)
	driver := fakeMCPDriver(t)

	// Source 2: cua.driver_path in config.toml.
	configDir := t.TempDir()
	configText := "cua.driver_path = " + strconv.Quote(driver) + "\n"
	if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}
	status := NewManager(Options{DataDir: configDir}).Status(context.Background())
	if !status.Installed || status.Version != "0.52.0" {
		t.Fatalf("config probe status = %+v", status)
	}

	// Source 3: <data-dir>/plugins/cua/cua-driver[.exe].
	pluginDir := t.TempDir()
	binaryName := "cua-driver"
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	target := filepath.Join(pluginDir, "plugins", "cua", binaryName)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(driver)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, raw, 0o755); err != nil {
		t.Fatal(err)
	}
	status = NewManager(Options{DataDir: pluginDir}).Status(context.Background())
	if !status.Installed || status.Version != "0.52.0" {
		t.Fatalf("plugin-dir probe status = %+v", status)
	}
	if filepath.Clean(status.Path) != filepath.Clean(target) {
		// The fake reports its own os.Executable as binary_path; the copied
		// binary is that path, so this also proves the plugin copy ran.
		t.Fatalf("plugin-dir status path = %q, want %q", status.Path, target)
	}
}

func TestTreeParsesAndTrimsElements(t *testing.T) {
	sc := baseScenario()
	m, scenario := newTestManager(t, sc)

	result, err := m.Tree(context.Background(), TreeRequest{
		Window:         "uni-x-official/manifest.json - HBuilder X 5.38",
		MaxElements:    250,
		WithScreenshot: true,
	})
	if err != nil {
		t.Fatalf("tree: %v", err)
	}
	if result.Window.PID != 408 || result.Window.WindowID != 132214 {
		t.Fatalf("window = %+v", result.Window)
	}
	if result.SnapshotID != "s00000001" {
		t.Fatalf("snapshot_id = %q", result.SnapshotID)
	}
	if result.Truncated {
		t.Fatal("truncated = true, want false")
	}
	if len(result.Elements) != 3 {
		t.Fatalf("elements = %d, want 3", len(result.Elements))
	}
	first := result.Elements[0]
	if first.Index != 1 || first.Label != "重新获取" || first.Role != "Button" ||
		first.Token != "s00000001:1" || first.Frame == nil ||
		first.Frame.X != 880 || first.Frame.Y != 205 || first.Frame.W != 66 || first.Frame.H != 24 ||
		len(first.Actions) != 1 || first.Actions[0] != "invoke" {
		t.Fatalf("first element = %+v", first)
	}
	blob, _ := json.Marshal(result)
	if strings.Contains(string(blob), "RAW MARKDOWN") {
		t.Fatalf("raw markdown leaked: %s", blob)
	}
	if !fileExists(result.ScreenshotPath) {
		t.Fatalf("screenshot path %q does not exist", result.ScreenshotPath)
	}

	// Substring and pid addressing must land on the same window.
	substring, err := m.Tree(context.Background(), TreeRequest{Window: "HBuilder X"})
	if err != nil || substring.Window.WindowID != 132214 {
		t.Fatalf("substring tree = %+v err=%v", substring, err)
	}
	byPID, err := m.Tree(context.Background(), TreeRequest{Window: "408"})
	if err != nil || byPID.Window.WindowID != 132214 {
		t.Fatalf("pid tree = %+v err=%v", byPID, err)
	}

	query, err := m.Tree(context.Background(), TreeRequest{Window: "HBuilder X", Query: "重新获取"})
	if err != nil {
		t.Fatalf("query tree: %v", err)
	}
	if len(query.Elements) != 1 || query.Elements[0].Label != "重新获取" {
		t.Fatalf("query elements = %+v", query.Elements)
	}
	state := readFakeState(t, scenario)
	if state.TreeCalls != 2 {
		t.Fatalf("tree calls = %d, want 2 (initial + query projection)", state.TreeCalls)
	}

	truncated := baseScenario()
	tree := truncated["trees"].(map[string]any)["408:132214"].(map[string]any)
	tree["truncated"] = true
	m2, _ := newTestManager(t, truncated)
	got, err := m2.Tree(context.Background(), TreeRequest{Window: "408"})
	if err != nil {
		t.Fatalf("truncated tree: %v", err)
	}
	if !got.Truncated {
		t.Fatal("truncated = false, want true")
	}
}

func TestClickUniqueAmbiguousAndNotFound(t *testing.T) {
	t.Run("unique", func(t *testing.T) {
		m, scenario := newTestManager(t, baseScenario())
		result, err := m.Click(context.Background(), ClickRequest{Window: "HBuilder X", Element: "重新获取"})
		if err != nil {
			t.Fatalf("click: %v", err)
		}
		if result.Element.Label != "重新获取" || result.Retried {
			t.Fatalf("result = %+v", result)
		}
		state := readFakeState(t, scenario)
		if state.ClickCalls != 1 || len(state.ClickTokens) != 1 || state.ClickTokens[0] != "s00000001:1" {
			t.Fatalf("click state = %+v", state)
		}
	})

	t.Run("ambiguous", func(t *testing.T) {
		m, scenario := newTestManager(t, withDuplicateLabel(baseScenario()))
		_, err := m.Click(context.Background(), ClickRequest{Window: "HBuilder X", Element: "重新获取"})
		var pluginErr *Error
		if !errors.As(err, &pluginErr) || pluginErr.Code != CodeAmbiguous {
			t.Fatalf("err = %v, want ELEMENT_AMBIGUOUS", err)
		}
		if len(pluginErr.Candidates) != 2 {
			t.Fatalf("candidates = %+v, want 2", pluginErr.Candidates)
		}
		for _, candidate := range pluginErr.Candidates {
			if candidate.Label != "重新获取" || candidate.Token == "" {
				t.Fatalf("candidate = %+v", candidate)
			}
		}
		if state := readFakeState(t, scenario); state.ClickCalls != 0 {
			t.Fatalf("ambiguous click was attempted: %+v", state)
		}

		// Role narrows the same ambiguous set to exactly one element.
		result, err := m.Click(context.Background(), ClickRequest{
			Window: "HBuilder X", Element: "重新获取", Role: "Button",
		})
		if err != nil {
			t.Fatalf("role-filtered click: %v", err)
		}
		if result.Element.Role != "Button" {
			t.Fatalf("role-filtered result = %+v", result)
		}
	})

	t.Run("not_found", func(t *testing.T) {
		m, scenario := newTestManager(t, baseScenario())
		_, err := m.Click(context.Background(), ClickRequest{Window: "HBuilder X", Element: "不存在的按钮"})
		var pluginErr *Error
		if !errors.As(err, &pluginErr) || pluginErr.Code != CodeNotFound {
			t.Fatalf("err = %v, want ELEMENT_NOT_FOUND", err)
		}
		if len(pluginErr.Elements) == 0 || pluginErr.Elements[0] != "重新获取" {
			t.Fatalf("diagnostic elements = %+v", pluginErr.Elements)
		}
		if state := readFakeState(t, scenario); state.ClickCalls != 0 {
			t.Fatalf("not-found click was attempted: %+v", state)
		}
	})
}

func TestStaleTokenRetriesExactlyOnce(t *testing.T) {
	t.Run("stale_once", func(t *testing.T) {
		sc := baseScenario()
		sc["click_mode"] = "stale_once"
		m, scenario := newTestManager(t, sc)
		result, err := m.Click(context.Background(), ClickRequest{Window: "HBuilder X", Element: "重新获取"})
		if err != nil {
			t.Fatalf("click: %v", err)
		}
		if !result.Retried {
			t.Fatal("retried = false, want true")
		}
		state := readFakeState(t, scenario)
		if state.ClickCalls != 2 {
			t.Fatalf("click calls = %d, want 2", state.ClickCalls)
		}
		if len(state.ClickTokens) != 2 ||
			!strings.HasPrefix(state.ClickTokens[0], "s00000001:") ||
			!strings.HasPrefix(state.ClickTokens[1], "s00000002:") {
			t.Fatalf("click tokens = %+v", state.ClickTokens)
		}
		if state.TreeCalls != 2 {
			t.Fatalf("tree calls = %d, want 2 (initial + stale refetch)", state.TreeCalls)
		}
	})

	t.Run("stale_always", func(t *testing.T) {
		sc := baseScenario()
		sc["click_mode"] = "stale_always"
		m, scenario := newTestManager(t, sc)
		_, err := m.Click(context.Background(), ClickRequest{Window: "HBuilder X", Element: "重新获取"})
		var pluginErr *Error
		if !errors.As(err, &pluginErr) || pluginErr.Code != CodeStale {
			t.Fatalf("err = %v, want ELEMENT_STALE", err)
		}
		if state := readFakeState(t, scenario); state.ClickCalls != 2 {
			t.Fatalf("click calls = %d, want exactly one retry", state.ClickCalls)
		}
	})

	t.Run("invalidated_list", func(t *testing.T) {
		sc := baseScenario()
		sc["click_mode"] = "invalidated_once"
		m, scenario := newTestManager(t, sc)
		result, err := m.Click(context.Background(), ClickRequest{Window: "HBuilder X", Element: "重新获取"})
		if err != nil {
			t.Fatalf("click: %v", err)
		}
		if !result.Retried {
			t.Fatal("retried = false, want true after invalidated_snapshot_ids")
		}
		if state := readFakeState(t, scenario); state.ClickCalls != 2 {
			t.Fatalf("click calls = %d, want 2", state.ClickCalls)
		}
	})
}

func TestDaemonNotRunningReturnsUnavailable(t *testing.T) {
	sc := baseScenario()
	sc["status"] = "stopped"
	m, scenario := newTestManager(t, sc)

	_, err := m.Tree(context.Background(), TreeRequest{Window: "HBuilder X"})
	var pluginErr *Error
	if !errors.As(err, &pluginErr) || pluginErr.Code != CodeUnavailable {
		t.Fatalf("tree err = %v, want CUA_UNAVAILABLE", err)
	}
	if !strings.Contains(pluginErr.Detail, "not running") {
		t.Fatalf("detail = %q", pluginErr.Detail)
	}

	_, err = m.Click(context.Background(), ClickRequest{Window: "HBuilder X", Element: "重新获取"})
	if !errors.As(err, &pluginErr) || pluginErr.Code != CodeUnavailable {
		t.Fatalf("click err = %v, want CUA_UNAVAILABLE", err)
	}
	if state := readFakeState(t, scenario); state.TreeCalls != 0 || state.ClickCalls != 0 {
		t.Fatalf("calls were made without a daemon: %+v", state)
	}
}

func TestCallTimeoutReturnsCUATimeoutWithStderr(t *testing.T) {
	sc := baseScenario()
	sc["mcp_sleep_tool"] = "get_window_state"
	sc["mcp_sleep_ms"] = 2000
	m, _ := newTestManager(t, sc)

	start := time.Now()
	_, err := m.Tree(context.Background(), TreeRequest{Window: "HBuilder X", TimeoutMS: 120})
	elapsed := time.Since(start)
	var pluginErr *Error
	if !errors.As(err, &pluginErr) || pluginErr.Code != CodeTimeout {
		t.Fatalf("err = %v, want CUA_TIMEOUT", err)
	}
	if !strings.Contains(pluginErr.Detail, "timeout_ms=120") {
		t.Fatalf("detail = %q, want timeout_ms=120", pluginErr.Detail)
	}
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("timeout took %s, want bounded near 120ms", elapsed)
	}
}

func TestSnapshotCacheTTLAndInvalidation(t *testing.T) {
	sc := baseScenario()
	dir := t.TempDir()
	path := filepath.Join(dir, "scenario.json")
	data, _ := json.Marshal(sc)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_CUA_SCENARIO", path)
	clock := time.Now()
	m := NewManager(Options{
		DataDir:    dir,
		DriverPath: fakeMCPDriver(t),
		Timeout:    2 * time.Second,
		Session:    "talon-cache-test",
		Now:        func() time.Time { return clock },
	})
	t.Cleanup(func() { _ = m.Close() })

	first, err := m.Tree(context.Background(), TreeRequest{Window: "408"})
	if err != nil {
		t.Fatalf("first tree: %v", err)
	}
	if state := readFakeState(t, path); state.TreeCalls != 1 {
		t.Fatalf("tree calls = %d, want 1", state.TreeCalls)
	}
	if _, err := m.Tree(context.Background(), TreeRequest{Window: "408"}); err != nil {
		t.Fatalf("cached tree: %v", err)
	}
	if state := readFakeState(t, path); state.TreeCalls != 1 {
		t.Fatalf("cache miss within TTL: tree calls = %d", state.TreeCalls)
	}

	key := cacheKey{PID: 408, WindowID: 132214}
	old := m.cache[key]
	if old == nil || old.SnapshotID != first.SnapshotID {
		t.Fatalf("cache entry = %+v", old)
	}

	// snapshot_id + element_index must use the cached token without a refetch.
	index := 1
	if _, err := m.Click(context.Background(), ClickRequest{
		Window: "408", SnapshotID: first.SnapshotID, ElementIndex: &index,
	}); err != nil {
		t.Fatalf("cached click: %v", err)
	}
	if state := readFakeState(t, path); state.TreeCalls != 1 {
		t.Fatalf("cached click refetched snapshot: tree calls = %d", state.TreeCalls)
	}

	clock = clock.Add(SnapshotTTL + time.Second)
	if _, err := m.Tree(context.Background(), TreeRequest{Window: "408"}); err != nil {
		t.Fatalf("expired tree: %v", err)
	}
	if state := readFakeState(t, path); state.TreeCalls != 2 {
		t.Fatalf("expired cache was reused: tree calls = %d", state.TreeCalls)
	}
	if !old.Stale {
		t.Fatal("old snapshot was not marked stale when the new one was stored")
	}
}
