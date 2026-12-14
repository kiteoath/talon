//go:build windows

package executor

import "syscall"

// Windows 的 DETACHED_PROCESS 没有导出到 syscall 包（只有
// CREATE_NEW_PROCESS_GROUP 有），按 Win32 头文件里的值写死。
const (
	cdpDetachedProcess       = 0x00000008
	cdpCreateNewProcessGroup = 0x00000200
)

// browserDetachSysProcAttr 让浏览器脱离 Talon 的控制台和进程组。Talon
// 退出时不会向它发控制台信号，浏览器也不会因为继承的控制台被销毁而退出。
func browserDetachSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags: cdpDetachedProcess | cdpCreateNewProcessGroup,
	}
}
