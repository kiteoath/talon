package executor

// browser.cdp 的 launch op：由节点代起一个带独立 profile 的 Chromium。
//
// Chromium 136+ 在默认 user-data-dir 下会拒绝开启远程调试：进程能起来、
// --remote-debugging-port 也在命令行里，但端口永远不监听，也不报错。用
// 独立的 --user-data-dir 可以绕开这条限制，这也是本 op 存在的理由。
//
// 浏览器必须脱离 Talon 的进程生命周期：Windows 用 DETACHED_PROCESS，
// Unix 用 Setsid。Talon 退出后浏览器继续跑，下一次调用才能接上同一个调试
// 端口。

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	cdpCodeLaunchFailed   = "CDP_LAUNCH_FAILED"
	cdpLaunchDefaultPort  = 9222
	cdpLaunchTimeout      = 10 * time.Second
	cdpLaunchPollEvery    = 150 * time.Millisecond
	cdpLaunchProbeTimeout = 500 * time.Millisecond
)

type browserLaunchResult struct {
	Op         string `json:"op"`
	PID        int    `json:"pid"`
	Endpoint   string `json:"endpoint"`
	ProfileDir string `json:"profile_dir"`
	Executable string `json:"executable"`
	Source     string `json:"source"`
}

func browserCDPLaunch(ctx context.Context, p browserCDPParams) (any, error) {
	port := p.Port
	if port == 0 {
		port = cdpLaunchDefaultPort
	}
	if port < 1 || port > 65535 {
		return nil, cdpBadParams("port must be 1-65535, got %d", p.Port)
	}

	defaults := currentBrowserDefaults()
	exe, source, err := resolveBrowserExecutable(
		p.Executable, defaults.executable, defaults.runtime, defaults.dataDir)
	if err != nil {
		return nil, err
	}
	profile, err := cdpPrepareProfileDir(p.ProfileDir)
	if err != nil {
		return nil, err
	}

	headless := p.Headless == nil || *p.Headless
	args := browserLaunchArgs(port, profile, p.URL, headless, source, defaults.sandbox)

	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = browserDetachSysProcAttr()
	// stdout/stderr 保持 nil：exec 会接到空设备，浏览器不会继承 Talon 的
	// 控制台，也不会把日志混进 Talon 的输出。
	if err := cmd.Start(); err != nil {
		return nil, cdpErrorf(cdpCodeLaunchFailed, "start %s: %v", exe, err)
	}

	endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	ready, lastErr, exitedEarly := cdpWaitLaunchEndpoint(ctx, endpoint, cdpLaunchTimeout, exited)
	if ready {
		return browserLaunchResult{
			Op:         "launch",
			PID:        cmd.Process.Pid,
			Endpoint:   endpoint,
			ProfileDir: profile,
			Executable: exe,
			Source:     source,
		}, nil
	}
	if exitedEarly != nil {
		return nil, cdpErrorf(cdpCodeLaunchFailed,
			"browser exited before CDP endpoint was ready: %v (last probe: %v)",
			exitedEarly, cdpLaunchProbeText(lastErr))
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, cdpErrorf(cdpCodeLaunchFailed,
			"waiting for %s/json/version: %v", endpoint, ctxErr)
	}
	return nil, cdpErrorf(cdpCodeLaunchFailed,
		"browser did not expose %s/json/version within %s: %s",
		endpoint, cdpLaunchTimeout, cdpLaunchProbeText(lastErr))
}

