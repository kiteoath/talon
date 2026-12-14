//go:build windows

package ui

import (
	"fmt"
	"path/filepath"
	"strings"
)

const uninstallScriptName = "uninstall-windows.ps1"

func (c *Core) platformUninstallInfo() UninstallInfo {
	script := findScript(uninstallScriptName, c.uninstallInstallDir(), c.DataDir)
	if script != "" {
		return UninstallInfo{
			Available:  true,
			ScriptPath: script,
			Mode:       "windows-script",
			Detail: "将调用安装器自带的 " + script + "：删除程序文件、自启项、快捷方式；" +
				"默认保留 config.toml 与 logs/（可另选是否一并删除）。",
		}
	}
	return UninstallInfo{
		Available: false,
		Mode:      "manual",
		Detail:    uninstallManualDetail + "：" + c.uninstallInstallDir(),
	}
}

func (c *Core) platformRunUninstall(info UninstallInfo, keepConfig bool,
	start func(exe string, args []string, dir string, env []string) (int, error)) ActionResult {
	installDir := filepath.Dir(info.ScriptPath)
	inner := []string{
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-File", info.ScriptPath,
		"-InstallDir", installDir,
	}
	if !keepConfig {
		inner = append(inner, "-PurgeData")
	}
	quoted := make([]string, 0, len(inner))
	for _, arg := range inner {
		quoted = append(quoted, psQuote(arg))
	}
	// The outer PowerShell is started through executor.StartDetached so the
	// uninstall survives this process tree. It waits briefly (giving RunUninstall
	// time to answer the UI), then uses Start-Process -Wait for the actual
	// uninstall-windows.ps1 run.
	command := "Start-Sleep -Milliseconds 800; " +
		"Start-Process -FilePath 'powershell.exe' -ArgumentList @(" + strings.Join(quoted, ",") + ") -Wait"
	args := []string{
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-Command", command,
	}
	pid, err := start("powershell.exe", args, installDir, nil)
	if err != nil {
		return ActionResult{Message: "启动卸载脚本失败：" + err.Error()}
	}
	msg := "已启动卸载脚本（" + info.ScriptPath + "），卸载在后台继续，本窗口可能随后被关闭。"
	if keepConfig {
		msg += "已选择保留 config.toml 与 logs/。"
	} else {
		msg += "已选择同时删除 config.toml 与 logs/。"
	}
	if pid > 0 {
		msg += fmt.Sprintf("（PID %d）", pid)
	}
	return ActionResult{OK: true, Message: msg}
}
