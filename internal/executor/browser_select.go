package executor

// 浏览器选择：把「用哪个可执行文件」从 launch 的「启动 + 等端口」里拆出来，
// 让四层优先级可以单独测试，也让 UI/CLI 复用同一份探测逻辑。
//
// executor 本身不读 config.toml。进程启动时（node / hub / talon-ui 的 Core）
// 通过 SetBrowserDefaults 注入可执行文件、运行时和数据目录，再通过
// SetBrowserSandbox / SetBrowserProfileDir / SetBrowserProxy 注入独立开关；
// launch 和 ensure 只读这份进程内状态。

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// BrowserCandidate is one executable found by DetectBrowsers. The path is
// ready to launch; Label is the human-readable product name.
type BrowserCandidate struct {
	Path  string `json:"path"`
	Label string `json:"label"`
}

type browserDefaults struct {
	executable string
	runtime    string
	dataDir    string
	// profileDir mirrors config.browser_profile_dir. Empty means "choose one of
	// the automatic candidates"; non-empty is authoritative and must be
	// writable, otherwise launch fails instead of falling back.
	profileDir string
	// sandbox mirrors config.browser_sandbox: true means "keep Chromium's
	// sandbox", false (the default) means launch adds --no-sandbox.
	sandbox bool
	// proxy mirrors config.browser_proxy: the proxy used by browser.ensure
	// downloads. Empty means "not configured"; ensure then falls back to
	// HTTPS_PROXY and HTTP_PROXY.
	proxy string
}

var (
	browserDefaultsMu sync.RWMutex
	browserDefaultsIn browserDefaults
)

// SetBrowserDefaults is called once when a process that can execute
// browser.cdp starts (the node, the hub's built-in local node, and the
// settings UI for ensure). Tests call it directly.
//
// Executor never reads config.toml: this is the only way configuration reaches
// launch / ensure. runtime is "" (auto), "chromium" or "playwright".
func SetBrowserDefaults(executable, runtimeName, dataDir string) {
	browserDefaultsMu.Lock()
	browserDefaultsIn = browserDefaults{
		executable: strings.TrimSpace(executable),
		runtime:    strings.TrimSpace(runtimeName),
		dataDir:    strings.TrimSpace(dataDir),
	}
	browserDefaultsMu.Unlock()
}

// SetBrowserSandbox injects the config.browser_sandbox switch. It is kept
// separate from SetBrowserDefaults because that signature is part of the
// existing contract. false (the zero value) means launch adds --no-sandbox;
// true keeps Chromium's own sandbox for deployments that want isolation.
//
// Call it after SetBrowserDefaults: SetBrowserDefaults resets the defaults,
// including this switch, the profile directory and the download proxy, so a
// process starts from the documented default.
func SetBrowserSandbox(enabled bool) {
	browserDefaultsMu.Lock()
	browserDefaultsIn.sandbox = enabled
	browserDefaultsMu.Unlock()
}

// SetBrowserProfileDir injects the config.browser_profile_dir escape hatch. It
// is kept separate from SetBrowserDefaults because that signature is part of
// the existing contract. Empty means "use the automatic candidates"; a
// non-empty value must be writable, otherwise launch reports an error instead
// of silently using another directory.
//
// Call it after SetBrowserDefaults: SetBrowserDefaults resets this value too,
// so a process starts from the documented automatic behavior.
func SetBrowserProfileDir(dir string) {
	browserDefaultsMu.Lock()
	browserDefaultsIn.profileDir = strings.TrimSpace(dir)
	browserDefaultsMu.Unlock()
}

// SetBrowserProxy injects the config.browser_proxy escape hatch used by
// browser.ensure. It is kept separate from SetBrowserDefaults because that
// signature is part of the existing contract. Empty means "not configured":
// ensure falls back to HTTPS_PROXY, then HTTP_PROXY. A non-empty value is
// authoritative and wins over both environment variables, which is what a GUI
// process started by a scheduled task needs (it inherits neither).
//
// Call it after SetBrowserDefaults: SetBrowserDefaults resets this value too.
func SetBrowserProxy(proxy string) {
	browserDefaultsMu.Lock()
	browserDefaultsIn.proxy = strings.TrimSpace(proxy)
	browserDefaultsMu.Unlock()
}

func currentBrowserDefaults() browserDefaults {
	browserDefaultsMu.RLock()
	defer browserDefaultsMu.RUnlock()
	return browserDefaultsIn
}

