//go:build !windows

package executor

import "syscall"

// browserDetachSysProcAttr 用 Setsid 让浏览器进入新的会话/进程组，成为
// 会话首进程。这样 Talon 退出或终端挂断时，浏览器不会收到 SIGHUP。
func browserDetachSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
