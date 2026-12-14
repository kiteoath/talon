//go:build !windows && !linux

package ui

import "fmt"

func (c *Core) platformAutostartStatus(expected string) StartupInfo {
	return StartupInfo{
		Supported: false,
		Message:   fmt.Sprintf("开机自启只支持 Windows（当前 %s）。", platformName()),
	}
}

func (c *Core) platformSetAutostart(enabled bool, expected string) error {
	return fmt.Errorf("开机自启只支持 Windows")
}

func platformName() string {
	return "非 Windows"
}

func (c *Core) platformCrashRestartSupport(info StartupInfo) (bool, string) {
	return false, "不支持：当前平台没有可区分退出码的自启监管机制。"
}