// resolveBrowserExecutable 按四层优先级选出可执行文件。
// source 取值：explicit / config / runtime-chromium / runtime-playwright / auto。
//
// 显式指定（params.executable 或 config.browser_executable）是权威的：文件
// 不存在时直接报错，绝不回退到下一层。回退会让用户以为自己的设置生效了。
func resolveBrowserExecutable(override, cfgExecutable, runtimeName, dataDir string) (path string, source string, err error) {
	if explicit := strings.TrimSpace(override); explicit != "" {
		if err := checkBrowserFile(explicit); err != nil {
			return "", "explicit", cdpErrorf(cdpCodeLaunchFailed, "executable %q: %v", explicit, err)
		}
		return explicit, "explicit", nil
	}

	if configured := strings.TrimSpace(cfgExecutable); configured != "" {
		if err := checkBrowserFile(configured); err != nil {
			return "", "config", cdpErrorf(cdpCodeLaunchFailed,
				"browser_executable %q: %v (clear or fix the setting; not falling back to auto-detect)",
				configured, err)
		}
		return configured, "config", nil
	}

	switch runtimeName = strings.TrimSpace(runtimeName); runtimeName {
	case "":
		// 自动探测留在 switch 之后。
	case "chromium":
		chromium := findRuntimeExecutable(chromiumRuntimeDir(dataDir), chromeExecutableNames())
		if chromium == "" {
			return "", "runtime-chromium", cdpErrorf(cdpCodeLaunchFailed,
				"browser_runtime = \"chromium\" but no chromium build is installed under %s（先跑 talon browser ensure chromium）",
				chromiumRuntimeDir(dataDir))
		}
		return chromium, "runtime-chromium", nil
	case "playwright":
		playwright := FindPlaywrightExecutable(dataDir)
		if playwright == "" {
			return "", "runtime-playwright", cdpErrorf(cdpCodeLaunchFailed,
				"browser_runtime = \"playwright\" but no Playwright chromium was found（先跑 talon browser ensure playwright）")
		}
		return playwright, "runtime-playwright", nil
	default:
		return "", "", cdpErrorf(cdpCodeLaunchFailed,
			"invalid browser_runtime %q (want \"\", \"chromium\" or \"playwright\")", runtimeName)
	}

	candidates := DetectBrowsers()
	if len(candidates) > 0 {
		return candidates[0].Path, "auto", nil
	}
	return "", "auto", cdpErrorf(cdpCodeLaunchFailed,
		"no browser executable found (looked for msedge.exe/chrome.exe under Program Files, then msedge/chrome/chromium in PATH)")
}

// DetectBrowsers returns every browser the auto-detect rules can find, in the
// same priority order used by the auto path: Windows Edge (both Program Files
// directories), Windows Chrome (both Program Files directories), then PATH
// msedge / chrome / chromium. Duplicate paths are removed.
//
// It is exported so the settings UI reports exactly what launch would choose
// instead of maintaining a second probe list.
func DetectBrowsers() []BrowserCandidate {
	var out []BrowserCandidate
	seen := make(map[string]bool)
	add := func(path, label string) {
		path = strings.TrimSpace(path)
		if path == "" {
			return
		}
		if info, err := os.Stat(path); err != nil || info.IsDir() {
			return
		}
		key := filepath.Clean(path)
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, BrowserCandidate{Path: path, Label: label})
	}

	if runtime.GOOS == "windows" {
		dirs := []string{
			os.Getenv("ProgramFiles"),
			os.Getenv("ProgramFiles(x86)"),
		}
		for _, entry := range []struct {
			rel   string
			label string
		}{
			{filepath.Join("Microsoft", "Edge", "Application", "msedge.exe"), "Edge"},
			{filepath.Join("Google", "Chrome", "Application", "chrome.exe"), "Chrome"},
		} {
			for _, dir := range dirs {
				if strings.TrimSpace(dir) == "" {
					continue
				}
				add(filepath.Join(dir, entry.rel), entry.label)
			}
		}
	}

	for _, name := range []struct {
		exe   string
		label string
	}{
		{"msedge", "Edge"},
		{"chrome", "Chrome"},
		{"chromium", "Chromium"},
	} {
		path, err := exec.LookPath(name.exe)
		if err != nil {
			continue
		}
		if abs, aerr := filepath.Abs(path); aerr == nil {
			path = abs
		}
		add(path, name.label)
	}
	return out
}

// ---------------------------------------------------------------- runtimes

// chromiumRuntimeDir is <data-dir>/browsers/chromium. ensure extracts the
// Chrome for Testing archive here (top-level chrome-<plat>/ stripped), so a
// normal install has chrome.exe / chrome directly inside.
func chromiumRuntimeDir(dataDir string) string {
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, "browsers", "chromium")
}

// playwrightRuntimeDir is <data-dir>/browsers/playwright.
func playwrightRuntimeDir(dataDir string) string {
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, "browsers", "playwright")
}

