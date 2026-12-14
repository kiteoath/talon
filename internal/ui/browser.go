package ui

// 浏览器设置页的后端：复用 executor 的探测 / 解析 / 下载逻辑，不在这里写
// 第二份浏览器发现规则。UI 进程自己不跑 launch，只负责展示与保存。

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"talon/internal/config"
	"talon/internal/executor"
)

// BrowserCandidate is one auto-detected browser shown on the settings page.
type BrowserCandidate struct {
	Path  string `json:"path"`
	Label string `json:"label"` // Edge / Chrome / Chromium
}

// BrowserSettings backs the settings page and `talon browser status`.
type BrowserSettings struct {
	Executable string `json:"executable"` // config value; "" = auto
	// ProfileDir is config.browser_profile_dir; "" = automatic candidates.
	ProfileDir string `json:"profileDir"`
	// Proxy is config.browser_proxy; "" = ensure falls back to HTTPS_PROXY /
	// HTTP_PROXY.
	Proxy      string             `json:"proxy"`
	Runtime    string             `json:"runtime"` // "" | chromium | playwright
	Candidates []BrowserCandidate `json:"candidates"`
	AutoPath   string             `json:"autoPath"`

	// 两个运行时各自的安装状态。
	ChromiumInstalled   bool   `json:"chromiumInstalled"`
	ChromiumPath        string `json:"chromiumPath"`
	ChromiumVersion     string `json:"chromiumVersion"`
	PlaywrightInstalled bool   `json:"playwrightInstalled"`
	PlaywrightPath      string `json:"playwrightPath"`
	// PlaywrightVersion 是缓存目录里的 chromium revision（例如 1259）；Talon
	// 自己的 browsers/playwright 目录没有 revision，此时为空。
	PlaywrightVersion string `json:"playwrightVersion"`
	// PlaywrightSource 是 bundled / env / cache；未安装时为空。
	PlaywrightSource string `json:"playwrightSource"`

	Message string `json:"message"`
}

// GetBrowserSettings probes the host and reads config.toml. It never mutates
// the configuration; it only injects the same defaults into executor so a
// subsequent EnsureBrowserRuntime call uses this data directory.
func (c *Core) GetBrowserSettings() BrowserSettings {
	values, cfgErr := config.Load(c.DataDir)
	executable := strings.TrimSpace(values.BrowserExecutable)
	profileDir := strings.TrimSpace(values.BrowserProfileDir)
	runtimeName := strings.TrimSpace(values.BrowserRuntime)
	proxy := strings.TrimSpace(values.BrowserProxy)
	executor.SetBrowserDefaults(executable, runtimeName, c.DataDir)
	executor.SetBrowserSandbox(values.BrowserSandbox)
	executor.SetBrowserProfileDir(profileDir)
	executor.SetBrowserProxy(proxy)

	detected := executor.DetectBrowsers()
	out := BrowserSettings{
		Executable: executable,
		ProfileDir: profileDir,
		Proxy:      proxy,
		Runtime:    runtimeName,
		Candidates: make([]BrowserCandidate, 0, len(detected)),
	}
	for _, candidate := range detected {
		out.Candidates = append(out.Candidates, BrowserCandidate{
			Path: candidate.Path, Label: candidate.Label,
		})
	}
	if len(detected) > 0 {
		out.AutoPath = detected[0].Path
	}
	out.ChromiumInstalled, out.ChromiumPath, out.ChromiumVersion = executor.ChromiumStatus(c.DataDir)
	out.PlaywrightPath, out.PlaywrightSource = executor.FindPlaywrightExecutableWithSource(c.DataDir)
	if out.PlaywrightPath != "" {
		out.PlaywrightInstalled = true
		out.PlaywrightVersion = executor.PlaywrightVersion(out.PlaywrightPath)
		if out.PlaywrightSource == "" {
			// 探测得到路径却判不出来源时按默认缓存标注，别把 UI 留空。
			out.PlaywrightSource = "cache"
		}
	} else {
		out.PlaywrightSource = ""
	}

	switch {
	case cfgErr != nil:
		out.Message = "读取 config.toml 失败：" + cfgErr.Error()
	case executable != "":
		if st, err := os.Stat(executable); err != nil {
			out.Message = "已配置的浏览器路径不可用：" + err.Error()
		} else if st.IsDir() {
			out.Message = "已配置的浏览器路径是一个目录：" + executable
		} else {
			out.Message = "使用设置页指定的浏览器：" + executable
		}
	case runtimeName == "chromium":
		if out.ChromiumInstalled {
			out.Message = "使用 Chromium 运行时：" + out.ChromiumPath
			if out.ChromiumVersion != "" {
				out.Message += "（版本 " + out.ChromiumVersion + "）"
			}
		} else {
			out.Message = "已选择 chromium 运行时，但还没下载：先运行 talon browser ensure chromium。"
		}
	case runtimeName == "playwright":
		if out.PlaywrightInstalled {
			out.Message = "使用 Playwright 运行时：" + out.PlaywrightPath
			if out.PlaywrightSource == "env" {
				out.Message += "；来自 PLAYWRIGHT_BROWSERS_PATH（可能由其他工具提供）"
			}
		} else {
			out.Message = "已选择 playwright 运行时，但还没安装：先运行 talon browser ensure playwright。"
		}
	case runtimeName != "":
		out.Message = "browser_runtime 非法：" + runtimeName + "（可选 chromium / playwright，留空为自动探测）。"
	case out.AutoPath != "":
		out.Message = "自动探测，将使用：" + out.AutoPath
	default:
		out.Message = "没有探测到浏览器。请安装 Edge/Chrome/Chromium，或在设置页手动指定路径。"
	}
	return out
}

