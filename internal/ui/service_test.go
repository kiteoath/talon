package ui

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"talon/internal/config"
)

func TestReadServicePIDFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, servicePIDFile)

	if pid, err := readServicePIDFile(path); err != nil || pid != 0 {
		t.Fatalf("missing file: pid=%d err=%v, want 0/nil", pid, err)
	}
	if err := os.WriteFile(path, []byte(" 4321 \r\nignored\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if pid, err := readServicePIDFile(path); err != nil || pid != 4321 {
		t.Fatalf("pid file: pid=%d err=%v, want 4321/nil", pid, err)
	}
	if err := os.WriteFile(path, []byte("not-a-pid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readServicePIDFile(path); err == nil {
		t.Fatal("invalid PID file was accepted")
	}
}

func TestMatchesNodeArgs(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "talon.exe")
	dataDir := filepath.Join(t.TempDir(), "data dir")
	cases := []struct {
		name string
		args []string
		dir  string
		want bool
	}{
		{"exact", []string{exe, "node", "--data-dir", dataDir}, dataDir, true},
		{"equals form", []string{exe, "node", "--data-dir=" + dataDir}, dataDir, true},
		{"extra flags", []string{exe, "node", "--name", "box", "--data-dir", dataDir}, dataDir, true},
		{"wrong data dir", []string{exe, "node", "--data-dir", dataDir + "-other"}, dataDir, false},
		{"hub role", []string{exe, "hub", "--data-dir", dataDir}, dataDir, false},
		{"ui role", []string{exe, "ui", "--data-dir", dataDir}, dataDir, false},
		{"other exe", []string{filepath.Join(filepath.Dir(exe), "other.exe"), "node", "--data-dir", dataDir}, dataDir, false},
		{"default data dir", []string{exe, "node"}, filepath.Dir(exe), true},
		{"default data dir mismatch", []string{exe, "node"}, dataDir, false},
		{"too short", []string{exe}, dataDir, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := matchesNodeArgs(tc.args, exe, tc.dir)
			if got != tc.want {
				t.Fatalf("matchesNodeArgs(%q, dir=%q) = %v, want %v", tc.args, tc.dir, got, tc.want)
			}
		})
	}
}

