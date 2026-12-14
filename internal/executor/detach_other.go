//go:build !windows && !linux

package executor

import (
	"os/exec"
	"syscall"
)

// StartDetached is the portable fallback. It starts a new session where the
// platform supports it; only Windows and Linux are release targets.
func StartDetached(exe string, args []string, dir string, env []string) (int, error) {
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}