// SaveBrowserSettings validates and persists the browser keys. A non-empty
// executable must exist, and a non-empty profile directory must be creatable
// and writable: launch treats both as authoritative and would fail later
// instead of falling back. An empty profileDir clears browser_profile_dir.
//
// proxy is optional so existing three-argument callers keep compiling. When
// supplied it is authoritative: a non-empty value saves browser_proxy, an
// empty value clears it. When omitted, the existing browser_proxy is preserved.
func (c *Core) SaveBrowserSettings(executable, runtimeName, profileDir string, proxy ...string) BrowserSettings {
	executable = strings.TrimSpace(executable)
	runtimeName = strings.TrimSpace(runtimeName)
	profileDir = strings.TrimSpace(profileDir)
	setProxy := len(proxy) > 0
	proxyValue := ""
	if setProxy {
		proxyValue = strings.TrimSpace(proxy[0])
	}
	if err := config.ValidateBrowserRuntime(runtimeName); err != nil {
		out := c.GetBrowserSettings()
		out.Message = "未保存：" + err.Error() + "。"
		return out
	}
	if executable != "" {
		st, err := os.Stat(executable)
		if err != nil {
			out := c.GetBrowserSettings()
			out.Message = "未保存：浏览器路径不存在或不可读（" + err.Error() + "）。"
			return out
		}
		if st.IsDir() {
			out := c.GetBrowserSettings()
			out.Message = "未保存：浏览器路径是一个目录，需要可执行文件。"
			return out
		}
	}
	if profileDir != "" {
		abs, err := filepath.Abs(profileDir)
		if err != nil {
			out := c.GetBrowserSettings()
			out.Message = "未保存：CDP profile 目录无效（" + err.Error() + "）。"
			return out
		}
		profileDir = abs
		if err := os.MkdirAll(profileDir, 0o700); err != nil {
			out := c.GetBrowserSettings()
			out.Message = "未保存：CDP profile 目录无法创建（" + err.Error() + "）。"
			return out
		}
		if err := probeWritableProfileDir(profileDir); err != nil {
			out := c.GetBrowserSettings()
			out.Message = "未保存：CDP profile 目录不可写（" + err.Error() + "）。"
			return out
		}
	}
	var saveErr error
	if setProxy {
		saveErr = config.SaveBrowserSettingsWithProxy(c.DataDir, executable, runtimeName, profileDir, proxyValue)
	} else {
		saveErr = config.SaveBrowserSettings(c.DataDir, executable, runtimeName, profileDir)
	}
	if saveErr != nil {
		out := c.GetBrowserSettings()
		out.Message = "保存失败：" + saveErr.Error()
		return out
	}
	out := c.GetBrowserSettings()
	out.Message = "已保存浏览器设置。重启 `talon node` 后生效。"
	return out
}

