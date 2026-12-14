//go:build windows

package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const stillActive = 259

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}

func platformProcessStarted(pid int) (time.Time, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return time.Time{}, err
	}
	defer windows.CloseHandle(h)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return time.Time{}, err
	}
	return time.Unix(0, creation.Nanoseconds()), nil
}

func platformProcessArgs(pid int) ([]string, error) {
	if pid <= 0 {
		return nil, fmt.Errorf("无效 PID %d", pid)
	}
	script := `$ErrorActionPreference = 'Stop'
$p = Get-CimInstance Win32_Process -Filter "ProcessId=` + strconv.Itoa(pid) + `"
if ($p) { [Console]::Out.Write($p.CommandLine) }`
	out, err := runPowerShellOutput(script, 15*time.Second)
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		return nil, nil
	}
	return splitCommandLine(text), nil
}

func platformTerminateProcess(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("无效 PID %d", pid)
	}
	if !processAlive(pid) {
		return nil
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("打开进程 %d 失败：%v", pid, err)
	}
	defer windows.CloseHandle(h)
	if err := windows.TerminateProcess(h, 1); err != nil {
		return fmt.Errorf("结束进程 %d 失败：%v", pid, err)
	}
	return nil
}

// platformFindNodeProcesses queries Win32_Process through CIM. The query is
// scoped by image name; the exact executable path, `node` subcommand and
// --data-dir are checked in Go so the same matcher is unit-tested.
func platformFindNodeProcesses(nodeExe, dataDir string) ([]serviceProcess, error) {
	name := filepath.Base(nodeExe)
	script := `$ErrorActionPreference = 'Stop'
$items = @(Get-CimInstance Win32_Process -Filter "Name='` + psQuote(name) + `'" | ForEach-Object {
  $started = $null
  try {
    $p = Get-Process -Id $_.ProcessId -ErrorAction Stop
    $started = $p.StartTime.ToUniversalTime().ToString('o')
  } catch {}
  [pscustomobject]@{ pid = [int]$_.ProcessId; commandLine = [string]$_.CommandLine; started = $started }
})
ConvertTo-Json -InputObject $items -Compress -Depth 4`
	out, err := runPowerShellOutput(script, 20*time.Second)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		PID         int    `json:"pid"`
		CommandLine string `json:"commandLine"`
		Started     string `json:"started"`
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		return nil, nil
	}
	if err := json.Unmarshal([]byte(text), &rows); err != nil {
		return nil, fmt.Errorf("解析进程列表失败：%v", err)
	}
	procs := make([]serviceProcess, 0, len(rows))
	for _, row := range rows {
		if row.PID <= 0 || strings.TrimSpace(row.CommandLine) == "" {
			continue
		}
		if !matchesNodeArgs(splitCommandLine(row.CommandLine), nodeExe, dataDir) {
			continue
		}
		var started time.Time
		if row.Started != "" {
			started, _ = time.Parse(time.RFC3339Nano, row.Started)
		}
		procs = append(procs, serviceProcess{PID: row.PID, Started: started, Source: "command-line"})
	}
	return procs, nil
}

func runPowerShellOutput(script string, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-EncodedCommand", encodePowerShell(script))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("PowerShell 超时")
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(string(out))
		}
		if msg != "" {
			return nil, fmt.Errorf("%v: %s", err, msg)
		}
		return nil, err
	}
	return out, nil
}
