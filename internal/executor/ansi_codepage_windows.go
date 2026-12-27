//go:build windows

package executor

import "golang.org/x/sys/windows"

// systemANSICodePage 返回当前 Windows 系统的 ANSI 代码页（ACP）。
// 中文系统通常是 936（GBK）；开启“Beta: 使用 Unicode UTF-8 提供全球语言
// 支持”后是 65001。
func systemANSICodePage() uint32 {
	return windows.GetACP()
}
