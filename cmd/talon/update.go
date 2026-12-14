package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"talon/internal/config"
	"talon/internal/executor"
	"talon/internal/protocol"
)

const (
	defaultUpdateBase = "https://dashboard.kites.zone/talon-bin"
	updateDirName     = "update"
)

const updateUsageText = `用法：
  talon update [--check] [--force] [--data-dir <path>] [--base <url>]

  --check          只检查，不下载、不替换
  --force          版本相同也重装（用于修复损坏的安装）
  --data-dir       数据目录，默认是 talon 可执行文件所在目录
  --base           更新源，默认 https://dashboard.kites.zone/talon-bin
                   （也可用环境变量 TALON_BASE）
  --help           显示本帮助

默认行为：读取 <base>/version.json，有更新就下载对应安装包，校验后解压到
<data-dir>/update/staging/，再启动一个脱离进程树的升级器完成
「停旧进程 → 替换文件 → 启动新进程」。升级器日志：
<data-dir>/update/last-update.log

退出码：0 已是最新或升级器已启动；1 检查/下载/校验/启动升级器失败；2 参数错误。

代理：与 browser.ensure 一致，依次读取 config.toml 的 browser_proxy、
HTTPS_PROXY、HTTP_PROXY。
`

type updateManifest struct {
	Version     string `json:"version"`
	Notes       string `json:"notes"`
	PublishedAt string `json:"published_at"`
	URL         string `json:"url,omitempty"`
}

type updateCheck struct {
	Current     string
	Latest      string
	Available   bool
	Comparison  int
	PublishedAt string
	Notes       string
	Base        string
	Message     string
}

type updateOptions struct {
	DataDir        string
	Base           string
	InstallExe     string
	CurrentVersion string
	Check          bool
	Force          bool
	Out            io.Writer
	Err            io.Writer
	HTTP           *http.Client
	StartHelper    startHelperFunc
}

type startHelperFunc func(exe string, args []string, dir string, env []string) (int, error)

func defaultStartHelper(exe string, args []string, dir string, env []string) (int, error) {
	return executor.StartDetached(exe, args, dir, env)
}

func runUpdate(args []string) int {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() { fmt.Fprint(os.Stderr, updateUsageText) }
	dataDir := fs.String("data-dir", "", "data directory")
	check := fs.Bool("check", false, "only check")
	force := fs.Bool("force", false, "reinstall the same version")
	base := fs.String("base", "", "update source base URL")
	// Deprecated old flags: accepted so an existing shortcut does not break.
	// The new command installs by default; --yes is now a no-op.
	_ = fs.Bool("yes", false, "deprecated: updates run by default")
	_ = fs.String("role", "", "deprecated: the running process is detected automatically")
	// Internal updater mode. It is documented in UPDATE.md but not part of the
	// normal user-facing syntax.
	apply := fs.Bool("apply", false, "internal: apply a staged package")
	staging := fs.String("staging", "", "internal: staged package directory")
	installDir := fs.String("install-dir", "", "internal: installation directory")
	parentPID := fs.Int("parent-pid", 0, "internal: parent process to wait for")
	targetVersion := fs.String("version", "", "internal: target version")
	noRestart := fs.Bool("no-restart", false, "internal: replace files but do not start the node")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprint(os.Stderr, updateUsageText)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "talon update: unexpected argument %q\n\n", fs.Arg(0))
		fmt.Fprint(os.Stderr, updateUsageText)
		return 2
	}

	if *dataDir == "" {
		*dataDir = defaultDataDir()
	}
	absData, err := filepath.Abs(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon update: cannot resolve data dir: %v\n", err)
		return 1
	}
	*dataDir = absData

	if *apply {
		if *check {
			fmt.Fprint(os.Stderr, "talon update: --apply cannot be combined with --check\n")
			return 2
		}
		absInstall := strings.TrimSpace(*installDir)
		if absInstall == "" {
			exe, exeErr := os.Executable()
			if exeErr != nil {
				fmt.Fprintf(os.Stderr, "talon update: cannot locate talon: %v\n", exeErr)
				return 1
			}
			absInstall = filepath.Dir(exe)
		}
		absStaging := strings.TrimSpace(*staging)
		if absStaging == "" {
			fmt.Fprint(os.Stderr, "talon update: --apply requires --staging\n")
			return 2
		}
		if a, aErr := filepath.Abs(absInstall); aErr == nil {
			absInstall = a
		}
		if a, aErr := filepath.Abs(absStaging); aErr == nil {
			absStaging = a
		}
		return runUpdateApply(applyOptions{
			DataDir:    *dataDir,
			InstallDir: absInstall,
			StagingDir: absStaging,
			Version:    strings.TrimSpace(*targetVersion),
			ParentPID:  *parentPID,
			NoRestart:  *noRestart,
		})
	}

	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon update: cannot locate talon: %v\n", err)
		return 1
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}

	baseURL := strings.TrimSpace(*base)
	if baseURL == "" {
		baseURL = strings.TrimSpace(os.Getenv("TALON_BASE"))
	}
	if baseURL == "" {
		baseURL = defaultUpdateBase
	}
	baseURL = strings.TrimRight(baseURL, "/")

	proxy := ""
	values, cfgErr := config.Load(*dataDir)
	if cfgErr != nil {
		fmt.Fprintf(os.Stderr, "talon update: warning: cannot read config.toml: %v\n", cfgErr)
	}
	proxy = executor.ResolveEnsureProxy(values.BrowserProxy)
	client, err := executor.NewEnsureHTTPClient(proxy, 6*time.Minute)
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon update: %v\n", err)
		return 1
	}

	return runUpdateWithOptions(context.Background(), updateOptions{
		DataDir:        *dataDir,
		Base:           baseURL,
		InstallExe:     exe,
		CurrentVersion: protocol.Version,
		Check:          *check,
		Force:          *force,
		Out:            os.Stdout,
		Err:            os.Stderr,
		HTTP:           client,
		StartHelper:    defaultStartHelper,
	})
}

