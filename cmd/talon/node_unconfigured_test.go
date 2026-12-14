package main

import (
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"talon/internal/config"
	"talon/internal/tray"
)

// testNodeRun is one in-process `talon node` invocation. The process-wide
// signal context is replaced so the test can stop it without sending SIGINT to
// the test binary; TALON_NO_TRAY keeps a real notification icon out of CI.
type testNodeRun struct {
	result   chan int
	finished chan struct{}
}

func startTestRunNode(t *testing.T, args ...string) *testNodeRun {
	t.Helper()
	t.Setenv("TALON_NO_TRAY", "1")
	t.Setenv("TALON_PAIR_CODE", "")

	oldSignal := nodeSignalContext
	ctx, cancel := context.WithCancel(context.Background())
	nodeSignalContext = func() (context.Context, context.CancelFunc) { return ctx, cancel }

	oldWriter, oldFlags, oldPrefix := log.Writer(), log.Flags(), log.Prefix()

	run := &testNodeRun{
		result:   make(chan int, 1),
		finished: make(chan struct{}),
	}
	go func() {
		defer close(run.finished)
		run.result <- runNode(args)
	}()

	t.Cleanup(func() {
		cancel()
		select {
		case <-run.finished:
		case <-time.After(10 * time.Second):
			t.Errorf("runNode did not return after context cancellation")
		}
		nodeSignalContext = oldSignal
		log.SetOutput(oldWriter)
		log.SetFlags(oldFlags)
		log.SetPrefix(oldPrefix)
	})
	return run
}

func readNodeTestLogs(dataDir string) string {
	entries, err := os.ReadDir(filepath.Join(dataDir, "logs"))
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dataDir, "logs", entry.Name()))
		if err == nil {
			b.Write(data)
		}
	}
	return b.String()
}

