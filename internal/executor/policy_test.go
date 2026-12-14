package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"talon/internal/config"
)

func resetActivePolicy(t *testing.T) {
	t.Helper()
	SetPolicy(nil)
	t.Cleanup(func() { SetPolicy(nil) })
}

func TestPolicyDisabledCapability(t *testing.T) {
	p := &Policy{Disabled: map[string]bool{"shell.exec": true}}
	err := p.Check("shell.exec", map[string]any{"command": "echo hi"})
	if err == nil {
		t.Fatal("disabled shell.exec was allowed")
	}
	if err.Error() != `capability "shell.exec" is disabled by local policy` {
		t.Fatalf("error = %q", err.Error())
	}
	if err := p.Check("fs.read", map[string]any{"path": "/tmp/x"}); err != nil {
		t.Fatalf("unrelated capability denied: %v", err)
	}
	// process.manage covers the whole process.* family.
	pp := &Policy{Disabled: map[string]bool{"process.manage": true}}
	if err := pp.Check("process.start", map[string]any{"command": "x"}); err == nil ||
		!strings.Contains(err.Error(), `"process.manage"`) {
		t.Fatalf("process.start error = %v", err)
	}
}

func TestPolicySysInfoNeverDisabled(t *testing.T) {
	p := &Policy{Disabled: map[string]bool{"sys.info": true}}
	if err := p.Check("sys.info", nil); err != nil {
		t.Fatalf("sys.info denied: %v", err)
	}
	if !p.AllowsCap("sys.info") {
		t.Fatal("AllowsCap(sys.info) = false")
	}
	fromValues := PolicyFromValues(config.Values{
		DisabledCaps: []string{"sys.info", "shell.exec"},
	}, nil)
	if !fromValues.AllowsCap("sys.info") {
		t.Fatal("sys.info disabled via PolicyFromValues")
	}
	if fromValues.AllowsCap("shell.exec") {
		t.Fatal("shell.exec not disabled via PolicyFromValues")
	}
	if err := fromValues.Check("sys.info", nil); err != nil {
		t.Fatalf("sys.info Check: %v", err)
	}

	// Caps() must omit disabled capabilities and keep sys.info.
	resetActivePolicy(t)
	SetPolicy(&Policy{Disabled: map[string]bool{"shell.exec": true, "sys.info": true}})
	caps := Caps()
	var sawShell, sawSys bool
	for _, c := range caps {
		if c == "shell.exec" {
			sawShell = true
		}
		if c == "sys.info" {
			sawSys = true
		}
	}
	if sawShell {
		t.Fatalf("Caps() still advertises disabled shell.exec: %v", caps)
	}
	if !sawSys {
		t.Fatalf("Caps() omitted sys.info: %v", caps)
	}
}

func TestPolicyShellAllowlistDenylist(t *testing.T) {
	p := &Policy{
		AllowShell: []string{"echo", "cat"},
		DenyShell:  []string{"echo secret", "otherprivate"},
	}
	if err := p.Check("shell.exec", map[string]any{"command": "echo hi"}); err != nil {
		t.Fatalf("allowed command denied: %v", err)
	}
	if err := p.Check("shell.exec", map[string]any{"command": "  echo hi"}); err != nil {
		t.Fatalf("leading whitespace bypassed allowlist: %v", err)
	}
	err := p.Check("shell.exec", map[string]any{"command": "dir"})
	if err == nil || !strings.Contains(err.Error(), `command "dir" is not in shell_allowlist`) {
		t.Fatalf("miss error = %v", err)
	}
	if strings.Contains(err.Error(), "otherprivate") || strings.Contains(err.Error(), "echo secret") {
		t.Fatalf("error leaked denylist content: %v", err)
	}
	// Denylist wins even when the allowlist matches.
	denied := p.Check("shell.exec", map[string]any{"command": "echo secret value"})
	if denied == nil || !strings.Contains(denied.Error(), "shell_denylist") {
		t.Fatalf("deny priority error = %v", denied)
	}
	if strings.Contains(denied.Error(), "otherprivate") {
		t.Fatalf("deny error leaked unrelated prefix: %v", denied)
	}
	// Denylist alone rejects matching commands.
	onlyDeny := &Policy{DenyShell: []string{"rm "}}
	if err := onlyDeny.Check("shell.exec", map[string]any{"command": "rm -rf /tmp/x"}); err == nil {
		t.Fatal("denylist did not reject command")
	}
	if err := onlyDeny.Check("shell.exec", map[string]any{"command": "echo ok"}); err != nil {
		t.Fatalf("denylist rejected unrelated command: %v", err)
	}
	// Both empty = unrestricted.
	open := &Policy{}
	if err := open.Check("shell.exec", map[string]any{"command": "anything"}); err != nil {
		t.Fatalf("empty policy rejected command: %v", err)
	}
}

