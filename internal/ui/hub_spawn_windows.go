//go:build windows

package ui

import (
	"os/exec"
	"syscall"
)

// configureHubSpawn detaches the hub started from the UI so closing the window
// does not take the hub down and no console flashes on screen. The hub writes
// its diagnostics to <data-dir>/logs through its own logging setup.
func configureHubSpawn(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x00000008 | 0x00000200, // DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP
	}
}
