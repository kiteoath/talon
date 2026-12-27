//go:build windows

package executor

import (
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

func TestHideConsoleWindowSetsCreateNoWindow(t *testing.T) {
	cmd := exec.Command("cmd.exe", "/c", "echo", "hi")
	hideConsoleWindow(cmd)
	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr is nil")
	}
	if cmd.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatalf("CreationFlags = %#x, want CREATE_NO_WINDOW", cmd.SysProcAttr.CreationFlags)
	}
	if cmd.SysProcAttr.HideWindow {
		t.Fatal("HideWindow must not be set; it is ineffective for GUI children")
	}
}

func TestPrepareProcessCommandSetsCreateNoWindow(t *testing.T) {
	cmd := exec.Command("cmd.exe", "/c", "echo", "hi")
	prepareProcessCommand(cmd)
	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr is nil")
	}
	if cmd.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatalf("CreationFlags = %#x, want CREATE_NO_WINDOW", cmd.SysProcAttr.CreationFlags)
	}
}

func TestShellCommandUsesANSICodePagePrelude(t *testing.T) {
	name, args := shellCommand("hostname")
	if name != "powershell.exe" {
		t.Fatalf("name = %q", name)
	}
	if len(args) == 0 {
		t.Fatal("no args")
	}
	last := args[len(args)-1]
	if !containsString(last, "[Console]::OutputEncoding=[System.Text.Encoding]::Default;") {
		t.Fatalf("prelude does not set ANSI OutputEncoding: %s", last)
	}
	if !containsString(last, "$OutputEncoding=[System.Text.Encoding]::UTF8;") {
		t.Fatalf("prelude lost UTF-8 OutputEncoding: %s", last)
	}
	if containsString(last, "[Console]::OutputEncoding=[System.Text.Encoding]::UTF8") {
		t.Fatalf("prelude still forces UTF-8 console output: %s", last)
	}
}

func containsString(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
