//go:build linux

package ui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeExitError lets tests model "crontab -l exits 1 when the user has no
// crontab" without spawning a process.
type fakeExitError int

func (e fakeExitError) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e fakeExitError) ExitCode() int { return int(e) }

func testAutostartEnv(t *testing.T) autostartEnv {
	t.Helper()
	return autostartEnv{
		Home:   t.TempDir(),
		EUID:   1000,
		Now:    time.Now,
		Getenv: func(string) string { return "" },
		Exists: func(path string) bool {
			_, err := os.Stat(path)
			return err == nil
		},
		Writable: func(string) bool { return false },
		Run: func(string, ...string) (string, error) {
			return "", errors.New("command unavailable")
		},
		RunWithInput: func(string, string, ...string) (string, error) {
			return "", errors.New("command unavailable")
		},
		ReadFile: os.ReadFile,
		WriteFile: func(path string, data []byte, perm os.FileMode) error {
			return os.WriteFile(path, data, perm)
		},
		MkdirAll: os.MkdirAll,
		Remove:   os.Remove,
	}
}

func TestDetectAutostartNone(t *testing.T) {
	env := testAutostartEnv(t)
	candidates := detectAutostart(env)
	if len(candidates) == 0 || candidates[len(candidates)-1].Kind != "none" {
		t.Fatalf("expected trailing none candidate: %+v", candidates)
	}
	selected := selectAutostart(candidates)
	if selected.Kind != "none" || selected.Available {
		t.Fatalf("selected %+v, want none", selected)
	}
	info := linuxAutostartStatus(env, `"/opt/talon" node --data-dir "/data"`)
	if info.Supported {
		t.Fatalf("supported must stay false: %+v", info)
	}
	if info.Mechanism != "none" || info.MechanismLabel != "不支持" {
		t.Fatalf("unexpected mechanism: %+v", info)
	}
	if !strings.Contains(info.Message, "未找到可用的开机自启机制") {
		t.Fatalf("message is not explanatory: %q", info.Message)
	}
	if !strings.Contains(info.Detected, "systemd-user=no") || !strings.Contains(info.Detected, "cron=no") {
		t.Fatalf("detected summary is incomplete: %q", info.Detected)
	}
}

func TestDetectAutostartCronOnly(t *testing.T) {
	env := testAutostartEnv(t)
	env.Run = func(name string, args ...string) (string, error) {
		if name == "crontab" && len(args) == 1 && args[0] == "-l" {
			return "", fakeExitError(1)
		}
		return "", errors.New("command unavailable")
	}
	selected := selectAutostart(detectAutostart(env))
	if selected.Kind != "cron" {
		t.Fatalf("selected %+v, want cron", selected)
	}
	info := linuxAutostartStatus(env, `"/opt/talon" node --data-dir "/data"`)
	if !info.Supported || info.Mechanism != "cron" {
		t.Fatalf("unexpected info: %+v", info)
	}
}

func TestDetectAutostartSystemdUserAndLinger(t *testing.T) {
	tests := []struct {
		name     string
		linger   string
		wantNote string
		wantMsg  string
	}{
		{name: "linger enabled", linger: "Linger=yes\n", wantNote: "已开启"},
		{name: "linger disabled", linger: "Linger=no\n", wantNote: "未开启 linger", wantMsg: "loginctl enable-linger alice"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := testAutostartEnv(t)
			env.Getenv = func(key string) string {
				switch key {
				case "XDG_RUNTIME_DIR":
					return "/run/user/1000"
				case "USER":
					return "alice"
				}
				return ""
			}
			env.Exists = func(path string) bool {
				return filepath.Clean(path) == filepath.FromSlash("/run/user/1000/systemd/private")
			}
			env.Run = func(name string, args ...string) (string, error) {
				switch {
				case name == "systemctl" && len(args) == 2 && args[0] == "--user" && args[1] == "show-environment":
					return "", nil
				case name == "loginctl":
					return tc.linger, nil
				}
				return "", errors.New("command unavailable")
			}

			candidates := detectAutostart(env)
			if !candidates[0].Available || candidates[0].Kind != "systemd-user" {
				t.Fatalf("systemd-user should win: %+v", candidates)
			}
			if !strings.Contains(candidates[0].Note, tc.wantNote) {
				t.Fatalf("note = %q, want %q", candidates[0].Note, tc.wantNote)
			}
			selected := selectAutostart(candidates)
			if selected.Kind != "systemd-user" {
				t.Fatalf("selected %+v, want systemd-user", selected)
			}
			info := linuxAutostartStatus(env, `"/opt/talon" node --data-dir "/data"`)
			if info.Mechanism != "systemd-user" || !info.Supported {
				t.Fatalf("unexpected info: %+v", info)
			}
			if tc.wantMsg != "" && !strings.Contains(info.Message, tc.wantMsg) {
				t.Fatalf("message = %q, want to contain %q", info.Message, tc.wantMsg)
			}
			if !strings.Contains(info.Detected, "systemd-user=yes") {
				t.Fatalf("detected = %q", info.Detected)
			}
		})
	}
}

