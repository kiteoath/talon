//go:build linux

package executor

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// TestLinuxDesktopUnavailable exercises the degradation contract for a DISPLAY
// that cannot be connected to. :65535 is used because no real X server uses it;
// the test changes only this process's environment and restores it afterwards.
func TestLinuxDesktopUnavailable(t *testing.T) {
	oldDisplay, hadDisplay := os.LookupEnv("DISPLAY")
	oldXAuth, hadXAuth := os.LookupEnv("XAUTHORITY")
	t.Cleanup(func() {
		if hadDisplay {
			_ = os.Setenv("DISPLAY", oldDisplay)
		} else {
			_ = os.Unsetenv("DISPLAY")
		}
		if hadXAuth {
			_ = os.Setenv("XAUTHORITY", oldXAuth)
		} else {
			_ = os.Unsetenv("XAUTHORITY")
		}
	})
	_ = os.Setenv("DISPLAY", ":65535")

	if linuxDesktopAvailable() {
		t.Fatal("linuxDesktopAvailable() = true for an unreachable display")
	}

	for _, action := range []string{"computer.act", "screen.snapshot"} {
		var out strings.Builder
		params := json.RawMessage(`{"action":"type","text":"x"}`)
		if action == "screen.snapshot" {
			params = json.RawMessage(`{"format":"png"}`)
		}
		res, err := Run(context.Background(), action, params, func(c Chunk) {
			out.Write(c.Data)
		})
		if err == nil {
			t.Fatalf("%s returned nil error without an X server", action)
		}
		if res.ExitCode != 1 {
			t.Fatalf("%s exit code = %d, want 1", action, res.ExitCode)
		}
		if got, want := out.String(), `{"error":"DESKTOP_UNAVAILABLE"}`; got != want {
			t.Fatalf("%s output = %q, want %q", action, got, want)
		}
	}
}