func TestPolicyFSPaths(t *testing.T) {
	base := t.TempDir()
	allowed := filepath.Join(base, "allowed")
	sibling := filepath.Join(base, "allowed-other")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{allowed, sibling, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(allowed, "ok.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sibling, "secret.txt"), []byte("no"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("no"), 0o600); err != nil {
		t.Fatal(err)
	}

	p := &Policy{FsPaths: []string{allowed}}
	for _, tc := range []struct {
		action string
		path   string
	}{
		{"fs.read", filepath.Join(allowed, "ok.txt")},
		{"fs.write", filepath.Join(allowed, "new.txt")},
		{"fs.list", allowed},
		{"fs.read", filepath.Join(allowed, "sub", "not-created.txt")},
	} {
		if err := p.Check(tc.action, map[string]any{"path": tc.path}); err != nil {
			t.Fatalf("%s %s denied: %v", tc.action, tc.path, err)
		}
	}

	cases := []struct {
		action string
		path   string
	}{
		{"fs.read", filepath.Join(sibling, "secret.txt")}, // shared string prefix but outside
		{"fs.read", filepath.Join(outside, "secret.txt")},
		{"fs.write", filepath.Join(outside, "new.txt")},
		{"fs.list", outside},
		{"fs.read", filepath.Join(allowed, "..", "outside", "secret.txt")},
	}
	for _, tc := range cases {
		err := p.Check(tc.action, map[string]any{"path": tc.path})
		if err == nil {
			t.Fatalf("%s %s was allowed", tc.action, tc.path)
		}
		if !strings.Contains(err.Error(), "is outside fs_allow_paths") {
			t.Fatalf("%s %s error = %v", tc.action, tc.path, err)
		}
	}

	// A symlink inside the allowed root that points outside must be resolved
	// before the prefix check, otherwise it is a trivial bypass.
	link := filepath.Join(allowed, "escape")
	if err := os.Symlink(outside, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Logf("skipping symlink bypass check (symlink unavailable: %v)", err)
		} else {
			t.Fatalf("create symlink: %v", err)
		}
	} else {
		err := p.Check("fs.read", map[string]any{"path": filepath.Join(link, "secret.txt")})
		if err == nil {
			t.Fatal("symlink escape was allowed")
		}
		if !strings.Contains(err.Error(), "is outside fs_allow_paths") {
			t.Fatalf("symlink error = %v", err)
		}
		if err := p.Check("fs.list", map[string]any{"path": link}); err == nil {
			t.Fatal("symlink directory escape was allowed")
		}
	}

	// Empty FsPaths = unrestricted.
	if err := (&Policy{}).Check("fs.read", map[string]any{"path": outside}); err != nil {
		t.Fatalf("empty FsPaths rejected path: %v", err)
	}
}

