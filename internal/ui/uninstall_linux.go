//go:build linux

package ui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	linuxTalonBinary   = "/usr/local/bin/talon"
	linuxTalonUnitPath = "/etc/systemd/system/talon-node.service"
	linuxTalonDataDir  = "/var/lib/talon"
	linuxXDGAutostart  = "talon-node.desktop"
)

func linuxDebInstalled() bool {
	if _, err := os.Stat("/var/lib/dpkg/info/talon.list"); err == nil {
		return true
	}
	out, err := exec.Command("dpkg-query", "-W", "-f=${Status}", "talon").Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), "install ok installed")
}

func linuxInstalledBinary() string {
	candidates := []string{linuxTalonBinary, "/opt/talon/talon"}
	for _, candidate := range candidates {
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			return candidate
		}
	}
	return ""
}

func (c *Core) platformUninstallInfo() UninstallInfo {
	if linuxDebInstalled() {
		script := linuxInstalledBinary()
		if script == "" {
			script = linuxTalonBinary
		}
		return UninstallInfo{
			Available:  true,
			ScriptPath: script,
			Mode:       "linux-deb",
			Detail: "将通过安装包管理器卸载：systemctl stop talon-node && apt remove talon；" +
				"默认保留 /var/lib/talon 中的 config.toml 与 logs/（可另选 purge）。",
		}
	}
	if binary := linuxInstalledBinary(); binary != "" {
		return UninstallInfo{
			Available:  true,
			ScriptPath: binary,
			Mode:       "linux-binary",
			Detail: "将停止并禁用 talon-node 服务、移除自启项并删除 " + binary + "；" +
				"默认保留 config.toml 与 logs/（可另选是否一并删除）。",
		}
	}
	return UninstallInfo{
		Available: false,
		Mode:      "manual",
		Detail:    uninstallManualDetail + "：" + c.uninstallInstallDir(),
	}
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (c *Core) platformRunUninstall(info UninstallInfo, keepConfig bool,
	start func(exe string, args []string, dir string, env []string) (int, error)) ActionResult {
	var script string
	switch info.Mode {
	case "linux-deb":
		action := "remove"
		if !keepConfig {
			action = "purge"
		}
		script = "systemctl stop talon-node 2>/dev/null || true; " +
			"systemctl disable talon-node 2>/dev/null || true; " +
			"apt-get -y " + action + " talon"
	case "linux-binary":
		dataDir := strings.TrimSpace(c.DataDir)
		if dataDir == "" {
			dataDir = linuxTalonDataDir
		}
		parts := []string{
			"systemctl disable --now talon-node 2>/dev/null || true",
			"rm -f " + shellSingleQuote(linuxTalonUnitPath),
			"systemctl daemon-reload 2>/dev/null || true",
			"rm -f " + shellSingleQuote(info.ScriptPath),
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			parts = append(parts, "rm -f "+shellSingleQuote(filepath.Join(home, ".config", "autostart", linuxXDGAutostart)))
		}
		if !keepConfig {
			parts = append(parts, "rm -rf "+shellSingleQuote(dataDir))
		}
		script = strings.Join(parts, "; ")
	default:
		return ActionResult{Message: "当前卸载模式不受支持：" + info.Mode}
	}
	pid, err := start("/bin/sh", []string{"-c", script}, "/", nil)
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
