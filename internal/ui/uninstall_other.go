//go:build !windows && !linux

package ui

func (c *Core) platformUninstallInfo() UninstallInfo {
	return UninstallInfo{
		Available: false,
		Mode:      "manual",
		Detail:    uninstallManualDetail + "：" + c.uninstallInstallDir(),
	}
}

func (c *Core) platformRunUninstall(info UninstallInfo, keepConfig bool,
	start func(exe string, args []string, dir string, env []string) (int, error)) ActionResult {
	return ActionResult{Message: info.Detail}
}
