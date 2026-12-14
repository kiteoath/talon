//go:build !windows

package main

import "fmt"

func restartNode(exe, dataDir string) error {
	return fmt.Errorf("重启节点命令只支持 Windows")
}

// waitForRestartTarget is only reachable on Windows; the helper environment
// variable is set by the Windows tray.
func waitForRestartTarget(pid int) {}
