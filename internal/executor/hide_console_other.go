//go:build !windows

package executor

import "os/exec"

// hideConsoleWindow 在非 Windows 平台是空实现：没有控制台窗口问题。
func hideConsoleWindow(cmd *exec.Cmd) {
	_ = cmd
}