// chromeExecutableNames are the basenames a full Chromium/Chrome build can use
// on this host. The first entry is what ensure expects to produce.
func chromeExecutableNames() []string {
	switch runtime.GOOS {
	case "windows":
		return []string{"chrome.exe"}
	case "darwin":
		return []string{"Google Chrome for Testing", "Chromium", "chrome"}
	default:
		return []string{"chrome"}
	}
}

// ChromiumStatus reports whether <data-dir>/browsers/chromium contains a
// usable chrome binary and, when ensure recorded one, its version.
func ChromiumStatus(dataDir string) (installed bool, path string, version string) {
	dir := chromiumRuntimeDir(dataDir)
	if dir == "" {
		return false, "", ""
	}
	path = findRuntimeExecutable(dir, chromeExecutableNames())
	if path == "" {
		return false, "", ""
	}
	return true, path, readRuntimeVersion(dir)
}

// PlaywrightStatus reports whether the local Playwright runtime directory or
// the system ms-playwright cache contains a full Chromium build.
func PlaywrightStatus(dataDir string) (installed bool, path string) {
	path = FindPlaywrightExecutable(dataDir)
	if path == "" {
		return false, ""
	}
	return true, path
}

// FindPlaywrightExecutable checks the Talon-managed directory first, then the
// system ms-playwright cache. It never downloads anything.
func FindPlaywrightExecutable(dataDir string) string {
	path, _ := FindPlaywrightExecutableWithSource(dataDir)
	return path
}

// FindPlaywrightExecutableWithSource 返回可执行文件路径与来源（bundled/env/cache）。
//
// bundled 是 <data-dir>/browsers/playwright 下 Talon 自己下载的；env 是命中
// PLAYWRIGHT_BROWSERS_PATH 的目录（那份浏览器可能由其他工具提供）；cache 是
// Playwright 默认缓存。什么都找不到时路径和来源都为空。
func FindPlaywrightExecutableWithSource(dataDir string) (path string, source string) {
	if local := findRuntimeExecutable(playwrightRuntimeDir(dataDir), chromeExecutableNames()); local != "" {
		return local, "bundled"
	}
	path, root := findPlaywrightSystemExecutableWithRoot()
	if path == "" {
		return "", ""
	}
	// 目录相等按 filepath.Clean 归一化后比较；Windows 下路径大小写不敏感。
	// PLAYWRIGHT_BROWSERS_PATH 命中一律算 env，哪怕目录名也叫 ms-playwright。
	if envRoot := playwrightEnvRoot(); envRoot != "" && samePlaywrightRoot(root, envRoot) {
		return path, "env"
	}
	return path, "cache"
}

// findPlaywrightSystemExecutableWithRoot looks in Playwright's normal browser
// cache. PLAYWRIGHT_BROWSERS_PATH is honoured first when the operator
// overrides it; the root that produced the match is returned so the caller can
// label its source.
func findPlaywrightSystemExecutableWithRoot() (path string, root string) {
	for _, candidateRoot := range playwrightBrowserRoots() {
		for _, pattern := range playwrightExecutablePatterns(candidateRoot) {
			matches, _ := filepath.Glob(pattern)
			sort.Strings(matches)
			for _, match := range matches {
				if checkBrowserFile(match) == nil {
					return match, candidateRoot
				}
			}
		}
	}
	return "", ""
}

func playwrightExecutablePatterns(root string) []string {
	switch runtime.GOOS {
	case "windows":
		return []string{
			filepath.Join(root, "chromium-*", "chrome-win", "chrome.exe"),
			filepath.Join(root, "chromium-*", "chrome-win64", "chrome.exe"),
		}
	case "darwin":
		return []string{
			filepath.Join(root, "chromium-*", "chrome-mac", "Chromium.app", "Contents", "MacOS", "Chromium"),
			filepath.Join(root, "chromium-*", "chrome-mac", "Google Chrome for Testing.app", "Contents", "MacOS", "Google Chrome for Testing"),
			filepath.Join(root, "chromium-*", "chrome-mac-arm64", "Chromium.app", "Contents", "MacOS", "Chromium"),
		}
	default:
		return []string{
			filepath.Join(root, "chromium-*", "chrome-linux", "chrome"),
			filepath.Join(root, "chromium-*", "chrome-linux64", "chrome"),
		}
	}
}

// playwrightEnvRoot returns the operator override, or "" when it is unset or
// "0" (both mean "use Playwright's default cache").
func playwrightEnvRoot() string {
	return playwrightBrowsersPathOverride()
}

// playwrightBrowsersPathEnv is the Playwright override every probe honours.
const playwrightBrowsersPathEnv = "PLAYWRIGHT_BROWSERS_PATH"