func TestProfileAutostartIdempotentAndScopedDelete(t *testing.T) {
	home := t.TempDir()
	profile := filepath.Join(home, ".profile")
	original := "export FOO=bar\n# keep me\nalias ll='ls -l'\n"
	if err := os.WriteFile(profile, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	env := testAutostartEnv(t)
	env.Home = home
	env.Writable = func(path string) bool { return filepath.Clean(path) == filepath.Clean(profile) }
	command := `"/opt/talon bin/talon" node --data-dir "/data dir"`

	if err := setLinuxAutostart(env, true, command); err != nil {
		t.Fatalf("first write: %v", err)
	}
	first, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(first), profileBegin) != 1 || strings.Count(string(first), profileEnd) != 1 {
		t.Fatalf("expected exactly one marker block:\n%s", first)
	}
	if strings.Count(string(first), command) != 1 {
		t.Fatalf("expected exactly one command:\n%s", first)
	}
	if !strings.HasPrefix(string(first), original) {
		t.Fatalf("existing profile content changed:\n%s", first)
	}

	if err := setLinuxAutostart(env, true, command); err != nil {
		t.Fatalf("second write: %v", err)
	}
	second, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	if string(second) != string(first) {
		t.Fatalf("profile write is not idempotent:\nfirst:\n%s\nsecond:\n%s", first, second)
	}

	info := linuxAutostartStatus(env, command)
	if info.Mechanism != "profile" || !info.Supported {
		t.Fatalf("unexpected status: %+v", info)
	}
	if !info.AutostartEnabled || !info.AutostartMatches {
		t.Fatalf("profile autostart not detected: %+v", info)
	}
	if !strings.Contains(info.Message, "兜底方式") || !strings.Contains(info.Message, "交互式登录") {
		t.Fatalf("fallback warning missing: %q", info.Message)
	}

	if err := setLinuxAutostart(env, false, command); err != nil {
		t.Fatalf("delete: %v", err)
	}
	after, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != original {
		t.Fatalf("delete touched other content:\nwant:\n%s\ngot:\n%s", original, after)
	}
	if err := setLinuxAutostart(env, false, command); err != nil {
		t.Fatalf("second delete: %v", err)
	}
	after, err = os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != original {
		t.Fatalf("second delete changed the file:\n%s", after)
	}
}

func TestRemoveProfileBlockKeepsSurroundingLines(t *testing.T) {
	command := `"/opt/talon" node --data-dir "/data"`
	content := "before\n" + profileBegin + "\n" + profileRunLine(command) + "\n" + profileEnd + "\nafter\n"
	got, removed := removeProfileBlock(content)
	if !removed {
		t.Fatal("marker block was not recognized")
	}
	if got != "before\nafter\n" {
		t.Fatalf("unexpected result: %q", got)
	}
}

func TestCronBlockUpsertAndRemove(t *testing.T) {
	command := `"/opt/talon" node --data-dir "/data"`
	original := "0 1 * * * /usr/bin/backup\n"
	first, changed := upsertCronBlock(original, command)
	if !changed {
		t.Fatal("first upsert should change content")
	}
	if strings.Count(first, cronMarker) != 1 || !strings.Contains(first, "@reboot "+command) {
		t.Fatalf("unexpected crontab:\n%s", first)
	}
	second, changed := upsertCronBlock(first, command)
	if changed || second != first {
		t.Fatalf("cron upsert is not idempotent:\nfirst:\n%s\nsecond:\n%s", first, second)
	}
	got, ok := cronCommand(second)
	if !ok || got != command {
		t.Fatalf("cronCommand = %q, %v", got, ok)
	}
	removed, changed := removeCronBlock(second)
	if !changed || removed != original {
		t.Fatalf("cron remove touched other entries:\nwant %q\ngot  %q", original, removed)
	}
}