func TestSplitCommandLine(t *testing.T) {
	got := splitCommandLine(`"C:\Program Files\talon.exe" node --data-dir "C:\data dir" --name "my box"`)
	want := []string{`C:\Program Files\talon.exe`, "node", "--data-dir", `C:\data dir`, "--name", "my box"}
	if len(got) != len(want) {
		t.Fatalf("args = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("arg[%d] = %q, want %q (%#v)", i, got[i], want[i], got)
		}
	}
	if single := splitCommandLine(`talon.exe node --data-dir=C:\tmp`); len(single) != 3 || single[2] != `--data-dir=C:\tmp` {
		t.Fatalf("single argument parsing = %#v", single)
	}
}

// A live PID file must win over process scanning, so this test never shells out
// to PowerShell or /proc: the "process" is the test binary itself and the node
// executable name is a fake.
func TestGetServiceStatusRunningFromPIDFile(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "fake-talon.exe")
	if err := os.WriteFile(filepath.Join(dir, servicePIDFile), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := NewCore(dir)
	c.NodeExe = exe
	st := c.GetServiceStatus()
	if st.State != "running" || st.PID != os.Getpid() {
		t.Fatalf("status = %+v, want running with test PID", st)
	}
	if !strings.Contains(st.Detail, servicePIDFile) {
		t.Fatalf("detail = %q, want PID file source", st.Detail)
	}
}

func TestGetServiceStatusFakeProbe(t *testing.T) {
	dir := t.TempDir()
	c := NewCore(dir)
	c.NodeExe = filepath.Join(dir, "fake-talon.exe")
	started := time.Date(2026, 12, 14, 15, 49, 3, 0, time.Local)

	c.probeServiceFn = func(dataDir, nodeExe string) (serviceProcess, bool, string, error) {
		return serviceProcess{PID: 4242, Started: started, Source: "fake"}, true, "fake process", nil
	}
	st := c.GetServiceStatus()
	if st.State != "running" || st.PID != 4242 || st.Since != "2026-12-14 15:49:03" {
		t.Fatalf("running status = %+v", st)
	}

	c.probeServiceFn = func(dataDir, nodeExe string) (serviceProcess, bool, string, error) {
		return serviceProcess{}, false, "no process", nil
	}
	if st := c.GetServiceStatus(); st.State != "stopped" || st.Detail != "no process" {
		t.Fatalf("stopped status = %+v", st)
	}

	c.probeServiceFn = func(dataDir, nodeExe string) (serviceProcess, bool, string, error) {
		return serviceProcess{}, false, "", errors.New("powershell exploded")
	}
	if st := c.GetServiceStatus(); st.State != "unknown" || !strings.Contains(st.Detail, "powershell exploded") {
		t.Fatalf("unknown status = %+v", st)
	}
}

func TestStopServiceVerifiesStop(t *testing.T) {
	dir := t.TempDir()
	c := NewCore(dir)
	c.NodeExe = filepath.Join(dir, "fake-talon.exe")
	stopped := false
	stopCalls := 0

	c.probeServiceFn = func(dataDir, nodeExe string) (serviceProcess, bool, string, error) {
		if stopped {
			return serviceProcess{}, false, "no process", nil
		}
		return serviceProcess{PID: 4321}, true, "fake process", nil
	}
	c.stopServiceFn = func(proc serviceProcess) error {
		stopCalls++
		if proc.PID != 4321 {
			t.Fatalf("stop PID = %d, want 4321", proc.PID)
		}
		stopped = true
		return nil
	}
	res := c.StopService()
	if !res.OK {
		t.Fatalf("stop failed: %s", res.Message)
	}
	if stopCalls != 1 {
		t.Fatalf("stop called %d times, want 1", stopCalls)
	}
	if !strings.Contains(res.Message, "Hub 会显示此节点离线") {
		t.Fatalf("message missing offline note: %q", res.Message)
	}
}

func TestStopServiceAlreadyStoppedIsOK(t *testing.T) {
	dir := t.TempDir()
	c := NewCore(dir)
	c.NodeExe = filepath.Join(dir, "fake-talon.exe")
	c.probeServiceFn = func(dataDir, nodeExe string) (serviceProcess, bool, string, error) {
		return serviceProcess{}, false, "no process", nil
	}
	c.stopServiceFn = func(proc serviceProcess) error {
		t.Fatal("stop must not run when already stopped")
		return nil
	}
	if res := c.StopService(); !res.OK {
		t.Fatalf("already stopped should be OK: %+v", res)
	}
}

func TestStopServiceReportsRealFailure(t *testing.T) {
	dir := t.TempDir()
	c := NewCore(dir)
	c.NodeExe = filepath.Join(dir, "fake-talon.exe")
	c.probeServiceFn = func(dataDir, nodeExe string) (serviceProcess, bool, string, error) {
		return serviceProcess{PID: 4321}, true, "fake process", nil
	}
	c.stopServiceFn = func(proc serviceProcess) error { return errors.New("access denied") }
	res := c.StopService()
	if res.OK || !strings.Contains(res.Message, "access denied") {
		t.Fatalf("stop result = %+v, want failure with real error", res)
	}
}

func TestStopServiceUnknownDoesNotPretend(t *testing.T) {
	dir := t.TempDir()
	c := NewCore(dir)
	c.NodeExe = filepath.Join(dir, "fake-talon.exe")
	c.probeServiceFn = func(dataDir, nodeExe string) (serviceProcess, bool, string, error) {
		return serviceProcess{}, false, "", errors.New("cannot enumerate")
	}
	c.stopServiceFn = func(proc serviceProcess) error {
		t.Fatal("stop must not run when status is unknown")
		return nil
	}
	res := c.StopService()
	if res.OK || !strings.Contains(res.Message, "无法确定") {
		t.Fatalf("unknown stop result = %+v", res)
	}
}

func TestRestartServiceRequiresConfiguration(t *testing.T) {
	dir := t.TempDir()
	c := NewCore(dir)
	c.NodeExe = filepath.Join(dir, "fake-talon.exe")
	called := false
	c.startServiceFn = func(exe string, args []string, dir string, env []string) (int, error) {
		called = true
		return 1, nil
	}
	res := c.RestartService()
	if res.OK || !strings.Contains(res.Message, "还没有配置") {
		t.Fatalf("restart result = %+v", res)
	}
	if called {
		t.Fatal("detached restart started without configuration")
	}
}

func TestRestartServiceUsesDetachedCLI(t *testing.T) {
	dir := t.TempDir()
	if err := config.SaveNode(dir, config.Values{Hub: "ws://127.0.0.1:18790/hub", Token: "tln_test", Name: "box"}); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "talon.exe")
	if err := os.WriteFile(exe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TALON_PAIR_CODE", "ABCD-1234")
	t.Setenv("TALON_RESTART_WAIT_PID", "99")

	c := NewCore(dir)
	c.NodeExe = exe
	var gotExe string
	var gotArgs []string
	var gotDir string
	var gotEnv []string
	c.startServiceFn = func(e string, args []string, wd string, env []string) (int, error) {
		gotExe, gotArgs, gotDir, gotEnv = e, args, wd, env
		return 777, nil
	}
	res := c.RestartService()
	if !res.OK || !strings.Contains(res.Message, "777") {
		t.Fatalf("restart result = %+v", res)
	}
	if gotExe != exe || gotDir != filepath.Dir(exe) {
		t.Fatalf("started %q in %q, want %q in %q", gotExe, gotDir, exe, filepath.Dir(exe))
	}
	wantArgs := []string{"restart", "--data-dir", dir}
	if len(gotArgs) != len(wantArgs) {
		t.Fatalf("args = %#v, want %#v", gotArgs, wantArgs)
	}
	for i := range wantArgs {
		if gotArgs[i] != wantArgs[i] {
			t.Fatalf("args = %#v, want %#v", gotArgs, wantArgs)
		}
	}
	for _, kv := range gotEnv {
		if strings.HasPrefix(kv, "TALON_PAIR_CODE=") || strings.HasPrefix(kv, "TALON_RESTART_WAIT_PID=") {
			t.Fatalf("stale environment leaked to restart helper: %q", kv)
		}
	}
}