func runUpdateWithOptions(ctx context.Context, opts updateOptions) int {
	out := opts.Out
	if out == nil {
		out = io.Discard
	}
	errOut := opts.Err
	if errOut == nil {
		errOut = io.Discard
	}
	if strings.TrimSpace(opts.CurrentVersion) == "" {
		opts.CurrentVersion = protocol.Version
	}
	if strings.TrimSpace(opts.Base) == "" {
		opts.Base = defaultUpdateBase
	}
	if opts.HTTP == nil {
		opts.HTTP = &http.Client{Timeout: 6 * time.Minute}
	}
	if opts.StartHelper == nil {
		opts.StartHelper = defaultStartHelper
	}

	info, err := checkForUpdate(ctx, opts.HTTP, opts.Base, opts.CurrentVersion)
	if err != nil {
		fmt.Fprintf(errOut, "talon update: 检查更新失败：%v\n", err)
		if !opts.Check {
			_ = appendUpdateLog(opts.DataDir, "error", "检查更新失败：%v", err)
		}
		return 1
	}
	printUpdateCheck(out, info)

	if opts.Check {
		return 0
	}

	installable := info.Available || (opts.Force && info.Comparison == 0)
	if !installable {
		if opts.Force {
			fmt.Fprintf(out, "远程版本比当前旧，拒绝降级：当前 %s，远程 %s。\n", info.Current, info.Latest)
		}
		return 0
	}

	_ = resetUpdateLog(opts.DataDir)
	_ = appendUpdateLog(opts.DataDir, "info", "开始升级：当前 %s，目标 %s，源 %s", info.Current, info.Latest, info.Base)
	if opts.Force && info.Comparison == 0 {
		fmt.Fprintf(out, "版本相同，按 --force 重装 %s。\n", info.Latest)
		_ = appendUpdateLog(opts.DataDir, "info", "--force：重装相同版本")
	}

	if err := os.MkdirAll(filepath.Join(opts.DataDir, updateDirName), 0o755); err != nil {
		fmt.Fprintf(errOut, "talon update: 无法创建更新目录：%v\n", err)
		_ = appendUpdateLog(opts.DataDir, "error", "无法创建更新目录：%v", err)
		return 1
	}

	pkgName := updatePackageName(info.Latest)
	pkgURL := strings.TrimRight(info.Base, "/") + "/" + pkgName
	pkgPath := filepath.Join(opts.DataDir, updateDirName, pkgName)
	fmt.Fprintf(out, "下载：%s\n", pkgURL)
	_ = appendUpdateLog(opts.DataDir, "info", "下载安装包 %s", pkgURL)
	size, err := downloadUpdatePackage(ctx, opts.HTTP, pkgURL, pkgPath)
	if err != nil {
		fmt.Fprintf(errOut, "talon update: 下载失败：%v\n", err)
		_ = appendUpdateLog(opts.DataDir, "error", "下载失败：%v", err)
		return 1
	}
	fmt.Fprintf(out, "已下载：%s（%d 字节）\n", pkgPath, size)
	_ = appendUpdateLog(opts.DataDir, "info", "下载完成：%s（%d 字节）", pkgPath, size)

	stagingDir := filepath.Join(opts.DataDir, updateDirName, "staging")
	if err := stageUpdatePackage(pkgPath, stagingDir); err != nil {
		fmt.Fprintf(errOut, "talon update: 安装包校验/解压失败：%v\n", err)
		_ = appendUpdateLog(opts.DataDir, "error", "安装包校验/解压失败：%v", err)
		return 1
	}
	fmt.Fprintf(out, "校验并解压完成：%s\n", stagingDir)
	_ = appendUpdateLog(opts.DataDir, "info", "校验并解压完成：%s", stagingDir)

	updater, err := prepareUpdaterBinary(opts.DataDir, opts.InstallExe)
	if err != nil {
		fmt.Fprintf(errOut, "talon update: 准备升级器失败：%v\n", err)
		_ = appendUpdateLog(opts.DataDir, "error", "准备升级器失败：%v", err)
		return 1
	}
	installDir := filepath.Dir(opts.InstallExe)
	helperArgs := []string{
		"update", "--apply",
		"--staging", stagingDir,
		"--data-dir", opts.DataDir,
		"--install-dir", installDir,
		"--parent-pid", strconv.Itoa(os.Getpid()),
		"--version", info.Latest,
	}
	pid, err := opts.StartHelper(updater, helperArgs, opts.DataDir, nil)
	if err != nil {
		fmt.Fprintf(errOut, "talon update: 启动升级器失败：%v\n", err)
		_ = appendUpdateLog(opts.DataDir, "error", "启动升级器失败：%v", err)
		return 1
	}
	if pid > 0 {
		fmt.Fprintf(out, "升级器已启动（PID %d）。当前进程退出，升级继续在后台执行。\n", pid)
		_ = appendUpdateLog(opts.DataDir, "info", "升级器已启动（PID %d），父进程退出", pid)
	} else {
		fmt.Fprintf(out, "升级器已通过计划任务启动。当前进程退出，升级继续在后台执行。\n")
		_ = appendUpdateLog(opts.DataDir, "info", "升级器已通过计划任务启动，父进程退出")
	}
	fmt.Fprintf(out, "日志：%s\n", updateLogPath(opts.DataDir))
	return 0
}

