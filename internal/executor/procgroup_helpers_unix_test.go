//go:build !windows

package executor

// 进程树契约测试用的平台 helper（Unix）。

import "syscall"

func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

func killPID(pid int) {
	_ = syscall.Kill(pid, syscall.SIGKILL)
}
