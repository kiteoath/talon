package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"talon/internal/config"
)

// runRestart restarts this installation's node process without touching a hub
// started from the same binary. It backs the installer's 重启节点 shortcut.
func runRestart(args []string) {
	fs := flag.NewFlagSet("restart", flag.ExitOnError)
	dataDir := fs.String("data-dir", "", "data directory (default: directory of talon.exe)")
	_ = fs.Parse(args)
	if *dataDir == "" {
		*dataDir = defaultDataDir()
	}
	abs, err := filepath.Abs(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon restart: cannot resolve data dir: %v\n", err)
		os.Exit(1)
	}
	// The tray's 重启节点 helper is started while the old node is still
	// shutting down. Wait for it so the restart does not race its cleanup or
	// kill it in the middle of a log flush.
	if raw := strings.TrimSpace(os.Getenv("TALON_RESTART_WAIT_PID")); raw != "" {
		if pid, err := strconv.Atoi(raw); err == nil && pid > 0 {
			waitForRestartTarget(pid)
		}
	}
	values, _ := config.Load(abs)
	if values.Hub == "" || values.Token == "" {
		fmt.Fprintf(os.Stderr, "talon restart: %s is not configured (run `talon ui` first)\n", config.Path(abs))
		os.Exit(2)
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon restart: cannot locate talon.exe: %v\n", err)
		os.Exit(1)
	}
	if err := restartNode(exe, abs); err != nil {
		fmt.Fprintf(os.Stderr, "talon restart: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("talon: node restarted (data-dir=%s)\n", abs)
}

// withoutRestartWaitEnv removes a stale TALON_RESTART_WAIT_PID inherited from
// the process that requested the restart. Without this, a second restart from
// the newly started node would wait on the previous (already dead) PID.
func withoutRestartWaitEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(name, "TALON_RESTART_WAIT_PID") {
			continue
		}
		out = append(out, kv)
	}
	return out
}
