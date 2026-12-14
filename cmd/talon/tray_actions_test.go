package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLatestLogFilePicksNewest(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "talon-old.log")
	newest := filepath.Join(dir, "talon-new.log")
	if err := os.WriteFile(old, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newest, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	got, err := latestLogFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != newest {
		t.Fatalf("latestLogFile() = %q, want %q", got, newest)
	}
}

func TestLatestLogFileEmptyDirectory(t *testing.T) {
	if got, err := latestLogFile(t.TempDir()); err == nil || got != "" {
		t.Fatalf("latestLogFile(empty) = %q, %v", got, err)
	}
}

func TestOpenDashboardRejectsNonHTTPS(t *testing.T) {
	for _, raw := range []string{"", "file:///tmp/x", "ws://hub.example/hub", "https://", "/relative"} {
		if err := openDashboard(raw); err == nil {
			t.Fatalf("openDashboard(%q) unexpectedly succeeded", raw)
		}
	}
}

func TestWithoutRestartWaitEnv(t *testing.T) {
	in := []string{
		"PATH=C:\\Windows",
		"TALON_RESTART_WAIT_PID=123",
		"talon_restart_wait_pid=456",
		"KEEP=1",
	}
	out := withoutRestartWaitEnv(in)
	if len(out) != 2 || out[0] != "PATH=C:\\Windows" || out[1] != "KEEP=1" {
		t.Fatalf("withoutRestartWaitEnv() = %#v", out)
	}
}
