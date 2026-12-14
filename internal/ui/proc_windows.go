//go:build windows

package ui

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

// platformStopNode stops only talon.exe processes whose image path is this
// installation's node binary. Never kill by image name: a hub started from the
// same exe would otherwise be taken down by a node update.
func platformStopNode(exe string) error {
	script := `$target = '` + psQuote(exe) + `';
Get-CimInstance Win32_Process -Filter "Name='talon.exe'" -ErrorAction SilentlyContinue |
  Where-Object { $_.ExecutablePath -and $_.ExecutablePath.Equals($target, [StringComparison]::OrdinalIgnoreCase) } |
  ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }`
	if err := runPowerShell(script, 20*time.Second); err != nil {
		return err
	}
	// Give Windows a moment to release the image lock.
	time.Sleep(800 * time.Millisecond)
	return nil
}

func platformRestartNode(exe, dataDir string) (bool, error) {
	if err := runHidden("schtasks.exe", 10*time.Second, "/Query", "/TN", "TalonNode"); err == nil {
		if err := runHidden("schtasks.exe", 15*time.Second, "/Run", "/TN", "TalonNode"); err != nil {
			return false, err
		}
		return true, nil
	}
	return platformSpawnDetached(exe, "node", "--data-dir", dataDir)
}

// platformRestartNodeWithPair stops only this installation's node processes
// (never a hub or the UI) and starts a fresh node with the one-time code in its
// environment. Putting the code in the command line would expose it in the
// process list; `talon node` already accepts TALON_PAIR_CODE.
func platformRestartNodeWithPair(exe, dataDir, code string) (bool, error) {
	if err := platformStopNodeProcesses(exe); err != nil {
		return false, err
	}
	cmd := exec.Command(exe, "node", "--data-dir", dataDir)
	cmd.Env = append(os.Environ(), "TALON_PAIR_CODE="+code)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x00000008 | 0x00000200, // DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP
	}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	_ = cmd.Process.Release()
	return true, nil
}

// platformStopNodeProcesses stops talon.exe node processes belonging to this
// executable path. It intentionally ignores `hub` and `ui`: pairing must not
// take down the hub that just issued the code.
func platformStopNodeProcesses(exe string) error {
	script := `$target = '` + psQuote(exe) + `';
Get-CimInstance Win32_Process -Filter "Name='talon.exe'" -ErrorAction SilentlyContinue |
  Where-Object {
    $_.ExecutablePath -and $_.ExecutablePath.Equals($target, [StringComparison]::OrdinalIgnoreCase) -and
    $_.CommandLine -match '(^|\s)node(\s|$)' -and $_.CommandLine -notmatch '(^|\s)ui(\s|$)'
  } |
  ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }`
	if err := runPowerShell(script, 20*time.Second); err != nil {
		return err
	}
	// Give Windows a moment to release the port/session before the new node starts.
	time.Sleep(900 * time.Millisecond)
	return nil
}

func platformRestartHub(exe, dataDir string) (bool, error) {
	return platformSpawnDetached(exe, "hub", "--data-dir", dataDir)
}

func platformRestartRole(exe, dataDir, role string) (bool, error) {
	if role == "hub" {
		return platformRestartHub(exe, dataDir)
	}
	return platformRestartNode(exe, dataDir)
}

func platformSpawnDetached(exe string, args ...string) (bool, error) {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x00000008 | 0x00000200, // DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP
	}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	_ = cmd.Process.Release()
	return true, nil
}

func runPowerShell(script string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	encoded := encodePowerShell(script)
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-EncodedCommand", encoded)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("PowerShell 超时")
	}
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			return err
		}
		return fmt.Errorf("%v: %s", err, msg)
	}
	return nil
}

func runHidden(name string, timeout time.Duration, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("%s 超时", name)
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

func psQuote(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

func encodePowerShell(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		b[i*2] = byte(v)
		b[i*2+1] = byte(v >> 8)
	}
	return base64.StdEncoding.EncodeToString(b)
}
