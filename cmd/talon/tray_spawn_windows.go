//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// configureDetached starts helper processes without flashing a console and
// without tying their lifetime to the tray process.
func configureDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x00000008 | 0x00000200, // DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP
	}
}