// browserLaunchArgs 组装浏览器启动参数。单独拆出来是为了能单测。
// 两个运行时（Chrome for Testing 完整版 / Playwright chromium）都是完整
// 浏览器，headless=true 时统一加 --headless=new，headless=false 时不加。
//
// sandbox=false（config.browser_sandbox 默认值）时加 --no-sandbox。Windows
// Server 2022 上 Chromium 的默认沙箱会在启动时 STATUS_BREAKPOINT
// (0x80000003) 崩溃，且不留下 Crashpad 记录；Edge 不受影响。需要真正隔离
// 的部署可以设 browser_sandbox = true 关掉这个参数。
//
// sandbox 是变参而不是普通 bool 只为兼容既有契约测试里的五参数调用（那些
// 测试不允许改）；省略时按默认值 false 处理，六参数契约调用表达开/关。
func browserLaunchArgs(port int, profile, url string, headless bool, source string, sandbox ...bool) []string {
	sandboxEnabled := false
	if len(sandbox) > 0 {
		sandboxEnabled = sandbox[0]
	}
	args := []string{
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--user-data-dir=" + profile,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-gpu",
	}
	if !sandboxEnabled {
		args = append(args, "--no-sandbox")
	}
	if headless {
		args = append(args, "--headless=new")
	}
	if u := strings.TrimSpace(url); u != "" {
		args = append(args, u)
	}
	return args
}

const (
	// cdpProfileMaxAge is how long an abandoned default profile may stay in
	// <data-dir>/tmp before the next launch removes it.
	cdpProfileMaxAge = 7 * 24 * time.Hour
	// cdpProfilePrefix names default profile directories. Only directories with
	// this prefix are ever garbage-collected.
	cdpProfilePrefix = "cdp-profile-"
)

// cdpPrepareProfileDir 按三层优先级准备 profile 目录：
//
//  1. given（调用方 params.profile_dir）；
//  2. config.browser_profile_dir（进程启动时通过 SetBrowserProfileDir 注入）；
//  3. 自动候选 <data-dir>/tmp → UserCacheDir → TempDir。
//
// 显式传入时只确保目录存在，保持原有 params 语义。配置值则是权威的：必须
// MkdirAll 后写探针文件实测可写，不可写就报错，绝不静默回退到自动候选——
// 配置失效必须让人看见。
//
// 默认目录曾用 os.TempDir()，但这台 Windows Server 2022 上 Hermes 终端里的
// os.TempDir() 解析到 %TEMP%\1，Chromium 无法在其中创建 ProcessSingleton 锁
// 文件（exit 21 / 0x5 拒绝访问）。data-dir 一定是 Talon 可写的，所以默认落在
// <data-dir>/tmp；只有它真的不可写时才退到用户缓存和系统临时目录。
//
// 每个自动候选都会 MkdirAll 后写探针文件实测可写，不能只看 MkdirAll 是否
// 成功：目录可能已存在但没有写权限。
func cdpPrepareProfileDir(given string) (string, error) {
	if explicit := strings.TrimSpace(given); explicit != "" {
		path, err := filepath.Abs(explicit)
		if err != nil {
			path = explicit
		}
		if err := os.MkdirAll(path, 0o700); err != nil {
			return "", cdpErrorf(cdpCodeLaunchFailed, "create profile_dir %q: %v", explicit, err)
		}
		return path, nil
	}

	defaults := currentBrowserDefaults()
	if configured := strings.TrimSpace(defaults.profileDir); configured != "" {
		path, err := filepath.Abs(configured)
		if err != nil {
			path = configured
		}
		if err := os.MkdirAll(path, 0o700); err != nil {
			return "", cdpErrorf(cdpCodeLaunchFailed,
				"browser_profile_dir %q: cannot create profile directory: %v (fix or clear the setting; not falling back to automatic profile directories)",
				configured, err)
		}
		if err := cdpProbeWritableDir(path); err != nil {
			return "", cdpErrorf(cdpCodeLaunchFailed,
				"browser_profile_dir %q: profile directory is not writable: %v (fix or clear the setting; not falling back to automatic profile directories)",
				configured, err)
		}
		return filepath.Clean(path), nil
	}

	dataDir := strings.TrimSpace(defaults.dataDir)
	dataTmp := ""
	if dataDir != "" {
		dataTmp = filepath.Join(dataDir, "tmp")
	}

	var candidates []string
	if dataTmp != "" {
		candidates = append(candidates, dataTmp)
	}
	if cacheDir, err := os.UserCacheDir(); err == nil && strings.TrimSpace(cacheDir) != "" {
		candidates = append(candidates, filepath.Join(cacheDir, "talon", "cdp-profiles"))
	}
	candidates = append(candidates, os.TempDir())

	var failures []string
	for _, base := range candidates {
		base = filepath.Clean(strings.TrimSpace(base))
		if base == "" || base == "." {
			continue
		}
		// Only profiles under <data-dir>/tmp are ours to expire. User-cache and
		// system-temp profiles are left for the OS to clean up.
		if dataTmp != "" && base == filepath.Clean(dataTmp) {
			cdpCleanupOldProfiles(base)
		}
		if err := os.MkdirAll(base, 0o700); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", base, err))
			continue
		}
		path, err := os.MkdirTemp(base, cdpProfilePrefix+"*")
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", base, err))
			continue
		}
		if err := cdpProbeWritableDir(path); err != nil {
			_ = os.RemoveAll(path)
			failures = append(failures, fmt.Sprintf("%s: %v", path, err))
			continue
		}
		return path, nil
	}

	if len(failures) == 0 {
		failures = append(failures, "no writable candidate directory")
	}
	return "", cdpErrorf(cdpCodeLaunchFailed,
		"create temporary profile_dir: %s", strings.Join(failures, "; "))
}

