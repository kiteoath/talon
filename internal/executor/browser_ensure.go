package executor

// ensure op：按运行时下载完整浏览器。
//
//   - chromium：Chrome for Testing 的完整 chrome 构建，zip 解压到
//     <data-dir>/browsers/chromium/（剥掉 archive 的 chrome-<plat>/ 顶层）。
//   - playwright：不碰 Playwright 的 CDN。先探测 Talon 自己的目录和系统
//     ms-playwright 缓存；都没有时让 PATH 里的 npx 自己执行
//     `npx -y playwright@latest install chromium`。
//
// 只走标准库（archive/zip + net/http + os/exec），不引第三方依赖。ensure
// 只能被显式调用：launch 发现运行时缺失时只报错，不会偷偷联网下载。

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	cdpCodeEnsureFailed = "CDP_ENSURE_FAILED"

	browserEnsureVersionsURL = "https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions.json"
	browserEnsureStorageBase = "https://storage.googleapis.com/chrome-for-testing-public"

	browserEnsureVersionTimeout  = 30 * time.Second
	browserEnsureDownloadTimeout = 5 * time.Minute
)

// resolveEnsureProxy 返回下载时要用的代理 URL，空串表示直连。
// 顺序：显式配置 > HTTPS_PROXY > HTTP_PROXY。返回值已 TrimSpace。
func resolveEnsureProxy(configProxy string) string {
	for _, candidate := range []string{
		configProxy,
		os.Getenv("HTTPS_PROXY"),
		os.Getenv("HTTP_PROXY"),
	} {
		if proxy := strings.TrimSpace(candidate); proxy != "" {
			return proxy
		}
	}
	return ""
}

// browserEnsureProxyHint 生成网络失败时附加的说明。没解析到代理时直接点出
// config.toml 的配置项；有代理时只显示 host:port（不带凭据），便于判断是
// 代理本身不可用还是目标站点不可达。
func browserEnsureProxyHint(proxy string) string {
	proxy = strings.TrimSpace(proxy)
	if proxy == "" {
		return "网络失败，可在设置页「下载代理」填 http://127.0.0.1:7897 后重试（对应 config.toml 的 browser_proxy）"
	}
	return fmt.Sprintf("网络失败，当前使用代理 %s，请检查代理是否可用", proxyHostPort(proxy))
}

// proxyHostPort 返回代理 URL 的 host:port。代理 URL 非法或没有 host 时退回
// 原始字符串，至少让错误信息保留用户填的内容。
func proxyHostPort(proxy string) string {
	proxy = strings.TrimSpace(proxy)
	if u, err := url.Parse(proxy); err == nil && u.Host != "" {
		return u.Host
	}
	return proxy
}

// newEnsureHTTPClient builds a client whose proxy decision is exactly the one
// resolveEnsureProxy made: an empty proxy means direct, never the
// environment's implicit proxy again. The default transport is cloned so the
// dial / TLS defaults stay untouched.
func newEnsureHTTPClient(proxy string, timeout time.Duration) (*http.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	if proxy = strings.TrimSpace(proxy); proxy != "" {
		u, err := url.Parse(proxy)
		if err != nil {
			return nil, fmt.Errorf("invalid proxy URL: %w", err)
		}
		if u.Scheme == "" || u.Host == "" {
			return nil, fmt.Errorf("invalid proxy URL %q (want a full URL such as http://127.0.0.1:7897)", proxy)
		}
		transport.Proxy = http.ProxyURL(u)
	}
	return &http.Client{Timeout: timeout, Transport: transport}, nil
}

// ensureProxyEnv returns env with the uppercase and lowercase proxy variables
// replaced by proxy. npx / Playwright read these when downloading chromium.
func ensureProxyEnv(env []string, proxy string) []string {
	if proxy == "" {
		return env
	}
	if env == nil {
		env = os.Environ()
	}
	out := make([]string, 0, len(env)+4)
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		switch {
		case strings.EqualFold(name, "HTTPS_PROXY"),
			strings.EqualFold(name, "HTTP_PROXY"):
			continue
		}
		out = append(out, entry)
	}
	return append(out,
		"HTTPS_PROXY="+proxy, "HTTP_PROXY="+proxy,
		"https_proxy="+proxy, "http_proxy="+proxy)
}