// probeWritableProfileDir proves the directory accepts a new file and removes
// the probe again. Chromium exits 21 when its profile directory is read-only,
// so the settings page should reject a path that cannot possibly work.
func probeWritableProfileDir(dir string) error {
	probe, err := os.CreateTemp(dir, ".talon-write-probe-*")
	if err != nil {
		return err
	}
	name := probe.Name()
	_, writeErr := probe.WriteString("talon")
	closeErr := probe.Close()
	_ = os.Remove(name)
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

// EnsureBrowserRuntime installs one full-browser runtime into
// <data-dir>/browsers. It is explicit only: nothing calls it behind the user's
// back. Downloads can take minutes, so the deadline is five minutes.
func (c *Core) EnsureBrowserRuntime(runtimeName string) ActionResult {
	runtimeName = strings.TrimSpace(runtimeName)
	values, _ := config.Load(c.DataDir)
	executor.SetBrowserDefaults(
		strings.TrimSpace(values.BrowserExecutable), strings.TrimSpace(values.BrowserRuntime), c.DataDir)
	executor.SetBrowserSandbox(values.BrowserSandbox)
	executor.SetBrowserProfileDir(values.BrowserProfileDir)
	executor.SetBrowserProxy(values.BrowserProxy)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res, err := executor.EnsureBrowserRuntime(ctx, runtimeName)
	if err != nil {
		return ActionResult{Message: err.Error()}
	}
	label := res.Runtime
	if label == "" {
		label = runtimeName
	}
	if res.Already {
		msg := fmt.Sprintf("%s 运行时已在位：%s", label, res.Path)
		if res.Version != "" {
			msg += "（版本 " + res.Version + "）"
		}
		return ActionResult{OK: true, Message: msg}
	}
	msg := fmt.Sprintf("%s 下载完成：%s", label, res.Path)
	if res.Version != "" {
		msg += "（版本 " + res.Version + "，" + FormatBytes(res.Bytes) + "）"
	} else if res.Bytes > 0 {
		msg += "（" + FormatBytes(res.Bytes) + "）"
	}
	return ActionResult{OK: true, Message: msg}
}

// BrowserUpdateCheck backs the settings page "可升级" badge. When both remote
// sources are unreachable, Error carries the readable reason and both results
// stay at their zero value (no badge, no panic). A single-source failure is
// reported in that runtime's Message instead.
type BrowserUpdateCheck struct {
	Chromium   executor.BrowserCheckResult `json:"chromium"`
	Playwright executor.BrowserCheckResult `json:"playwright"`
	Error      string                      `json:"error"`
}

// CheckBrowserUpdates compares both installed runtimes against their remote
// latest versions (Chrome for Testing stable / Playwright browsers.json). It
// never downloads anything.
func (c *Core) CheckBrowserUpdates() BrowserUpdateCheck {
	values, _ := config.Load(c.DataDir)
	executor.SetBrowserDefaults(
		strings.TrimSpace(values.BrowserExecutable), strings.TrimSpace(values.BrowserRuntime), c.DataDir)
	executor.SetBrowserSandbox(values.BrowserSandbox)
	executor.SetBrowserProfileDir(values.BrowserProfileDir)
	executor.SetBrowserProxy(values.BrowserProxy)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	results, err := executor.CheckBrowserRuntimes(ctx)
	out := BrowserUpdateCheck{}
	if err != nil {
		out.Error = err.Error()
		return out
	}
	for _, res := range results {
		switch res.Runtime {
		case "chromium":
			out.Chromium = res
		case "playwright":
			out.Playwright = res
		}
	}
	return out
}

// CheckBrowserRuntime is the `talon browser check` backend: one runtime, one
// remote version read, exit-code mapping left to the caller.
func (c *Core) CheckBrowserRuntime(runtimeName string) (executor.BrowserCheckResult, error) {
	values, _ := config.Load(c.DataDir)
	executor.SetBrowserDefaults(
		strings.TrimSpace(values.BrowserExecutable), strings.TrimSpace(values.BrowserRuntime), c.DataDir)
	executor.SetBrowserSandbox(values.BrowserSandbox)
	executor.SetBrowserProfileDir(values.BrowserProfileDir)
	executor.SetBrowserProxy(values.BrowserProxy)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return executor.CheckBrowserRuntime(ctx, runtimeName)
}