func waitForNodeLog(t *testing.T, dataDir, needle string, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(readNodeTestLogs(dataDir), needle) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

// TestRunNodeStaysResidentWhenUnconfigured is contract #1: with no config.toml
// the process must not return (and must not create a config.toml itself).
func TestRunNodeStaysResidentWhenUnconfigured(t *testing.T) {
	dir := t.TempDir()
	run := startTestRunNode(t, "--data-dir", dir)

	select {
	case code := <-run.result:
		t.Fatalf("runNode returned %d within 3s; an unconfigured node must stay resident", code)
	case <-time.After(3 * time.Second):
	}

	if _, err := os.Stat(config.Path(dir)); !os.IsNotExist(err) {
		t.Fatalf("unconfigured node wrote %s (stat err = %v)", config.Path(dir), err)
	}
	logs := readNodeTestLogs(dir)
	if !strings.Contains(logs, "尚未配置 Hub") {
		t.Fatalf("missing unconfigured log line; logs:\n%s", logs)
	}
	if n := strings.Count(logs, unconfiguredLogLine); n != 1 {
		t.Fatalf("unconfigured log line appears %d times, want exactly 1", n)
	}
}

// TestRunNodeTransitionsWhenConfigAppears is contract #2: writing hub+token
// into config.toml moves the resident node from 待配置 to 尝试连接 within 5s.
func TestRunNodeTransitionsWhenConfigAppears(t *testing.T) {
	dir := t.TempDir()
	run := startTestRunNode(t, "--data-dir", dir)

	if !waitForNodeLog(t, dir, "尚未配置 Hub", 3*time.Second) {
		t.Fatalf("node never entered the unconfigured state; logs:\n%s", readNodeTestLogs(dir))
	}

	// A loopback address keeps the test off the network. The node was already
	// resident when the file appeared, so the §12 same-machine gate does not
	// apply; nothing listens on port 1, so it keeps retrying. The leading BOM
	// mirrors a Windows editor save and must not hide the first key.
	raw := "\ufeffhub = \"ws://127.0.0.1:1/hub\"\n" +
		"token = \"tln_fake_token\"\n" +
		"name = \"unconfigured-test\"\n"
	if err := os.WriteFile(config.Path(dir), []byte(raw), 0o600); err != nil {
		t.Fatalf("write config.toml: %v", err)
	}

	if !waitForNodeLog(t, dir, "检测到 Hub 配置", 5*time.Second) {
		t.Fatalf("config.toml appeared but the node did not try to connect; logs:\n%s", readNodeTestLogs(dir))
	}

	select {
	case code := <-run.result:
		t.Fatalf("runNode exited (%d) after the configuration appeared", code)
	default:
	}

	if n := strings.Count(readNodeTestLogs(dir), unconfiguredLogLine); n != 1 {
		t.Fatalf("unconfigured log line appears %d times after transition, want exactly 1", n)
	}
}

// TestRunNodeStillRefusesConfiguredLoopbackHub pins PROTOCOL.md §12 for the
// preconfigured path: the new resident behavior must not weaken the explicit
// same-machine gate.
func TestRunNodeStillRefusesConfiguredLoopbackHub(t *testing.T) {
	dir := t.TempDir()
	if err := config.SaveNode(dir, config.Values{
		Hub:   "ws://127.0.0.1:18790/hub",
		Token: "tln_configured",
		Name:  "loopback-node",
	}); err != nil {
		t.Fatalf("write config.toml: %v", err)
	}

	run := startTestRunNode(t, "--data-dir", dir)
	select {
	case code := <-run.result:
		if code != 2 {
			t.Fatalf("runNode exit code = %d, want 2 for a loopback hub", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runNode did not refuse an already-configured loopback hub")
	}
}

// TestRunNodeSurvivesRejectedToken covers the invalid-token half of the
// real-machine check: a node that became configured while resident must keep
// its tray after a 401 instead of exiting.
func TestRunNodeSurvivesRejectedToken(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	run := startTestRunNode(t, "--data-dir", dir)
	if !waitForNodeLog(t, dir, "尚未配置 Hub", 3*time.Second) {
		t.Fatalf("node never entered the unconfigured state; logs:\n%s", readNodeTestLogs(dir))
	}

	hub := "ws" + strings.TrimPrefix(srv.URL, "http") + "/hub"
	if err := config.SaveNode(dir, config.Values{Hub: hub, Token: "tln_rejected", Name: "unconfigured-test"}); err != nil {
		t.Fatalf("write config.toml: %v", err)
	}
	if !waitForNodeLog(t, dir, "保留托盘", 5*time.Second) {
		t.Fatalf("rejected token did not leave the node resident; logs:\n%s", readNodeTestLogs(dir))
	}
	select {
	case code := <-run.result:
		t.Fatalf("runNode exited (%d) after a rejected token", code)
	case <-time.After(1 * time.Second):
	}
}

// TestTrayUnconfiguredState is contract #3: the tray exposes a dedicated state
// whose user-visible strings say 未配置, and the menu points at node settings.
func TestTrayUnconfiguredState(t *testing.T) {
	v := tray.View{Kind: tray.Node, Name: "box-1", State: tray.Unconfigured}
	if got := v.Status(); !strings.Contains(got, "未配置") {
		t.Fatalf("Status() = %q, want 未配置", got)
	}
	if got := v.Tooltip(); !strings.Contains(got, "未配置") {
		t.Fatalf("Tooltip() = %q, want 未配置", got)
	}
	if got := v.Icon(); got != tray.IconConnecting {
		t.Fatalf("Icon() = %v, want IconConnecting", got)
	}
	if got := v.OpenConfigLabel(); got != "打开节点设置" {
		t.Fatalf("OpenConfigLabel() = %q, want 打开节点设置", got)
	}
}

// TestTrayDisabledByEnv is contract #4: TALON_NO_TRAY=1 suppresses the real
// tray while the node keeps running.
func TestTrayDisabledByEnv(t *testing.T) {
	t.Setenv("TALON_NO_TRAY", "1")
	if !tray.Disabled() {
		t.Fatal("tray.Disabled() = false with TALON_NO_TRAY=1")
	}

	dir := t.TempDir()
	run := startTestRunNode(t, "--data-dir", dir)
	select {
	case code := <-run.result:
		t.Fatalf("runNode returned %d with TALON_NO_TRAY=1; it must keep running", code)
	case <-time.After(1 * time.Second):
	}
}
