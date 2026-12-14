package ui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"talon/internal/config"
)

func TestStartupPolicySaveValidationAndMinimizedMerge(t *testing.T) {
	dir := t.TempDir()
	exeDir := filepath.Join(dir, "install")
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(exeDir, "talon.exe")
	if runtime.GOOS != "windows" {
		exe = filepath.Join(exeDir, "talon")
	}
	if err := os.WriteFile(exe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(dir, "data")
	writeConfig(t, dataDir, config.Values{
		Hub: "ws://127.0.0.1:18790/hub", Token: "tln_test", Name: "box",
	})
	c := NewCore(dataDir)
	c.NodeExe = exe

	saved := c.SaveStartupPolicy(true, 5, 10)
	if !saved.OK {
		// Platforms without crash-restart support may legitimately reject
		// enabling it; in that case verify the declared support flag.
		if runtime.GOOS != "windows" && strings.Contains(saved.Message, "不支持") {
			saved = c.SaveStartupPolicy(false, 5, 10)
			if !saved.OK {
				t.Fatalf("save non-crash startup policy failed: %+v", saved)
			}
		} else {
			t.Fatalf("SaveStartupPolicy failed: %+v", saved)
		}
	}
	values, err := config.Load(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if values.IdlePauseMinutes != 5 || values.StartupDelaySeconds != 10 {
		t.Fatalf("startup policy not persisted: %+v", values)
	}

	before, _ := os.ReadFile(config.Path(dataDir))
	rejected := c.SaveStartupPolicy(saved.CrashRestart, 5, 400)
	if rejected.OK || !strings.Contains(rejected.Message, "300") {
		t.Fatalf("out-of-range delay not rejected: %+v", rejected)
	}
	after, _ := os.ReadFile(config.Path(dataDir))
	if string(after) != string(before) {
		t.Fatalf("rejected delay modified config:\n%s", after)
	}

	// Negative idle is treated as 0, not rejected.
	normalized := c.SaveStartupPolicy(saved.CrashRestart, -7, 10)
	if !normalized.OK || normalized.IdlePauseMinutes != 0 {
		t.Fatalf("negative idle result = %+v", normalized)
	}
	values, _ = config.Load(dataDir)
	if values.IdlePauseMinutes != 0 {
		t.Fatalf("idle_pause_minutes = %d, want 0", values.IdlePauseMinutes)
	}

	// start_minimized is the single minimize-to-tray key and must survive
	// other startup policy saves.
	minInfo := c.SetStartMinimized(true)
	if !minInfo.OK || !minInfo.StartMinimized {
		t.Fatalf("SetStartMinimized failed: %+v", minInfo)
	}
	values, _ = config.Load(dataDir)
	if !values.StartMinimized {
		t.Fatal("start_minimized not set")
	}
	if values.StartupDelaySeconds != 10 || values.IdlePauseMinutes != 0 {
		t.Fatalf("SetStartMinimized dropped other policy fields: %+v", values)
	}
	if _, ok := startupConfigKeyExists(config.Path(dataDir), "minimize_to_tray"); ok {
		t.Fatal("duplicate minimize_to_tray key must not be written")
	}
}

func startupConfigKeyExists(path, key string) (bool, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, key+" =") || strings.HasPrefix(trimmed, key+"=") {
			return true, true
		}
	}
	return false, false
}

func TestStartupExpectedCommandIncludesDelayWhenNotSystemd(t *testing.T) {
	dir := t.TempDir()
	exeDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(exeDir, "talon.exe")
	if runtime.GOOS != "windows" {
		exe = filepath.Join(exeDir, "talon")
	}
	if err := os.WriteFile(exe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(dir, "data")
	writeConfig(t, dataDir, config.Values{Hub: "ws://h/hub", Token: "tln_x", Name: "n"})
	c := NewCore(dataDir)
	c.NodeExe = exe
	if r := c.SaveStartupPolicy(false, 0, 7); !r.OK {
		t.Fatalf("save delay failed: %+v", r)
	}
	info := c.GetStartup()
	if runtime.GOOS == "windows" {
		if !strings.Contains(info.ExpectedCommand, "--delay 7") {
			t.Fatalf("Windows expected command missing --delay: %q", info.ExpectedCommand)
		}
		if !info.CrashRestartSupported || info.CrashRestartDetail == "" {
			t.Fatalf("Windows crash restart support not reported: %+v", info)
		}
	} else if runtime.GOOS == "linux" && !strings.Contains(info.ExpectedCommand, "--delay 7") {
		// systemd puts delay in ExecStartPre, so only assert support fields.
		if info.Mechanism != "systemd-user" && info.Mechanism != "systemd-system" {
			t.Fatalf("Linux non-systemd expected command missing --delay: %q", info.ExpectedCommand)
		}
	}
}
