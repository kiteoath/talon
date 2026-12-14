//go:build !windows

package cuaplugin

import "os/exec"

func hideChildWindow(cmd *exec.Cmd) {}
