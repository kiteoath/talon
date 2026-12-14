//go:build windows

package executor

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// CREATE_BREAKAWAY_FROM_JOB lets the child leave the Job Object that
	// executor.processTree / process.start attached to this process. Without
	// it, closing the parent's job handle (or terminating the tree) kills the
	// updater too.
	createBreakawayFromJob = 0x01000000
	// DETACHED_PROCESS gives the child no console and no inherited stdio.
	detachedProcess = 0x00000008
)

// StartDetached starts exe outside this process tree and returns its PID.
//
// On Windows the first attempt uses CREATE_BREAKAWAY_FROM_JOB |
// DETACHED_PROCESS. A Job Object that does not allow breakaway makes
// CreateProcess fail with access denied; in that case a one-shot scheduled
// task (created and run through schtasks) is used instead. Task Scheduler
// starts the process from its own service, so it cannot inherit the caller's
// job. The scheduled-task fallback does not inherit the caller's environment;
// callers must pass everything the child needs on its command line.
func StartDetached(exe string, args []string, dir string, env []string) (int, error) {
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createBreakawayFromJob | detachedProcess,
		HideWindow:    true,
	}
	if err := cmd.Start(); err == nil {
		pid := cmd.Process.Pid
		_ = cmd.Process.Release()
		return pid, nil
	} else {
		firstErr := err
		pid, fallbackErr := startDetachedViaScheduledTask(exe, args, dir)
		if fallbackErr == nil {
			return pid, nil
		}
		return 0, fmt.Errorf("脱离进程树启动失败: %v；计划任务兜底也失败: %v", firstErr, fallbackErr)
	}
}

// startDetachedViaScheduledTask creates a one-shot task and runs it
// immediately. The task is marked /Z so Windows removes it after the run.
//
// schtasks caps /TR at 261 characters, while the updater command line (staging
// paths, data dir, install dir) is routinely longer. The task therefore points
// at a small .cmd wrapper in the temp directory; the wrapper holds the real
// command line and deletes itself when the updater exits.
func startDetachedViaScheduledTask(exe string, args []string, dir string) (int, error) {
	if _, err := os.Stat(exe); err != nil {
		return 0, fmt.Errorf("可执行文件不存在: %v", err)
	}
	commandLine := syscall.EscapeArg(exe)
	for _, arg := range args {
		commandLine += " " + syscall.EscapeArg(arg)
	}

	launchDir, err := os.MkdirTemp("", "talon-update-")
	if err != nil {
		return 0, fmt.Errorf("创建计划任务启动目录失败: %v", err)
	}
	script := filepath.Join(launchDir, "launch.cmd")
	var b strings.Builder
	b.WriteString("@echo off\r\n")
	if dir = strings.TrimSpace(dir); dir != "" {
		b.WriteString("cd /d ")
		b.WriteString(syscall.EscapeArg(dir))
		b.WriteString("\r\n")
	}
	b.WriteString(commandLine)
	b.WriteString("\r\n")
	b.WriteString("del \"%~f0\" >nul 2>&1\r\n")
	if err := os.WriteFile(script, []byte(b.String()), 0o600); err != nil {
		_ = os.RemoveAll(launchDir)
		return 0, fmt.Errorf("写计划任务启动脚本失败: %v", err)
	}

	comspec := os.Getenv("COMSPEC")
	if comspec == "" {
		comspec = "cmd.exe"
	}
	taskCommand := syscall.EscapeArg(comspec) + " /c " + syscall.EscapeArg(script)
	if len(taskCommand) > 261 {
		_ = os.RemoveAll(launchDir)
		return 0, fmt.Errorf("计划任务命令行仍然过长（%d 字符）", len(taskCommand))
	}

	name := "TalonUpdate-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	// /ST is required even for /SC ONCE. /RUN below starts it immediately.
	create := exec.Command("schtasks.exe", "/Create", "/TN", name,
		"/TR", taskCommand, "/SC", "ONCE", "/ST", "23:59", "/Z", "/F")
	create.Dir = launchDir
	if out, err := create.CombinedOutput(); err != nil {
		_ = os.RemoveAll(launchDir)
		return 0, fmt.Errorf("schtasks /Create: %v: %s", err, strings.TrimSpace(string(out)))
	}
	run := exec.Command("schtasks.exe", "/Run", "/TN", name)
	if out, err := run.CombinedOutput(); err != nil {
		_ = exec.Command("schtasks.exe", "/Delete", "/TN", name, "/F").Run()
		_ = os.RemoveAll(launchDir)
		return 0, fmt.Errorf("schtasks /Run: %v: %s", err, strings.TrimSpace(string(out)))
	}
	// Task Scheduler owns the process now; no meaningful PID is available.
	return 0, nil
}