// BrowserEnsureResult is the JSON body of the ensure op.
type BrowserEnsureResult struct {
	Op      string `json:"op"`
	Runtime string `json:"runtime"`
	Path    string `json:"path"`
	Version string `json:"version"`
	Bytes   int64  `json:"bytes"`
	Already bool   `json:"already"`
}

// EnsureBrowserRuntime downloads/installs one of the two supported full
// browser runtimes into the data directory injected via SetBrowserDefaults.
// An existing install is returned as-is (already:true) without any network
// request.
func EnsureBrowserRuntime(ctx context.Context, runtimeName string) (BrowserEnsureResult, error) {
	switch runtimeName = strings.TrimSpace(runtimeName); runtimeName {
	case "chromium":
		return ensureChromiumRuntime(ctx)
	case "playwright":
		return ensurePlaywrightRuntime(ctx)
	case "":
		return BrowserEnsureResult{}, cdpErrorf(cdpCodeEnsureFailed,
			"runtime is required (want \"chromium\" or \"playwright\")")
	default:
		return BrowserEnsureResult{}, cdpErrorf(cdpCodeEnsureFailed,
			"invalid runtime %q (want \"chromium\" or \"playwright\")", runtimeName)
	}
}

func ensureChromiumRuntime(ctx context.Context) (BrowserEnsureResult, error) {
	dataDir, err := browserEnsureDataDir()
	if err != nil {
		return BrowserEnsureResult{}, err
	}
	dir := chromiumRuntimeDir(dataDir)

	if existing := findRuntimeExecutable(dir, chromeExecutableNames()); existing != "" {
		return browserEnsureAlready("chromium", existing, readRuntimeVersion(dir)), nil
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return BrowserEnsureResult{}, cdpErrorf(cdpCodeEnsureFailed,
			"create %s: %v", dir, err)
	}

	proxy := resolveEnsureProxy(currentBrowserDefaults().proxy)
	version, err := fetchStableBrowserVersion(ctx, proxy)
	if err != nil {
		return BrowserEnsureResult{}, err
	}
	plat, err := browserTestingPlatform()
	if err != nil {
		return BrowserEnsureResult{}, err
	}

	// Chrome for Testing ships the complete browser (not the headless shell):
	// chrome-<plat>.zip contains chrome-<plat>/chrome[.exe].
	zipURL := fmt.Sprintf("%s/%s/%s/chrome-%s.zip",
		browserEnsureStorageBase, version, plat, plat)
	zipPath, bytes, err := downloadBrowserArchive(ctx, dir, zipURL, proxy)
	if err != nil {
		return BrowserEnsureResult{}, err
	}
	defer os.Remove(zipPath)

	if err := extractBrowserZip(zipPath, dir, "chrome-"+plat, chromeExecutableNames()); err != nil {
		return BrowserEnsureResult{}, err
	}

	binary := findRuntimeExecutable(dir, chromeExecutableNames())
	if binary == "" {
		return BrowserEnsureResult{}, cdpErrorf(cdpCodeEnsureFailed,
			"archive did not produce a usable chrome binary under %s", dir)
	}
	if err := checkRuntimeExecutable(binary); err != nil {
		return BrowserEnsureResult{}, cdpErrorf(cdpCodeEnsureFailed,
			"archive produced an unusable chrome binary %s: %v", binary, err)
	}

	// Sidecar is advisory: failing to write it must not undo a successful
	// install. ChromiumStatus simply reports an empty version then.
	_ = os.WriteFile(filepath.Join(dir, ".version"), []byte(version+"\n"), 0o644)

	return BrowserEnsureResult{
		Op:      "ensure",
		Runtime: "chromium",
		Path:    binary,
		Version: version,
		Bytes:   bytes,
		Already: false,
	}, nil
}

