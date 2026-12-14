//go:build !windows

package executor

import (
	"os/exec"
	"syscall"
)

// processTree 在 Unix 上用独立进程组管理命令的进程树：prepare 设置
// Setpgid，使命令成为新进程组组长；kill 向整个进程组发 SIGKILL。
// 这不提供 Windows Job Object 那样的“父进程崩溃也兜底”能力，但能覆盖
// 超时取消与显式 kill 两条路径。
type processTree struct {
	pgid int
}

func newProcessTree() (*processTree, error) {
	return &processTree{}, nil
}

func (t *processTree) prepare(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func (t *processTree) attach(cmd *exec.Cmd) error {
	t.pgid = cmd.Process.Pid
	return nil
}

func (t *processTree) kill() {
	if t.pgid > 0 {
		_ = syscall.Kill(-t.pgid, syscall.SIGKILL)
	}
}

func (t *processTree) close() {}
