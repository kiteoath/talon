package ui

import (
	"os"
	"path/filepath"

	"talon/internal/executor"
)

// UninstallInfo backs the 危险操作 → 卸载 Talon entry on the 关于 page.
type UninstallInfo struct {
	Available  bool   `json:"available"`
	ScriptPath string `json:"scriptPath"`
	Mode       string `json:"mode"`
	Detail     string `json:"detail"`
}

const uninstallManualDetail = "未找到卸载脚本（可能是绿色安装），请手工删除安装目录"

// GetUninstallInfo detects the installer-provided uninstall entry on the
// current platform. It never returns a fake button: when no script/package
// manager is found Available is false and Detail tells the operator what to do.
func (c *Core) GetUninstallInfo() UninstallInfo {
	return c.platformUninstallInfo()
}

// RunUninstall starts the installer-provided uninstall path detached from this
// process tree. keepConfig=true preserves config.toml and logs/; false removes
// them as well (-PurgeData on Windows, apt purge / data removal on Linux).
//
// The UI deliberately does not delete files itself: Windows invokes the
// installer's uninstall-windows.ps1; Linux delegates to apt (deb) or the
// documented binary removal script. The process may disappear while the
// detached uninstall continues.
func (c *Core) RunUninstall(keepConfig bool) ActionResult {
	info := c.GetUninstallInfo()
	if !info.Available {
		return ActionResult{Message: info.Detail}
	}
	start := c.startUninstallFn
	if start == nil {
		start = executor.StartDetached
	}
	return c.platformRunUninstall(info, keepConfig, start)
}

// uninstallInstallDir resolves the installation directory (the directory of
// talon/talond, falling back to self and then the data directory).
func (c *Core) uninstallInstallDir() string {
	if exe, err := c.nodeExecutable(); err == nil && exe != "" {
		return filepath.Dir(exe)
	}
	if self, err := os.Executable(); err == nil && self != "" {
		return filepath.Dir(self)
	}
	return c.DataDir
}

// findScript returns the first existing regular file among dirs/name.
func findScript(name string, dirs ...string) string {
	seen := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		dir = filepath.Clean(dir)
		if dir == "" || dir == "." || seen[dir] {
			continue
		}
		seen[dir] = true
		candidate := filepath.Join(dir, name)
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			if abs, err := filepath.Abs(candidate); err == nil {
				return abs
			}
			return candidate
		}
	}
	return ""
}
