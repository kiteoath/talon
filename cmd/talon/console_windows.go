//go:build windows

package main

import "syscall"

// initConsole 把 Windows 控制台的输入/输出代码页切到 UTF-8（65001）。
//
// 不切会怎样：程序按 UTF-8 写 stdout/stderr，控制台按当前代码页（中文系统是
// 936/GBK）解码，日志里的中文就变成「绛夊緟 Hub 鎵瑰噯」这种乱码。
//
// SetConsoleOutputCP 改的是当前进程挂着的控制台的代码页，参数里没有
// stdout 句柄，所以它跟 stdout 是否被重定向无关。重定向到文件时 fmt 写出的
// 仍是原始 UTF-8 字节，文件内容不受影响；只有终端显示会按 65001 解释。
// 没有控制台（服务、CREATE_NO_WINDOW）时调用失败，返回值忽略即可。
// minimizeConsole minimizes the console window when the user asked the node to
// start minimized. Services and detached starts have no console, so this is a
// no-op there.
func minimizeConsole() {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	user32 := syscall.NewLazyDLL("user32.dll")
	hwnd, _, _ := kernel32.NewProc("GetConsoleWindow").Call()
	if hwnd == 0 {
		return
	}
	_, _, _ = user32.NewProc("ShowWindow").Call(hwnd, 6) // SW_MINIMIZE
}

func initConsole() {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")

	// 输出：让控制台按 UTF-8 解释我们写出去的字节
	if p := kernel32.NewProc("SetConsoleOutputCP"); p.Find() == nil {
		_, _, _ = p.Call(uintptr(65001))
	}
	// 输入：让控制台把键盘/管道输入也按 UTF-8 交给程序
	if p := kernel32.NewProc("SetConsoleCP"); p.Find() == nil {
		_, _, _ = p.Call(uintptr(65001))
	}
}