func printUpdateCheck(w io.Writer, info updateCheck) {
	fmt.Fprintf(w, "当前版本：%s\n", info.Current)
	fmt.Fprintf(w, "最新版本：%s\n", info.Latest)
	if info.Available {
		fmt.Fprintf(w, "是否有更新：有（%s → %s）\n", info.Current, info.Latest)
	} else {
		fmt.Fprintf(w, "是否有更新：否\n")
	}
	fmt.Fprintf(w, "更新源：  %s\n", info.Base)
	if info.PublishedAt != "" {
		fmt.Fprintf(w, "发布时间：%s\n", info.PublishedAt)
	}
	if info.Notes != "" {
		fmt.Fprintf(w, "说明：    %s\n", info.Notes)
	}
	if info.Message != "" {
		fmt.Fprintln(w, info.Message)
	}
}

func checkForUpdate(ctx context.Context, client *http.Client, base, current string) (updateCheck, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	info := updateCheck{Current: current, Base: base}
	manifestURL := base + "/version.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return info, err
	}
	req.Header.Set("Cache-Control", "no-store")
	resp, err := client.Do(req)
	if err != nil {
		return info, fmt.Errorf("GET %s: %w", manifestURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return info, fmt.Errorf("GET %s: HTTP %d", manifestURL, resp.StatusCode)
	}
	var manifest updateManifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&manifest); err != nil {
		return info, fmt.Errorf("%s 不是合法 JSON：%v", manifestURL, err)
	}
	manifest.Version = strings.TrimSpace(manifest.Version)
	if manifest.Version == "" {
		return info, fmt.Errorf("%s 缺少 version 字段", manifestURL)
	}
	cmp, ok := compareUpdateVersions(manifest.Version, current)
	if !ok {
		return info, fmt.Errorf("版本号无法解析：远程 %q，当前 %q", manifest.Version, current)
	}
	info.Latest = manifest.Version
	info.Comparison = cmp
	info.Available = cmp > 0
	info.PublishedAt = strings.TrimSpace(manifest.PublishedAt)
	info.Notes = strings.TrimSpace(manifest.Notes)
	switch {
	case cmp > 0:
		info.Message = fmt.Sprintf("发现新版本 %s（当前 %s）。", manifest.Version, current)
	case cmp == 0:
		info.Message = fmt.Sprintf("已是最新版本（%s）。", current)
	default:
		info.Message = fmt.Sprintf("远程版本 %s 比当前 %s 旧。", manifest.Version, current)
	}
	return info, nil
}

