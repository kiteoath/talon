package executor

// 浏览器运行时选择的契约。主 agent 编写，实现方不许改。
//
// 四层优先级：params.executable → config.browser_executable →
// config.browser_runtime（chromium / playwright）→ 自动探测。
// 显式指定的路径不存在时必须报错而不是悄悄回退。

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// 显式 override 指向不存在的文件 → 报错，且消息里带那个路径。
func TestResolveBrowserExplicitMissing(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope-browser")
	_, _, err := resolveBrowserExecutable(missing, "", "", t.TempDir())
	if err == nil {
		t.Fatal("显式指定的文件不存在时必须报错")
	}
	if !strings.Contains(err.Error(), "CDP_LAUNCH_FAILED") {
		t.Fatalf("错误串要带 CDP_LAUNCH_FAILED，得到 %q", err.Error())
	}
	if !strings.Contains(err.Error(), "nope-browser") {
		t.Fatalf("错误串要带路径，得到 %q", err.Error())
	}
}

// 配置里填了路径但文件没了 → 同样报错，不许回退到自动探测。
func TestResolveBrowserConfigMissingDoesNotFallBack(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone-browser")
	_, source, err := resolveBrowserExecutable("", missing, "", t.TempDir())
	if err == nil {
		t.Fatalf("配置路径不存在时应报错，实际 source=%s", source)
	}
	if source == "auto" {
		t.Fatal("不许静默回退到自动探测")
	}
}

// 配置路径存在 → 用它，source=config。
func TestResolveBrowserConfigWins(t *testing.T) {
	fake := os.Args[0]
	path, source, err := resolveBrowserExecutable("", fake, "", t.TempDir())
	if err != nil {
		t.Fatalf("配置路径存在却报错：%v", err)
	}
	if source != "config" || path != fake {
		t.Fatalf("path=%q source=%q，期望 config", path, source)
	}
}

