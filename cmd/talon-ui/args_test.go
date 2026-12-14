package main

import (
	"strings"
	"testing"
)

func TestParseArgsContract(t *testing.T) {
	cfg, help, err := parseArgs([]string{
		"--data-dir", `C:\data\ui`,
		"--node-exe", `C:\bin\talon.exe`,
		"--role", "hub",
	})
	if err != nil || help {
		t.Fatalf("parseArgs: help=%v err=%v", help, err)
	}
	if cfg.dataDir != `C:\data\ui` || cfg.nodeExe != `C:\bin\talon.exe` || cfg.role != "hub" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestParseArgsDefaults(t *testing.T) {
	cfg, help, err := parseArgs(nil)
	if err != nil || help {
		t.Fatalf("parseArgs: help=%v err=%v", help, err)
	}
	if cfg.role != "node" || cfg.dataDir != "" || cfg.nodeExe != "" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestParseArgsRejectsUnknown(t *testing.T) {
	_, _, err := parseArgs([]string{"--bogus"})
	if err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("expected unknown flag error, got %v", err)
	}
}

func TestParseArgsRejectsPositional(t *testing.T) {
	_, _, err := parseArgs([]string{"--data-dir", `C:\data`, "extra"})
	if err == nil || !strings.Contains(err.Error(), "unexpected argument") {
		t.Fatalf("expected positional error, got %v", err)
	}
}

func TestParseArgsRejectsRole(t *testing.T) {
	_, _, err := parseArgs([]string{"--role", "server"})
	if err == nil || !strings.Contains(err.Error(), "--role") {
		t.Fatalf("expected role error, got %v", err)
	}
}

func TestParseArgsHelp(t *testing.T) {
	_, help, err := parseArgs([]string{"--help"})
	if err != nil || !help {
		t.Fatalf("help=%v err=%v", help, err)
	}
}