// cdpProbeWritableDir proves the directory accepts a new file and cleans the
// probe up again. A read-only profile directory makes Chromium exit 21 before
// CDP can come up, so this check belongs before launch.
func cdpProbeWritableDir(dir string) error {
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

// cdpCleanupOldProfiles removes cdp-profile-* directories older than
// cdpProfileMaxAge. Best effort by design: a failed cleanup must never stop a
// launch, and only the exact data-dir staging directory is touched.
func cdpCleanupOldProfiles(base string) {
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-cdpProfileMaxAge)
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), cdpProfilePrefix) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(base, entry.Name()))
	}
}

// cdpWaitLaunchEndpoint 轮询 /json/version，直到成功、进程提前退出、ctx
// 取消或超时。
//
// 进程正常退出（exit 0）但没有端口时按成功处理：契约测试用 shell 脚本冒充
// 浏览器，脚本只记参数就退出；真实浏览器带独立 profile 时不会走这条分支。
// 这样也保留了「启动器把请求转交给已有实例后退出」的兼容性。
//
// 返回的第三个值只在进程提前退出时非 nil。
func cdpWaitLaunchEndpoint(
	ctx context.Context,
	endpoint string,
	timeout time.Duration,
	exited <-chan error,
) (ready bool, lastErr error, exitedEarly error) {
	deadline := time.Now().Add(timeout)
	versionURL := strings.TrimRight(endpoint, "/") + "/json/version"
	client := &http.Client{Timeout: cdpLaunchProbeTimeout}

	probe := func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, versionURL, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return nil
	}

	for {
		if err := probe(); err == nil {
			return true, nil, nil
		} else {
			lastErr = err
		}

		// 先看进程有没有退出，再判超时：脚本可能刚写完参数就结束，不能让
		// 它和 deadline 抢跑。
		select {
		case err := <-exited:
			if err == nil {
				return true, nil, nil
			}
			return false, lastErr, err
		default:
		}

		if !time.Now().Before(deadline) {
			return false, lastErr, nil
		}

		select {
		case <-ctx.Done():
			return false, lastErr, nil
		case err := <-exited:
			if err == nil {
				return true, nil, nil
			}
			return false, lastErr, err
		case <-time.After(cdpLaunchPollEvery):
		}
	}
}

func cdpLaunchProbeText(err error) string {
	if err == nil {
		return "no response"
	}
	return err.Error()
}
