//go:build windows

package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
)

func restartNode(exe, dataDir string) error {
	// Prefer an existing TalonNode scheduled task: it is how update.ps1
	// restarts the node and keeps the task's own working directory/account.
	if runHidden("schtasks.exe", "/Query", "/TN", "TalonNode") == nil {
		_ = runHidden("schtasks.exe", "/End", "/TN", "TalonNode")
		time.Sleep(700 * time.Millisecond)
		if err := runHidden("schtasks.exe", "/Run", "/TN", "TalonNode"); err != nil {
			return fmt.Errorf("启动计划任务 TalonNode 失败：%v", err)
		}
		return nil
	}

	script := `$target = '` + psSingleQuote(exe) + `';
Get-CimInstance Win32_Process -Filter "Name='talon.exe'" -ErrorAction SilentlyContinue |
  Where-Object {
    $_.ExecutablePath -and $_.ExecutablePath.Equals($target, [StringComparison]::OrdinalIgnoreCase) -and
    $_.CommandLine -match '(^|\s)node(\s|$)' -and $_.CommandLine -notmatch '(^|\s)ui(\s|$)'
  } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }`
	if err := runPowerShellHidden(script, 20*time.Second); err != nil {
		return fmt.Errorf("停止旧节点失败：%v", err)
	}
	time.Sleep(900 * time.Millisecond)

	cmd := exec.Command(exe, "node", "--data-dir", dataDir)
	cmd.Env = withoutRestartWaitEnv(os.Environ())
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x00000008 | 0x00000200, // DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动节点失败：%v", err)
	}
	_ = cmd.Process.Release()
	return nil
}

func runPowerShellHidden(script string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-EncodedCommand", encodePS(script))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("PowerShell 超时")
	}
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%v: %s", err, msg)
		}
		return err
	}
	return nil
}

func runHidden(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}

func psSingleQuote(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

func encodePS(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		b[i*2] = byte(v)
		b[i*2+1] = byte(v >> 8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// waitForRestartTarget blocks until pid exits or 15 seconds pass. The tray's
// restart helper is started before the old node cancels its context, so waiting
// here is what makes "graceful shutdown, then relaunch" deterministic.
func waitForRestartTarget(pid int) {
	const synchronize = 0x00100000
	h, err := syscall.OpenProcess(synchronize, false, uint32(pid))
	if err != nil {
		return
	}
	defer syscall.CloseHandle(h)
	_, _ = syscall.WaitForSingleObject(h, 15_000)
}
