//go:build windows

package ui

import (
	"os/exec"
	"syscall"
)

func platformOpenPath(path string, selectFile bool) error {
	args := []string{path}
	if selectFile {
		args = []string{"/select,", path}
	}
	cmd := exec.Command("explorer.exe", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}