func ensurePlaywrightRuntime(ctx context.Context) (BrowserEnsureResult, error) {
	dataDir, err := browserEnsureDataDir()
	if err != nil {
		return BrowserEnsureResult{}, err
	}

	if existing := FindPlaywrightExecutable(dataDir); existing != "" {
		return browserEnsureAlready("playwright", existing, playwrightVersionFromPath(existing)), nil
	}

	npx, err := exec.LookPath("npx")
	if err != nil {
		return BrowserEnsureResult{}, cdpErrorf(cdpCodeEnsureFailed,
			"找不到 npx：请先安装 Node.js，或手动运行 `npx playwright install chromium`")
	}

	proxy := resolveEnsureProxy(currentBrowserDefaults().proxy)
	runCtx, cancel := context.WithTimeout(ctx, browserEnsureDownloadTimeout)
	defer cancel()
	cmd := npxInstallCommand(runCtx, npx, "-y", "playwright@latest", "install", "chromium")
	cmd.Env = ensureProxyEnv(cmd.Env, proxy)
	output, runErr := cmd.CombinedOutput()
	if runErr != nil {
		if runCtx.Err() == context.DeadlineExceeded {
			return BrowserEnsureResult{}, cdpErrorf(cdpCodeEnsureFailed,
				"npx playwright install chromium timed out after %s（%s）",
				browserEnsureDownloadTimeout, browserEnsureProxyHint(proxy))
		}
		return BrowserEnsureResult{}, cdpErrorf(cdpCodeEnsureFailed,
			"npx playwright install chromium: %v（%s）%s",
			runErr, browserEnsureProxyHint(proxy), commandOutputTail(output))
	}

	installed := FindPlaywrightExecutable(dataDir)
	if installed == "" {
		return BrowserEnsureResult{}, cdpErrorf(cdpCodeEnsureFailed,
			"npx playwright install chromium finished but no chromium executable was found%s",
			commandOutputTail(output))
	}
	res := browserEnsureAlready("playwright", installed, playwrightVersionFromPath(installed))
	res.Already = false
	return res, nil
}

// npxInstallCommand runs npx directly when it is an executable, and through
// cmd.exe when PATH points at the .cmd shim Windows installs.
func npxInstallCommand(ctx context.Context, npx string, args ...string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		switch strings.ToLower(filepath.Ext(npx)) {
		case ".cmd", ".bat":
			return exec.CommandContext(ctx, "cmd.exe", append([]string{"/c", npx}, args...)...)
		}
	}
	return exec.CommandContext(ctx, npx, args...)
}

func browserEnsureAlready(runtimeName, path, version string) BrowserEnsureResult {
	var size int64
	if info, err := os.Stat(path); err == nil {
		size = info.Size()
	}
	return BrowserEnsureResult{
		Op:      "ensure",
		Runtime: runtimeName,
		Path:    path,
		Version: version,
		Bytes:   size,
		Already: true,
	}
}

func browserEnsureDataDir() (string, error) {
	dataDir := strings.TrimSpace(currentBrowserDefaults().dataDir)
	if dataDir == "" {
		return "", cdpErrorf(cdpCodeEnsureFailed,
			"data directory is not configured (call executor.SetBrowserDefaults first)")
	}
	return dataDir, nil
}

// PlaywrightVersion reports the revision encoded in a Playwright executable
// path (for example "1259"). Talon's own browsers/playwright directory has no
// revision, so an empty value is normal there. The settings page shows this as
// the installed revision; it is not a Chrome for Testing version.
func PlaywrightVersion(path string) string {
	return playwrightVersionFromPath(path)
}

