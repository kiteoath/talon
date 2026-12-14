package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type applyOptions struct {
	DataDir    string
	InstallDir string
	StagingDir string
	Version    string
	ParentPID  int
	// NoRestart is an internal escape hatch used by tests and by operators who
	// manage the runtime themselves. Normal upgrades always restart.
	NoRestart bool
}

// installProcess is one process running from the installation directory (or a
// run-node.ps1 / run-hub.ps1 wrapper for it).
type installProcess struct {
	PID         int
	Name        string
	Executable  string
	CommandLine string
	Role        string
	Wrapper     bool
}

// runtimeState describes what was running before the swap so the updater can
// start the same thing afterwards.
type runtimeState struct {
	Roles       []string
	Services    []string
	WrapperRole string
	HubPort     string
}

// runUpdateApply is the detached updater. It runs from a copy outside the
// installation directory, waits for the talon update process to exit, stops
// the old runtime, swaps only program files, and starts the new version.
// config.toml and logs/ are never deleted or rewritten.
func runUpdateApply(opts applyOptions) int {
	logf := func(level, format string, args ...any) {
		_ = appendUpdateLog(opts.DataDir, level, format, args...)
	}
	if err := os.MkdirAll(filepath.Join(opts.DataDir, updateDirName), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "talon update --apply: 无法创建更新目录：%v\n", err)
		return 1
	}
	logf("info", "升级器启动：pid=%d install=%s staging=%s data=%s target=%s",
		os.Getpid(), opts.InstallDir, opts.StagingDir, opts.DataDir, opts.Version)
	if opts.ParentPID > 0 {
		logf("info", "等待父进程 %d 退出", opts.ParentPID)
		if !waitForProcessExit(opts.ParentPID, 60*time.Second) {
			logf("error", "等待父进程退出超时（60 秒）")
			fmt.Fprintln(os.Stderr, "talon update --apply: 等待父进程退出超时")
			return 1
		}
	}

	if opts.InstallDir == "" || opts.StagingDir == "" || opts.DataDir == "" {
		logf("error", "参数不完整：install-dir/staging/data-dir 都必须提供")
		fmt.Fprintln(os.Stderr, "talon update --apply: 参数不完整")
		return 1
	}
	required := filepath.Join(opts.StagingDir, "talon")
	if runtime.GOOS == "windows" {
		required = filepath.Join(opts.StagingDir, "talon.exe")
	}
	if !fileExists(required) {
		logf("error", "staging 缺少新版本主程序：%s", required)
		fmt.Fprintf(os.Stderr, "talon update --apply: staging 缺少 %s\n", required)
		return 1
	}

	state, err := stopRuntime(opts.InstallDir, opts.DataDir, opts.ParentPID)
	if err != nil {
		logf("error", "停止旧进程失败：%v", err)
		fmt.Fprintf(os.Stderr, "talon update --apply: 停止旧进程失败：%v\n", err)
		return 1
	}
	logf("info", "旧进程已停止：roles=%v services=%v wrapper=%q",
		state.Roles, state.Services, state.WrapperRole)

	replaced, err := replaceInstalledFiles(opts.StagingDir, opts.InstallDir)
	if err != nil {
		rollbackReplacement(opts.DataDir, replaced)
		logf("error", "替换程序文件失败，已回滚：%v", err)
		fmt.Fprintf(os.Stderr, "talon update --apply: 替换失败：%v\n", err)
		return 1
	}
	for _, item := range replaced {
		logf("info", "已替换 %s", item.target)
	}

	if opts.NoRestart {
		commitReplacement(replaced)
		logf("info", "升级完成：%s；按 --no-restart 未启动进程；config.toml 与 logs/ 未改动", opts.Version)
		fmt.Printf("talon update: 已替换文件 %s（--no-restart，未启动；日志 %s）\n", opts.Version, updateLogPath(opts.DataDir))
		return 0
	}

	if err := startRuntime(state, opts.InstallDir, opts.DataDir); err != nil {
		logf("error", "启动新版本失败，回滚程序文件：%v", err)
		rollbackReplacement(opts.DataDir, replaced)
		if restartErr := startRuntime(state, opts.InstallDir, opts.DataDir); restartErr != nil {
			logf("error", "回滚后仍无法启动旧版本：%v", restartErr)
		}
		fmt.Fprintf(os.Stderr, "talon update --apply: 启动新版本失败：%v\n", err)
		return 1
	}

	commitReplacement(replaced)
	logf("info", "升级完成：%s；config.toml 与 logs/ 未改动", opts.Version)
	fmt.Printf("talon update: 升级完成 %s（日志 %s）\n", opts.Version, updateLogPath(opts.DataDir))
	return 0
}

func replaceInstalledFiles(stagingDir, installDir string) ([]replacedFile, error) {
	names := installedFileNames()
	if len(names) == 0 {
		return nil, fmt.Errorf("没有可替换的文件")
	}
	var done []replacedFile
	for _, name := range names {
		src := filepath.Join(stagingDir, name)
		if !fileExists(src) {
			// talon-ui and talon-version.json are optional in minimal
			// packages. The main binary and talond are checked separately.
			if name == "talon.exe" || name == "talon" || name == "talond.exe" {
				return done, fmt.Errorf("安装包缺少 %s", name)
			}
			continue
		}
		target := filepath.Join(installDir, name)
		mode := os.FileMode(0o755)
		if strings.HasSuffix(name, ".json") {
			mode = 0o644
		}
		item, err := replaceWithBackup(src, target, mode)
		if err != nil {
			return done, err
		}
		done = append(done, item)
	}
	return done, nil
}

func installedFileNames() []string {
	if runtime.GOOS == "windows" {
		return []string{"talon.exe", "talond.exe", "talon-ui.exe", "talon-version.json"}
	}
	return []string{"talon"}
}
