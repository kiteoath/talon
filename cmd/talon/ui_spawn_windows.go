//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

func configureUISpawn(cmd *exec.Cmd) {
	// CREATE_NO_WINDOW keeps talon-ui's console hidden without touching
	// STARTUPINFO.wShowWindow. HideWindow would pass SW_HIDE to the child, and
	// Windows ignores a process's first ShowWindow call in that case, so the
	// settings window stayed invisible (or painted as a white DWM backing
	// store behind the parent console).
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}

// createNoWindow is the Win32 CREATE_NO_WINDOW process creation flag.
const createNoWindow = 0x08000000