// playwrightVersionFromPath extracts the revision from a path such as
// .../chromium-1259/chrome-win/chrome.exe. Talon's own directory has no
// revision, so an empty version is normal there.
func playwrightVersionFromPath(path string) string {
	for _, part := range strings.FieldsFunc(path, func(r rune) bool {
		return r == '/' || r == '\\'
	}) {
		if strings.HasPrefix(part, "chromium-") && len(part) > len("chromium-") {
			return strings.TrimPrefix(part, "chromium-")
		}
	}
	return ""
}

func commandOutputTail(output []byte) string {
	text := strings.TrimSpace(string(output))
	if text == "" {
		return ""
	}
	const max = 4096
	if len(text) > max {
		text = text[len(text)-max:]
	}
	return "：" + text
}

// browserTestingPlatform maps this host to Chrome for Testing's platform
// directory names. Only the combinations the task names are supported.
func browserTestingPlatform() (string, error) {
	switch runtime.GOOS {
	case "windows":
		return "win64", nil
	case "linux":
		return "linux64", nil
	case "darwin":
		switch runtime.GOARCH {
		case "arm64":
			return "mac-arm64", nil
		case "amd64":
			return "mac-x64", nil
		}
	}
	return "", cdpErrorf(cdpCodeEnsureFailed,
		"no chrome-for-testing build for %s/%s", runtime.GOOS, runtime.GOARCH)
}

// fetchStableBrowserVersion reads channels.Stable.version from the
// last-known-good-versions document.
func fetchStableBrowserVersion(ctx context.Context, proxy string) (string, error) {
	return fetchStableBrowserVersionFrom(ctx, browserEnsureVersionsURL, proxy)
}