// override 优先于 config。
func TestResolveBrowserExplicitWins(t *testing.T) {
	dir := t.TempDir()
	cfgFile := filepath.Join(dir, "cfg-browser")
	if err := os.WriteFile(cfgFile, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	override := os.Args[0]
	path, source, err := resolveBrowserExecutable(override, cfgFile, "", dir)
	if err != nil {
		t.Fatalf("报错：%v", err)
	}
	if source != "explicit" || path != override {
		t.Fatalf("path=%q source=%q，期望用 override", path, source)
	}
}

// 什么都没配 → 走自动探测。本机有浏览器就断言 source=auto，没有就 skip。
func TestResolveBrowserAutoDetect(t *testing.T) {
	path, source, err := resolveBrowserExecutable("", "", "", t.TempDir())
	if err != nil {
		t.Skipf("本机没装浏览器，自动探测失败属预期：%v", err)
	}
	if source != "auto" {
		t.Fatalf("source = %q，期望 auto", source)
	}
	if path == "" {
		t.Fatal("自动探测返回了空路径")
	}
}

// ---- chromium 运行时 ----

func writeFakeRuntime(t *testing.T, dir, rel string) string {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return full
}

func chromeBinaryName() string {
	if runtime.GOOS == "windows" {
		return "chrome.exe"
	}
	return "chrome"
}

// runtime=chromium 且已下载 → source=runtime-chromium。
func TestResolveBrowserRuntimeChromiumInstalled(t *testing.T) {
	dir := t.TempDir()
	// 实现只要能在 <dir>/browsers/chromium 下找到名为 chrome(.exe) 的文件即可
	writeFakeRuntime(t, dir, filepath.Join("browsers", "chromium", chromeBinaryName()))

	path, source, err := resolveBrowserExecutable("", "", "chromium", dir)
	if err != nil {
		t.Fatalf("runtime=chromium 已安装却报错：%v", err)
	}
	if source != "runtime-chromium" {
		t.Fatalf("source = %q，期望 runtime-chromium", source)
	}
	if !strings.HasSuffix(path, chromeBinaryName()) {
		t.Fatalf("path = %q，期望指向 %s", path, chromeBinaryName())
	}
}

// runtime=chromium 但没下载 → 报错，且提示先 ensure。
func TestResolveBrowserRuntimeChromiumMissing(t *testing.T) {
	_, source, err := resolveBrowserExecutable("", "", "chromium", t.TempDir())
	if err == nil {
		t.Fatalf("没下载时应报错，实际 source=%s", source)
	}
	msg := err.Error()
	if !strings.Contains(msg, "CDP_LAUNCH_FAILED") {
		t.Fatalf("错误串要带 CDP_LAUNCH_FAILED，得到 %q", msg)
	}
	lower := strings.ToLower(msg)
	if !strings.Contains(lower, "ensure") && !strings.Contains(msg, "下载") {
		t.Fatalf("错误串要提示先下载（ensure），得到 %q", msg)
	}
}

// 非法 runtime 值不许静默当成自动探测。
func TestResolveBrowserRuntimeInvalidValue(t *testing.T) {
	_, source, err := resolveBrowserExecutable("", "", "firefox", t.TempDir())
	if err == nil {
		t.Fatalf("非法 runtime 应报错，实际 source=%s", source)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "runtime") {
		t.Fatalf("错误串要提到 runtime，得到 %q", err.Error())
	}
}

// runtime=playwright 且 <data-dir>/browsers/playwright 下有 chrome → 用它。
func TestResolveBrowserRuntimePlaywrightInstalled(t *testing.T) {
	dir := t.TempDir()
	writeFakeRuntime(t, dir, filepath.Join("browsers", "playwright", chromeBinaryName()))

	path, source, err := resolveBrowserExecutable("", "", "playwright", dir)
	if err != nil {
		t.Fatalf("runtime=playwright 已安装却报错：%v", err)
	}
	if source != "runtime-playwright" {
		t.Fatalf("source = %q，期望 runtime-playwright", source)
	}
	if !strings.HasSuffix(path, chromeBinaryName()) {
		t.Fatalf("path = %q", path)
	}
}

// 完整浏览器（任意 source）在 headless=true 时都要带 --headless=new；
// headless=false 都不带。现在没有 headless shell 这个特例了。
func TestBrowserLaunchArgsHeadlessFlag(t *testing.T) {
	hasHeadless := func(args []string) bool {
		for _, a := range args {
			if strings.HasPrefix(a, "--headless") {
				return true
			}
		}
		return false
	}

	for _, source := range []string{"auto", "config", "explicit", "runtime-chromium", "runtime-playwright"} {
		args := browserLaunchArgs(9222, "/tmp/p", "", true, source)
		if !hasHeadless(args) {
			t.Fatalf("%s headless=true 应带 --headless=new，实际：%v", source, args)
		}
		args = browserLaunchArgs(9222, "/tmp/p", "", false, source)
		if hasHeadless(args) {
			t.Fatalf("%s headless=false 不该带 --headless，实际：%v", source, args)
		}
	}

	withURL := browserLaunchArgs(9222, "/tmp/p", "about:blank", true, "auto")
	if withURL[len(withURL)-1] != "about:blank" {
		t.Fatalf("url 应在最后，实际：%v", withURL)
	}
}

// ---- Playwright 来源标注 ----

// <data-dir>/browsers/playwright 下找到的 → bundled。
func TestPlaywrightSourceBundled(t *testing.T) {
	dir := t.TempDir()
	writeFakeRuntime(t, dir, filepath.Join("browsers", "playwright", chromeBinaryName()))

	path, source := FindPlaywrightExecutableWithSource(dir)
	if path == "" {
		t.Fatal("bundled 路径下应能找到 chrome")
	}
	if source != "bundled" {
		t.Fatalf("source = %q，期望 bundled", source)
	}
}

// 命中 PLAYWRIGHT_BROWSERS_PATH → env（哪怕目录名不是 ms-playwright）。
func TestPlaywrightSourceEnv(t *testing.T) {
	root := t.TempDir()
	exe := filepath.Join(root, "chromium-9999", "chrome-win", chromeBinaryName())
	if runtime.GOOS == "darwin" {
		exe = filepath.Join(root, "chromium-9999", "chrome-mac", "Chromium.app", "Contents", "MacOS", "Chromium")
	}
	if runtime.GOOS == "linux" {
		exe = filepath.Join(root, "chromium-9999", "chrome-linux", "chrome")
	}
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PLAYWRIGHT_BROWSERS_PATH", root)

	path, source := FindPlaywrightExecutableWithSource(t.TempDir())
	if path == "" {
		t.Fatal("PLAYWRIGHT_BROWSERS_PATH 下应能找到 chrome")
	}
	if source != "env" {
		t.Fatalf("source = %q，期望 env", source)
	}
}

// PLAYWRIGHT_BROWSERS_PATH 尾斜杠也要认出是同一个目录。
func TestPlaywrightSourceEnvTrailingSlash(t *testing.T) {
	root := t.TempDir()
	exe := filepath.Join(root, "chromium-1234", "chrome-win", chromeBinaryName())
	if runtime.GOOS == "darwin" {
		exe = filepath.Join(root, "chromium-1234", "chrome-mac", "Chromium.app", "Contents", "MacOS", "Chromium")
	}
	if runtime.GOOS == "linux" {
		exe = filepath.Join(root, "chromium-1234", "chrome-linux", "chrome")
	}
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PLAYWRIGHT_BROWSERS_PATH", root+string(os.PathSeparator))

	path, source := FindPlaywrightExecutableWithSource(t.TempDir())
	if path == "" {
		t.Fatal("带尾斜杠时也应找到")
	}
	if source != "env" {
		t.Fatalf("source = %q，期望 env（尾斜杠不该影响判定）", source)
	}
}

// 哪里都没有 → 空路径，来源也是空。
func TestPlaywrightSourceNone(t *testing.T) {
	t.Setenv("PLAYWRIGHT_BROWSERS_PATH", t.TempDir())
	path, source := FindPlaywrightExecutableWithSource(t.TempDir())
	if path != "" {
		t.Fatalf("不该找到，实际 path=%q source=%q", path, source)
	}
	if source != "" {
		t.Fatalf("没找到时 source 应为空，实际 %q", source)
	}
}

// ---- Chromium 启动参数：sandbox 与 profile 目录 ----

// 默认（sandbox=false）必须带 --no-sandbox：这台 Server 2022 上
// Chromium 带默认沙箱会 STATUS_BREAKPOINT 崩溃。
func TestBrowserLaunchArgsNoSandboxByDefault(t *testing.T) {
	args := browserLaunchArgs(9222, `C:\tmp\p`, "", true, "runtime-chromium", false)
	found := false
	for _, a := range args {
		if a == "--no-sandbox" {
			found = true
		}
	}
	if !found {
		t.Fatalf("sandbox=false 时必须带 --no-sandbox，实际：%v", args)
	}
}

// 显式要求沙箱时不许带 --no-sandbox。
func TestBrowserLaunchArgsSandboxEnabled(t *testing.T) {
	args := browserLaunchArgs(9222, `C:\tmp\p`, "", true, "runtime-chromium", true)
	for _, a := range args {
		if a == "--no-sandbox" {
			t.Fatalf("sandbox=true 时不该带 --no-sandbox，实际：%v", args)
		}
	}
}

// sandbox 开关不该影响其它参数：端口、profile、headless、url 都要在。
func TestBrowserLaunchArgsSandboxKeepsOthers(t *testing.T) {
	args := browserLaunchArgs(9687, `C:\tmp\p`, "about:blank", true, "auto", false)
	joined := strings.Join(args, " ")
	for _, want := range []string{"--remote-debugging-port=9687", `--user-data-dir=C:\tmp\p`, "--headless=new", "about:blank"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("缺参数 %q，实际：%v", want, args)
		}
	}
}

