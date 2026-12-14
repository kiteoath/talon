//go:build windows

package cuaplugin

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// detachProcess creates a new process group and detaches the daemon from
// Talon's console/process tree. Combined with Process.Release after Start,
// Talon exiting does not take the daemon down.
func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
	}
}