// updatePackageName derives the release artifact name from the manifest
// version. Release builds use the bare version (no leading "v").
func updatePackageName(version string) string {
	v := strings.TrimSpace(version)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	switch runtime.GOOS {
	case "windows":
		return fmt.Sprintf("talon-%s-windows-amd64.zip", v)
	case "linux":
		return fmt.Sprintf("talon-%s-linux-%s.tar.gz", v, runtime.GOARCH)
	default:
		return fmt.Sprintf("talon-%s-%s-%s.tar.gz", v, runtime.GOOS, runtime.GOARCH)
	}
}

// parseUpdateVersion accepts "1.2.3", "v1.2.3" and ignores a prerelease/build
// suffix for ordering. It rejects empty, negative or non-numeric components.
func parseUpdateVersion(s string) ([]int, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	if s == "" {
		return nil, false
	}
	parts := strings.Split(s, ".")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			return nil, false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

// compareUpdateVersions returns -1, 0 or 1 and false when either side is not a
// dotted numeric version.
func compareUpdateVersions(a, b string) (int, bool) {
	av, ok := parseUpdateVersion(a)
	if !ok {
		return 0, false
	}
	bv, ok := parseUpdateVersion(b)
	if !ok {
		return 0, false
	}
	for i := 0; i < len(av) || i < len(bv); i++ {
		var x, y int
		if i < len(av) {
			x = av[i]
		}
		if i < len(bv) {
			y = bv[i]
		}
		if x < y {
			return -1, true
		}
		if x > y {
			return 1, true
		}
	}
	return 0, true
}

func downloadUpdatePackage(ctx context.Context, client *http.Client, url, dest string) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return 0, err
	}
	tmp := dest + ".part"
	_ = os.Remove(tmp)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Cache-Control", "no-store")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return 0, fmt.Errorf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	const maxPackage = 512 << 20
	n, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxPackage+1))
	syncErr := f.Sync()
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return 0, copyErr
	}
	if syncErr != nil {
		_ = os.Remove(tmp)
		return 0, syncErr
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return 0, closeErr
	}
	if n > maxPackage {
		_ = os.Remove(tmp)
		return 0, fmt.Errorf("安装包超过 %d 字节", maxPackage)
	}
	if n == 0 {
		_ = os.Remove(tmp)
		return 0, fmt.Errorf("安装包为空")
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	return n, nil
}

// prepareUpdaterBinary copies the running talon binary next to the update
// data. The updater must not run from the installation directory: Windows
// locks a running image, and on Linux replacing the running file is needlessly
// surprising.
func prepareUpdaterBinary(dataDir, installExe string) (string, error) {
	name := "talon-updater"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	dst := filepath.Join(dataDir, updateDirName, name)
	src, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(src); err == nil {
		src = resolved
	}
	_ = os.Remove(dst)
	if err := copyFile(src, dst, 0o755); err != nil {
		return "", err
	}
	_ = installExe
	return dst, nil
}
