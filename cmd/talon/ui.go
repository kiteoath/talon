package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// runUI launches the separate talon-ui.exe process and returns immediately. The
// launcher must not stay alive: the UI's one-click updater replaces talon.exe,
// which is impossible while this image is running.
func runUI(args []string) {
	fs := flag.NewFlagSet("ui", flag.ExitOnError)
	dataDir := fs.String("data-dir", "", "data directory (default: directory of talon.exe)")
	role := fs.String("role", "node", "window role: node (settings) or hub (management)")
	_ = fs.Parse(args)
	*role = strings.ToLower(strings.TrimSpace(*role))
	if *role != "node" && *role != "hub" {
		fmt.Fprintf(os.Stderr, "talon ui: --role must be node or hub (got %q)\n", *role)
		os.Exit(2)
	}
	if *dataDir == "" {
		*dataDir = defaultDataDir()
	}
	abs, err := filepath.Abs(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon ui: cannot resolve data dir: %v\n", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "talon ui: cannot create data dir: %v\n", err)
		os.Exit(1)
	}
	uiExe, err := findUIBinary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon ui: %v\n", err)
		os.Exit(1)
	}
	self, _ := os.Executable()
	cmdArgs := []string{"--data-dir", abs}
	// Keep the legacy node launch argument list byte-for-byte identical.
	if *role != "node" {
		cmdArgs = append([]string{"--role", *role}, cmdArgs...)
	}
	if self != "" {
		if absSelf, err := filepath.Abs(self); err == nil {
			cmdArgs = append(cmdArgs, "--node-exe", absSelf)
		}
	}
	cmd := exec.Command(uiExe, cmdArgs...)
	configureUISpawn(cmd)
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "talon ui: cannot start %s: %v\n", uiExe, err)
		os.Exit(1)
	}
	_ = cmd.Process.Release()
}

// canOpenUIWindow reports whether talon-ui can be located next to talon. Both
// the node and hub tray menus use it to decide between an enabled item and a
// disabled one — a menu entry that silently does nothing is worse than a
// visibly disabled one.
func canOpenUIWindow() bool {
	_, err := findUIBinary()
	return err == nil
}

func findUIBinary() (string, error) {
	name := uiBinaryName()
	var candidates []string
	if env := os.Getenv("TALON_UI_EXE"); env != "" {
		candidates = append(candidates, env)
	}
	exe, _ := os.Executable()
	exeDir := ""
	if exe != "" {
		exeDir = filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, name),
			filepath.Join(exeDir, "build", "bin", name),
			filepath.Join(exeDir, "cmd", "talon-ui", "build", "bin", name),
		)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(wd, name),
			filepath.Join(wd, "build", "bin", name),
			filepath.Join(wd, "cmd", "talon-ui", "build", "bin", name),
		)
	}
	seen := make(map[string]bool)
	for _, c := range candidates {
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("找不到 %s（先运行 `wails build`，或安装完整安装包）", name)
}
