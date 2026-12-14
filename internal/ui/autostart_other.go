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