// 默认 profile 目录必须落在 data-dir 下，不能是 os.TempDir()。
func TestCDPProfileDirUnderDataDir(t *testing.T) {
	dataDir := t.TempDir()
	SetBrowserDefaults("", "", dataDir)
	t.Cleanup(func() { SetBrowserDefaults("", "", "") })

	dir, err := cdpPrepareProfileDir("")
	if err != nil {
		t.Fatalf("cdpPrepareProfileDir 报错：%v", err)
	}
	clean := filepath.Clean(dir)
	// 必须在 data-dir 下（t.TempDir() 本身就在 os.TempDir() 里，所以只能正向断言）
	if !strings.HasPrefix(clean, filepath.Clean(dataDir)+string(os.PathSeparator)) {
		t.Fatalf("profile 目录 %s 不在 data-dir %s 下", clean, dataDir)
	}
	// 必须真的可写
	probe := filepath.Join(dir, "probe.txt")
	if err := os.WriteFile(probe, []byte("x"), 0o644); err != nil {
		t.Fatalf("profile 目录不可写：%v", err)
	}
	_ = os.Remove(probe)
}

// 配置了 browser_profile_dir 时，profile 必须落在该目录下。
func TestCDPProfileDirFromConfig(t *testing.T) {
	SetBrowserDefaults("", "", t.TempDir())
	custom := filepath.Join(t.TempDir(), "custom-cdp-profile")
	SetBrowserProfileDir(custom)
	t.Cleanup(func() { SetBrowserProfileDir(""); SetBrowserDefaults("", "", "") })

	dir, err := cdpPrepareProfileDir("")
	if err != nil {
		t.Fatalf("cdpPrepareProfileDir 报错：%v", err)
	}
	if !strings.HasPrefix(filepath.Clean(dir), filepath.Clean(custom)) {
		t.Fatalf("profile 目录 %s 不在配置的 %s 下", dir, custom)
	}
}

// 配置了但不可写必须报错，不许静默回退到别的目录。
func TestCDPProfileDirConfigUnwritableFails(t *testing.T) {
	SetBrowserDefaults("", "", t.TempDir())
	SetBrowserProfileDir(`Z:\definitely\not\writable\talon-profile`)
	t.Cleanup(func() { SetBrowserProfileDir(""); SetBrowserDefaults("", "", "") })

	if _, err := cdpPrepareProfileDir(""); err == nil {
		t.Fatal("配置的 profile 目录不可写时必须报错")
	}
}

// 显式传 profile_dir 优先级高于配置。
func TestCDPProfileDirExplicitWins(t *testing.T) {
	SetBrowserDefaults("", "", t.TempDir())
	SetBrowserProfileDir(filepath.Join(t.TempDir(), "from-config"))
	explicit := filepath.Join(t.TempDir(), "from-params")
	SetBrowserProfileDir(filepath.Join(t.TempDir(), "from-config2"))
	t.Cleanup(func() { SetBrowserProfileDir(""); SetBrowserDefaults("", "", "") })

	dir, err := cdpPrepareProfileDir(explicit)
	if err != nil {
		t.Fatalf("报错：%v", err)
	}
	if !strings.HasPrefix(filepath.Clean(dir), filepath.Clean(explicit)) {
		t.Fatalf("显式参数应优先，得到 %s，期望在 %s 下", dir, explicit)
	}
}