// playwrightBrowsersPathOverride resolves PLAYWRIGHT_BROWSERS_PATH without
// trusting the caller's process environment alone. The three sources are
// consulted in order on every probe:
//
//  1. the process environment (os.Getenv), so os.Setenv / a shell override wins;
//  2. the per-user registry environment (HKEY_CURRENT_USER\Environment);
//  3. the machine registry environment
//     (HKEY_LOCAL_MACHINE\SYSTEM\CurrentControlSet\Control\Session Manager\Environment).
//
// The environment block a process inherits depends on who launched it: the CLI
// started from a shell may see a variable that a scheduled-task talon-ui never
// receives. Reading the registry as a fallback makes the probe report the same
// answer on the same machine regardless of the launcher. Values are read live
// (never cached) so a registry change takes effect without restarting Talon.
//
// A value is used only when it is non-empty after TrimSpace and is not "0";
// otherwise the next source is tried. Registry read failures, missing keys and
// unexpected value types are treated as unset and never abort the probe.
// Outside Windows the two registry sources always return "".
func playwrightBrowsersPathOverride() string {
	for _, candidate := range []string{
		os.Getenv(playwrightBrowsersPathEnv),
		playwrightBrowsersPathUserRegistry(),
		playwrightBrowsersPathMachineRegistry(),
	} {
		candidate = strings.TrimSpace(candidate)
		if candidate != "" && candidate != "0" {
			return candidate
		}
	}
	return ""
}

// samePlaywrightRoot compares two browser roots after normalising them, so a
// trailing separator or a differently-cased Windows path still counts as the
// same directory.
func samePlaywrightRoot(a, b string) bool {
	a = filepath.Clean(strings.TrimSpace(a))
	b = filepath.Clean(strings.TrimSpace(b))
	if a == "" || b == "" || a == "." || b == "." {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func playwrightBrowserRoots() []string {
	var roots []string
	if override := playwrightEnvRoot(); override != "" {
		roots = append(roots, override)
	}
	switch runtime.GOOS {
	case "windows":
		if base := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); base != "" {
			roots = append(roots, filepath.Join(base, "ms-playwright"))
		}
	case "darwin":
		if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
			roots = append(roots, filepath.Join(home, "Library", "Caches", "ms-playwright"))
		}
	default:
		if xdg := strings.TrimSpace(os.Getenv("XDG_CACHE_HOME")); xdg != "" {
			roots = append(roots, filepath.Join(xdg, "ms-playwright"))
		}
		if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
			roots = append(roots, filepath.Join(home, ".cache", "ms-playwright"))
		}
	}
	if cache, err := os.UserCacheDir(); err == nil && strings.TrimSpace(cache) != "" {
		roots = append(roots, filepath.Join(cache, "ms-playwright"))
	}
	return dedupePaths(roots)
}

func dedupePaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		p = filepath.Clean(strings.TrimSpace(p))
		if p == "" || p == "." {
			continue
		}
		key := p
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, p)
	}
	return out
}

// findRuntimeExecutable looks for one of names directly in dir first (the
// layout ensure produces), then anywhere below it. This accepts both a
// stripped archive (chrome.exe at the root) and a manually unpacked
// chrome-<plat>/ or chromium-<rev>/ subdirectory.
func findRuntimeExecutable(dir string, names []string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	for _, name := range names {
		path := filepath.Join(dir, name)
		if checkBrowserFile(path) == nil {
			return path
		}
	}

	var found string
	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if found != "" {
			return filepath.SkipAll
		}
		if entry.IsDir() {
			return nil
		}
		for _, name := range names {
			if entry.Name() != name {
				continue
			}
			if checkBrowserFile(path) == nil {
				found = path
				return filepath.SkipAll
			}
		}
		return nil
	})
	return found
}

func readRuntimeVersion(dir string) string {
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	if data, err := os.ReadFile(filepath.Join(dir, ".version")); err == nil {
		return strings.TrimSpace(string(data))
	}
	return ""
}

// ---------------------------------------------------------------- checks

// checkBrowserFile accepts an existing regular file. Explicit/config paths are
// not required to be executable here: the launch error itself is clearer for a
// file that exists but cannot be started.
func checkBrowserFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return errIsDirectory
	}
	return nil
}

// checkRuntimeExecutable is the stricter idempotence check used by ensure and
// runtime status: the file must exist, be non-empty and (on Unix) carry an
// executable bit.
func checkRuntimeExecutable(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return errIsDirectory
	}
	if info.Size() <= 0 {
		return errEmptyExecutable
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		return errNotExecutable
	}
	return nil
}

var (
	errIsDirectory     = browserFileError("is a directory")
	errEmptyExecutable = browserFileError("file is empty")
	errNotExecutable   = browserFileError("file is not executable")
)

type browserFileError string

func (e browserFileError) Error() string { return string(e) }
