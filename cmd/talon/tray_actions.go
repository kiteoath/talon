package main

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// launchConfigWindow starts talon-ui in node mode. The tray checks
// findUIBinary before enabling the menu item; if the file disappears later the
// error is logged instead of silently doing nothing.
func launchConfigWindow(dataDir string) error { return launchUIWindow(dataDir, "node") }

// launchHubConfigWindow starts talon-ui in hub mode: the五页 hub 管理界面.
// Same availability rule as the node window — both need talon-ui next to talon.
func launchHubConfigWindow(dataDir string) error { return launchUIWindow(dataDir, "hub") }

func launchUIWindow(dataDir, role string) error {
	uiExe, err := findUIBinary()
	if err != nil {
		return err
	}
	self, _ := os.Executable()
	args := []string{"--role", role, "--data-dir", dataDir}
	if self != "" {
		args = append(args, "--node-exe", self)
	}
	cmd := exec.Command(uiExe, args...)
	configureUISpawn(cmd)
	return startTrayProcess(cmd)
}

// openTrayLogs reveals the newest file in <data-dir>/logs, falling back to the
// directory itself. How a file is revealed is platform-specific (Explorer on
// Windows, xdg-open elsewhere); a failure surfaces in the tray log instead of
// doing nothing.
func openTrayLogs(dataDir string) error {
	logsDir := filepath.Join(dataDir, "logs")
	if latest, err := latestLogFile(logsDir); err == nil && latest != "" {
		if err := openLogFile(latest); err == nil {
			return nil
		}
	}
	if err := openDir(logsDir); err != nil {
		return fmt.Errorf("cannot open %s: %w", logsDir, err)
	}
	return nil
}

// latestLogFile returns the most recently modified regular file in dir.
func latestLogFile(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	type fileInfo struct {
		path string
		mod  int64
	}
	var files []fileInfo
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		files = append(files, fileInfo{path: filepath.Join(dir, entry.Name()), mod: info.ModTime().UnixNano()})
	}
	if len(files) == 0 {
		return "", fmt.Errorf("%s contains no log files", dir)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod > files[j].mod })
	return files[0].path, nil
}

// openDashboard opens an operator-configured dashboard URL. Only HTTP(S) is
// accepted: the tray must never turn config text into an arbitrary file or
// protocol handler launch.
func openDashboard(raw string) error {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("dashboard_url is not an http(s) URL: %q", raw)
	}
	return openURL(raw)
}

// spawnRestartHelper starts a detached `talon restart` that waits for this PID
// to finish graceful shutdown before relaunching the node. The helper uses the
// existing restart command, so a TalonNode scheduled task is still preferred.
func spawnRestartHelper(dataDir string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("cannot locate the talon binary: %w", err)
	}
	cmd := exec.Command(exe, "restart", "--data-dir", dataDir)
	cmd.Env = append(withoutRestartWaitEnv(os.Environ()), fmt.Sprintf("TALON_RESTART_WAIT_PID=%d", os.Getpid()))
	configureDetached(cmd)
	return startTrayProcess(cmd)
}

func startTrayProcess(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	// 必须有人收尸：Unix 上子进程退出后若无人 wait，会留 <defunct> 僵尸
	// （node 是常驻进程，反复点「打开设置」/「查看日志」就会累积一堆）。
	// 早先用 Process.Release() 等于「不 wait」，正是这个来源——Release 只
	// 释放句柄，不回收退出状态。这里换成 goroutine 里的 Wait：托盘动作起的
	// 都是独立进程（设置窗口、notepad、xdg-open、restart helper），守着它们
	// 退出不会阻塞 node 主流程。Windows 没有僵尸概念，但 Wait 一样能把句柄
	// 还干净，两个平台共用同一条路径，不按平台分叉。
	go func() { _ = cmd.Wait() }()
	return nil
}