// fetchStableBrowserVersionFrom is fetchStableBrowserVersion with an explicit
// document URL. `browser check` and the tests use it so the network source can
// be a local httptest server without touching the production constant.
func fetchStableBrowserVersionFrom(ctx context.Context, versionsURL, proxy string) (string, error) {
	versionsURL = strings.TrimSpace(versionsURL)
	reqCtx, cancel := context.WithTimeout(ctx, browserEnsureVersionTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, versionsURL, nil)
	if err != nil {
		return "", cdpErrorf(cdpCodeEnsureFailed, "GET %s: %v", versionsURL, err)
	}
	client, err := newEnsureHTTPClient(proxy, browserEnsureVersionTimeout)
	if err != nil {
		return "", cdpErrorf(cdpCodeEnsureFailed,
			"代理配置无效 %q: %v（%s）", proxy, err, browserEnsureProxyHint(proxy))
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", cdpErrorf(cdpCodeEnsureFailed,
			"GET %s: %v（%s）", versionsURL, err, browserEnsureProxyHint(proxy))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return "", cdpErrorf(cdpCodeEnsureFailed,
			"GET %s: HTTP %d（%s）", versionsURL, resp.StatusCode, browserEnsureProxyHint(proxy))
	}

	var payload struct {
		Channels map[string]struct {
			Version string `json:"version"`
		} `json:"channels"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", cdpErrorf(cdpCodeEnsureFailed,
			"parse %s: %v", versionsURL, err)
	}
	version := strings.TrimSpace(payload.Channels["Stable"].Version)
	if version == "" {
		return "", cdpErrorf(cdpCodeEnsureFailed,
			"%s has no channels.Stable.version", versionsURL)
	}
	return version, nil
}

// downloadBrowserArchive writes the zip to a temporary file inside dir and
// returns its path and byte count.
func downloadBrowserArchive(ctx context.Context, dir, url, proxy string) (string, int64, error) {
	reqCtx, cancel := context.WithTimeout(ctx, browserEnsureDownloadTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return "", 0, cdpErrorf(cdpCodeEnsureFailed, "GET %s: %v", url, err)
	}
	client, err := newEnsureHTTPClient(proxy, browserEnsureDownloadTimeout)
	if err != nil {
		return "", 0, cdpErrorf(cdpCodeEnsureFailed,
			"代理配置无效 %q: %v（%s）", proxy, err, browserEnsureProxyHint(proxy))
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, cdpErrorf(cdpCodeEnsureFailed,
			"GET %s: %v（%s）", url, err, browserEnsureProxyHint(proxy))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return "", 0, cdpErrorf(cdpCodeEnsureFailed,
			"GET %s: HTTP %d（%s）", url, resp.StatusCode, browserEnsureProxyHint(proxy))
	}

	f, err := os.CreateTemp(dir, ".chrome-*.zip")
	if err != nil {
		return "", 0, cdpErrorf(cdpCodeEnsureFailed, "create temporary download file: %v", err)
	}
	name := f.Name()
	written, copyErr := io.Copy(f, resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(name)
		return "", 0, cdpErrorf(cdpCodeEnsureFailed,
			"download %s: %v（%s）", url, copyErr, browserEnsureProxyHint(proxy))
	}
	if closeErr != nil {
		_ = os.Remove(name)
		return "", 0, cdpErrorf(cdpCodeEnsureFailed, "close %s: %v", name, closeErr)
	}
	if written == 0 {
		_ = os.Remove(name)
		return "", 0, cdpErrorf(cdpCodeEnsureFailed, "download %s: empty response body", url)
	}
	return name, written, nil
}

// extractBrowserZip unpacks the archive into dir, stripping the usual
// chrome-<plat>/ leading directory, and marks the chrome binary executable.
// Entries that would escape dir are rejected.
func extractBrowserZip(zipPath, dir, expectedTop string, binaryNames []string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return cdpErrorf(cdpCodeEnsureFailed, "open %s: %v", zipPath, err)
	}
	defer r.Close()

	binaryName := ""
	if len(binaryNames) > 0 {
		binaryName = binaryNames[0]
	}
	for _, zf := range r.File {
		name := strings.ReplaceAll(strings.TrimSpace(zf.Name), "\\", "/")
		name = strings.TrimPrefix(name, "./")
		if name == "" || name == "." || strings.HasPrefix(name, "__MACOSX/") {
			continue
		}

		// Chrome for Testing wraps everything in one chrome-<plat>/ directory.
		// Accept the expected name as well as a renamed chrome-* top level.
		if name == expectedTop {
			continue
		}
		if strings.HasPrefix(name, expectedTop+"/") {
			name = strings.TrimPrefix(name, expectedTop+"/")
		} else if first, rest, ok := strings.Cut(name, "/"); ok && strings.HasPrefix(first, "chrome-") {
			name = rest
		}
		name = path.Clean(name)
		if name == "" || name == "." {
			continue
		}
		if path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			return cdpErrorf(cdpCodeEnsureFailed, "unsafe zip entry %q", zf.Name)
		}

		dest := filepath.Join(dir, filepath.FromSlash(name))
		rel, relErr := filepath.Rel(dir, dest)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return cdpErrorf(cdpCodeEnsureFailed, "unsafe zip entry %q", zf.Name)
		}
		if zf.FileInfo().IsDir() {
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return cdpErrorf(cdpCodeEnsureFailed, "create %s: %v", dest, err)
			}
			continue
		}
		if zf.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return cdpErrorf(cdpCodeEnsureFailed, "create %s: %v", filepath.Dir(dest), err)
		}
		if err := extractZipFile(zf, dest); err != nil {
			return err
		}

		mode := zf.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		if filepath.Base(dest) == binaryName {
			mode |= 0o111
		}
		_ = os.Chmod(dest, mode)
	}
	return nil
}

func extractZipFile(zf *zip.File, dest string) error {
	in, err := zf.Open()
	if err != nil {
		return cdpErrorf(cdpCodeEnsureFailed, "read %s: %v", zf.Name, err)
	}
	defer in.Close()

	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return cdpErrorf(cdpCodeEnsureFailed, "create %s: %v", dest, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return cdpErrorf(cdpCodeEnsureFailed, "extract %s: %v", zf.Name, err)
	}
	if err := out.Close(); err != nil {
		return cdpErrorf(cdpCodeEnsureFailed, "close %s: %v", dest, err)
	}
	return nil
}
