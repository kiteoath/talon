//go:build windows

package cuaplugin

import (
	"os/exec"
	"syscall"
)

// hideChildWindow keeps the long-lived `cua-driver mcp` child from flashing a
// console window. Talon's own daemon spawn uses detachProcess; the MCP child is
// deliberately owned by Talon, so only the window is hidden.
func hideChildWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
}
