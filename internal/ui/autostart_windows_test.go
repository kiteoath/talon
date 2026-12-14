//go:build windows

package ui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"

	"talon/internal/config"
)

func TestSetAutostartWritesAndDeletesRunValue(t *testing.T) {
	dir := t.TempDir()
	exeDir := filepath.Join(dir, "bin with space")
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(exeDir, "talon.exe")
	if err := os.WriteFile(exe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := NewCore(filepath.Join(dir, "data with space"))
	c.NodeExe = exe

	cleanup := func() {
		k, err := registry.OpenKey(registry.CURRENT_USER, RegistryRunPath, registry.SET_VALUE)
		if err == nil {
			_ = k.DeleteValue(AutostartValue)
			_ = k.Close()
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	info := c.SetAutostart(true)
	if !info.AutostartEnabled || !info.AutostartMatches {
		if strings.Contains(strings.ToLower(info.Message), "access is denied") {
			t.Skipf("HKCU Run is not writable in this low-integrity sandbox: %s", info.Message)
		}
		t.Fatalf("autostart not enabled: %+v", info)
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, RegistryRunPath, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	value, _, err := k.GetStringValue(AutostartValue)
	_ = k.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(value, `"`+exe+`" node --data-dir "`+c.DataDir+`"`) {
		t.Fatalf("unexpected Run value: %q", value)
	}

	info = c.SetAutostart(false)
	if info.AutostartEnabled {
		t.Fatalf("autostart still enabled: %+v", info)
	}
	k, err = registry.OpenKey(registry.CURRENT_USER, RegistryRunPath, registry.QUERY_VALUE)
	if err == nil {
		_, _, err = k.GetStringValue(AutostartValue)
		_ = k.Close()
	}
	if err == nil {
		t.Fatal("TalonNode value still exists")
	}
	if !errors.Is(err, registry.ErrNotExist) {
		t.Fatalf("unexpected registry error: %v", err)
	}
}

func TestSetStartMinimizedPersists(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "talon.exe")
	if err := os.WriteFile(exe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, dir, config.Values{
		Hub: "ws://127.0.0.1:18790/hub", Token: "tln_test", Name: "box",
	})
	c := NewCore(dir)
	c.NodeExe = exe
	info := c.SetStartMinimized(true)
	if !info.StartMinimized {
		t.Fatalf("not persisted: %+v", info)
	}
	v, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !v.StartMinimized {
		t.Fatal("start_minimized not written to config.toml")
	}
	if info = c.SetStartMinimized(false); info.StartMinimized {
		t.Fatalf("not cleared: %+v", info)
	}
	v, _ = config.Load(dir)
	if v.StartMinimized {
		t.Fatal("start_minimized not cleared")
	}
	if v.Hub != "ws://127.0.0.1:18790/hub" || v.Token != "tln_test" {
		t.Fatal("connection settings were lost")
	}
}