func TestPolicyTimeoutOverride(t *testing.T) {
	cmd := "sleep 10"
	if runtime.GOOS == "windows" {
		cmd = "Start-Sleep -Seconds 10"
	}
	raw, err := json.Marshal(map[string]any{
		"command":    cmd,
		"timeout_ms": 5000,
	})
	if err != nil {
		t.Fatal(err)
	}
	policy := &Policy{Timeout: 800 * time.Millisecond}
	start := time.Now()
	res, runErr := Run(WithPolicy(context.Background(), policy), "shell.exec", raw, nil)
	elapsed := time.Since(start)
	if runErr != nil {
		t.Fatalf("run error: %v", runErr)
	}
	if !res.TimedOut {
		t.Fatalf("command was not timed out: %+v elapsed=%s", res, elapsed)
	}
	if res.ExitCode != 124 {
		t.Fatalf("exit code = %d, want 124", res.ExitCode)
	}
	if elapsed > 6*time.Second {
		t.Fatalf("policy timeout did not override 5000 ms request: elapsed=%s", elapsed)
	}

	// A caller-requested timeout smaller than the policy stays in effect.
	p2 := &Policy{Timeout: 10 * time.Second}
	if got := policyTimeout(WithPolicy(context.Background(), p2), 100*time.Millisecond, 30*time.Second); got != 100*time.Millisecond {
		t.Fatalf("smaller requested timeout = %s", got)
	}
	if got := policyTimeout(WithPolicy(context.Background(), p2), 0, 30*time.Second); got != 10*time.Second {
		t.Fatalf("default timeout not capped at policy: %s", got)
	}
	if got := policyTimeout(WithPolicy(context.Background(), p2), 0, 0); got != 10*time.Second {
		t.Fatalf("unbounded pty not capped at policy: %s", got)
	}

	// config exec_timeout_seconds converts to the Policy duration.
	fromValues := PolicyFromValues(config.Values{ExecTimeoutSeconds: 3}, nil)
	if fromValues.Timeout != 3*time.Second {
		t.Fatalf("timeout = %s, want 3s", fromValues.Timeout)
	}
}

func TestPolicyFromValuesUnionAndElevated(t *testing.T) {
	p := PolicyFromValues(config.Values{
		DisabledCaps:       []string{"shell.exec", "sys.info"},
		ShellAllowlist:     []string{"echo"},
		ShellDenylist:      []string{"echo secret"},
		FsAllowPaths:       []string{"/tmp/a"},
		ExecTimeoutSeconds: 4,
	}, []string{"computer.act", "shell.exec"})
	if p.AllowsCap("computer.act") || p.AllowsCap("shell.exec") {
		t.Fatalf("union not applied: %+v", p.Disabled)
	}
	if !p.AllowsCap("sys.info") {
		t.Fatal("sys.info disabled via union")
	}
	if p.Timeout != 4*time.Second {
		t.Fatalf("timeout = %s", p.Timeout)
	}
	if err := p.Check("shell.exec", map[string]any{"command": "echo hi", "elevated": true}); err == nil {
		t.Fatal("elevated command allowed with default allow_elevated=false")
	}
	p2 := PolicyFromValues(config.Values{AllowElevated: true}, nil)
	if err := p2.Check("shell.exec", map[string]any{"command": "echo hi", "elevated": true}); err != nil {
		t.Fatalf("elevated command denied when allowed: %v", err)
	}
	// A whitespace-only command list entry must not become a wildcard/empty prefix.
	p3 := PolicyFromValues(config.Values{ShellAllowlist: []string{"  "}}, nil)
	if len(p3.AllowShell) != 0 {
		t.Fatalf("blank prefix kept: %v", p3.AllowShell)
	}
}

func TestRunPolicyDenialRecordsDeniedError(t *testing.T) {
	p := &Policy{Disabled: map[string]bool{"fs.read": true}}
	var out bytes.Buffer
	res, err := Run(WithPolicy(context.Background(), p), "fs.read", json.RawMessage(`{"path":"x"}`), func(ch Chunk) {
		out.Write(ch.Data)
	})
	if err == nil {
		t.Fatal("disabled fs.read ran")
	}
	var denied *PolicyError
	if !errors.As(err, &denied) {
		t.Fatalf("error is not a PolicyError: %T %v", err, err)
	}
	if res.ExitCode != 1 {
		t.Fatalf("exit code = %d", res.ExitCode)
	}
	if !strings.Contains(out.String(), `is disabled by local policy`) ||
		!strings.Contains(out.String(), `"error"`) {
		t.Fatalf("sink output = %q", out.String())
	}
	label := ResultLabel(res, err)
	if !strings.HasPrefix(label, "denied: capability ") {
		t.Fatalf("audit label = %q", label)
	}
	if got := ResultLabel(Result{ExitCode: 0}, nil); got != "ok" {
		t.Fatalf("ok label = %q", got)
	}
	if got := ResultLabel(Result{ExitCode: 1}, nil); got != "exit 1" {
		t.Fatalf("exit label = %q", got)
	}
}
