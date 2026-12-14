//go:build !windows && !linux

package cuaplugin

import "os/exec"

func detachProcess(cmd *exec.Cmd) {}
