package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"talon/internal/config"
)

func TestHubConfigLastSavedAtFromMtime(t *testing.T) {
	dir := t.TempDir()
	writeConfigText(t, dir, "node_token = \"tln_saved\"\n")
	stamp := time.Date(2026, 2, 3, 4, 5, 6, 0, time.Local)
	path := config.Path(dir)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}

	h := NewHub(NewCore(dir))
	h.HubBaseURL = "http://127.0.0.1:1"
	cfg := h.GetHubConfig()
	want := stamp.Format("2006-01-02 15:04:05")
	if cfg.LastSavedAt != want {
		t.Fatalf("LastSavedAt = %q, want %q", cfg.LastSavedAt, want)
	}

	// The Wails JSON contract must expose the requested snake_case key.
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"last_saved_at":"`+want+`"`) {
		t.Fatalf("json missing last_saved_at: %s", raw)
	}
}

func TestHubConfigLastSavedAtEmptyWithoutFile(t *testing.T) {
	dir := t.TempDir()
	h := NewHub(NewCore(dir))
	h.HubBaseURL = "http://127.0.0.1:1"
	cfg := h.GetHubConfig()
	if cfg.LastSavedAt != "" {
		t.Fatalf("LastSavedAt = %q, want empty when config.toml is absent", cfg.LastSavedAt)
	}
	if _, err := os.Stat(config.Path(dir)); !os.IsNotExist(err) {
		t.Fatalf("fixture unexpectedly has config.toml: %v", err)
	}
}

func TestGetVersionIncludesAboutFields(t *testing.T) {
	dir := t.TempDir()
	c := NewCore(dir)
	v := c.GetVersion()
	if !strings.HasPrefix(v.GoVersion, "go") {
		t.Fatalf("GoVersion = %q, want runtime.Version()", v.GoVersion)
	}
	if v.License != LicenseNote || !strings.Contains(v.License, "LICENSE") {
		t.Fatalf("License = %q", v.License)
	}
	if v.ConfigPath != config.Path(dir) {
		t.Fatalf("ConfigPath = %q, want %q", v.ConfigPath, config.Path(dir))
	}
	if v.LogDir != filepath.Join(dir, "logs") {
		t.Fatalf("LogDir = %q, want %q", v.LogDir, filepath.Join(dir, "logs"))
	}
}

func TestGetLogsReturnsLast200Lines(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	for i := 1; i <= 250; i++ {
		b.WriteString("line ")
		b.WriteString(itoa(i))
		b.WriteByte('\n')
	}
	writeTestLog(t, dir, "talon-20260102.log", b.String())

	c := NewCore(dir)
	l := c.GetLogs()
	if len(l.Lines) != 200 || !l.Truncated {
		t.Fatalf("lines=%d truncated=%v, want 200/true", len(l.Lines), l.Truncated)
	}
	if l.Lines[0] != "line 51" || l.Lines[199] != "line 250" {
		t.Fatalf("first=%q last=%q", l.Lines[0], l.Lines[199])
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
