//go:build linux

package cuaplugin

import (
	"os/exec"
	"syscall"
)

// detachProcess starts the daemon in its own session so it is not tied to
// Talon's process group or controlling terminal.
func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
