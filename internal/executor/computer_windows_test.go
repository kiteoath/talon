//go:build windows

package executor

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unsafe"
)

func TestInputLayout(t *testing.T) {
	want := uintptr(28)
	if unsafe.Sizeof(uintptr(0)) == 8 {
		want = 40
	}
	if got := unsafe.Sizeof(input{}); got != want {
		t.Fatalf("INPUT size = %d, want %d for this architecture", got, want)
	}
}

func TestInputDesktopProbe(t *testing.T) {
	// Log rather than fail: go test may legitimately run in a locked or
	// non-interactive session. The real contract path is covered by
	// TestComputerActLocked; this exercises the actual OpenInputDesktop call on
	// the current desktop.
	t.Logf("checkInputDesktop() = %v", checkInputDesktop())
}

func TestParseKeyChord(t *testing.T) {
	tests := []struct {
		in   string
		key  virtualKey
		mods []virtualKey
		ext  bool
	}{
		{in: "ctrl+shift+a", key: 0x41, mods: []virtualKey{vkLControl, vkLShift}},
		{in: "alt+f4", key: 0x73, mods: []virtualKey{vkMenu}},
		{in: "F12", key: 0x7B},
		{in: "esc", key: vkEscape},
		{in: "down", key: vkDown, ext: true},
		{in: "win+r", key: 0x52, mods: []virtualKey{vkLWin}},
		{in: "shift+=", key: 0xBB, mods: []virtualKey{vkLShift}},
	}
	for _, tt := range tests {
		got, err := parseKeyChord(tt.in)
		if err != nil {
			t.Fatalf("parseKeyChord(%q): %v", tt.in, err)
		}
		if got.key != tt.key || got.extended != tt.ext {
			t.Fatalf("parseKeyChord(%q) = key %#x ext %v, want %#x ext %v", tt.in, got.key, got.extended, tt.key, tt.ext)
		}
		if len(got.mods) != len(tt.mods) {
			t.Fatalf("parseKeyChord(%q) mods = %v, want %v", tt.in, got.mods, tt.mods)
		}
		for i := range tt.mods {
			if got.mods[i] != tt.mods[i] {
				t.Fatalf("parseKeyChord(%q) mods = %v, want %v", tt.in, got.mods, tt.mods)
			}
		}
	}

	for _, bad := range []string{"", "ctrl", "ctrl++a", "a+b", "definitely-not-a-key"} {
		if _, err := parseKeyChord(bad); err == nil {
			t.Fatalf("parseKeyChord(%q) succeeded, want invalid params", bad)
		}
	}
}

func TestAbsoluteCoordinate(t *testing.T) {
	tests := []struct {
		pos, size int
		want      uint32
	}{
		{0, 1440, 0},
		{1439, 1440, 65535},
		{719, 1440, 32745},
		{0, 1, 0},
		{-10, 100, 0},
		{100, 100, 65535},
	}
	for _, tt := range tests {
		if got := absoluteCoordinate(tt.pos, tt.size); got != tt.want {
			t.Fatalf("absoluteCoordinate(%d, %d) = %d, want %d", tt.pos, tt.size, got, tt.want)
		}
	}
}

func TestDesktopLockedName(t *testing.T) {
	for _, name := range []string{"Winlogon", "winlogon", "Screen-saver", "Screensaver", "Disconnect"} {
		if !desktopLockedName(name) {
			t.Fatalf("desktopLockedName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"Default", "", "WinSta0"} {
		if desktopLockedName(name) {
			t.Fatalf("desktopLockedName(%q) = true, want false", name)
		}
	}
}

// TestComputerActLocked exercises the contract's locked path without locking
// the developer's workstation. TestInputDesktopProbe calls the real
// OpenInputDesktop check on the current desktop; this test pins the error text
// and exit code the executor emits when that check reports a lock.
func TestComputerActLocked(t *testing.T) {
	old := inputDesktopProbe
	inputDesktopProbe = func() error { return errDesktopLocked }
	defer func() { inputDesktopProbe = old }()

	var out strings.Builder
	res, err := Run(context.Background(), "computer.act",
		json.RawMessage(`{"action":"type","text":"x"}`),
		func(c Chunk) { out.Write(c.Data) })
	if err == nil {
		t.Fatal("Run returned nil error while the input desktop is unavailable")
	}
	if res.ExitCode != 1 {
		t.Fatalf("exit code = %d, want 1", res.ExitCode)
	}
	if got, want := out.String(), `{"error":"DESKTOP_LOCKED"}`; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestComputerActInvalidParams(t *testing.T) {
	var out strings.Builder
	res, err := Run(context.Background(), "computer.act",
		json.RawMessage(`{"action":"click","x":10}`),
		func(c Chunk) { out.Write(c.Data) })
	if err == nil {
		t.Fatal("Run returned nil error for click without y")
	}
	if res.ExitCode != 1 {
		t.Fatalf("exit code = %d, want 1", res.ExitCode)
	}
	if !strings.Contains(out.String(), "invalid params") {
		t.Fatalf("output = %q, want invalid params", out.String())
	}
}
