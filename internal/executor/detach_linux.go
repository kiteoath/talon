//go:build linux

package executor

import (
	"os/exec"
	"syscall"
)

// StartDetached starts exe in a new session so it is not a member of this
// process group and has no controlling terminal. Combined with the child
// ignoring SIGHUP (the updater writes its own log and never relies on stdio),
// this is the equivalent of `setsid nohup ... &` without shelling out.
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
