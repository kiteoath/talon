//go:build windows

package executor

import (
	"os/exec"

	"golang.org/x/sys/windows"
)

// hideConsoleWindow 让通过 CreateProcess 拉起的控制台子进程不创建可见的
// 控制台窗口。talond.exe 用 -H windowsgui 编译，自身没有控制台；如果不设
// CREATE_NO_WINDOW，Windows 会给每个控制台子进程（powershell.exe 等）新开
// 一个可见控制台窗口。
//
// 不能用 SysProcAttr.HideWindow（SW_HIDE）：它只是给 GUI 子进程设置
// STARTUPINFO 的 wShowWindow，对控制台程序无效，且 GUI 子进程第一次
// ShowWindow 时会忽略它。CREATE_NO_WINDOW 才是内核级的不创建控制台。
func hideConsoleWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &windows.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
}
