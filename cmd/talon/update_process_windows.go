//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"talon/internal/executor"
)

func waitForProcessExit(pid int, timeout time.Duration) bool {
	if pid <= 0 {
		return true
	}
	const synchronize = 0x00100000
	h, err := syscall.OpenProcess(synchronize, false, uint32(pid))
	if err != nil {
		// The process is already gone (or cannot be opened; in either case
		// there is nothing useful to wait for).
		return true
	}
	defer syscall.CloseHandle(h)
	ms := uint32(timeout / time.Millisecond)
	if ms == 0 {
		ms = 1
	}
	event, err := syscall.WaitForSingleObject(h, ms)
	if err != nil {
		return false
	}
	return event == 0 // WAIT_OBJECT_0
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	const synchronize = 0x00100000
	h, err := syscall.OpenProcess(synchronize, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	event, err := syscall.WaitForSingleObject(h, 0)
	return err == nil && event == 258 // WAIT_TIMEOUT
}

func listInstallProcesses(installDir string) ([]installProcess, error) {
	script := `
$ProgressPreference = 'SilentlyContinue'
$install = '` + psSingleQuote(filepath.Clean(installDir)) + `'
$items = @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object {
  $exe = $_.ExecutablePath
  $cmd = $_.CommandLine
  $isInstallExe = $false
  if ($exe) {
    $parent = [System.IO.Path]::GetDirectoryName($exe)
    $isInstallExe = $parent -and [string]::Equals($parent, $install, [System.StringComparison]::OrdinalIgnoreCase) -and (@('talon.exe','talond.exe','talon-ui.exe') -contains $_.Name.ToLowerInvariant())
  }
  $isWrapper = ($_.Name -and ($_.Name -ieq 'powershell.exe' -or $_.Name -ieq 'pwsh.exe') -and $cmd -and ($cmd -match 'run-(node|hub)\.ps1') -and ($cmd.IndexOf($install, [System.StringComparison]::OrdinalIgnoreCase) -ge 0))
  $isInstallExe -or $isWrapper
} | Select-Object ProcessId,Name,ExecutablePath,CommandLine)
ConvertTo-Json -InputObject $items -Compress
`
	cmd := exec.Command("powershell.exe",
		"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-EncodedCommand", encodePS(script))
	out, err := cmd.Output()
	if err != nil {
		stderr := ""
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = strings.TrimSpace(string(ee.Stderr))
		}
		return nil, fmt.Errorf("枚举 Talon 进程失败：%v: %s", err, stderr)
	}
	text := strings.TrimSpace(string(out))
	if text == "" || text == "null" || text == "[]" {
		return nil, nil
	}
	var raw []struct {
		ProcessID      int    `json:"ProcessId"`
		Name           string `json:"Name"`
		ExecutablePath string `json:"ExecutablePath"`
		CommandLine    string `json:"CommandLine"`
	}
	if err := json.Unmarshal([]byte(text), &raw); err != nil {
		return nil, fmt.Errorf("解析进程列表失败：%v: %s", err, text)
	}
	self := os.Getpid()
	var outProcs []installProcess
	for _, item := range raw {
		if item.ProcessID <= 0 || item.ProcessID == self {
			continue
		}
		proc := installProcess{
			PID:         item.ProcessID,
			Name:        item.Name,
			Executable:  item.ExecutablePath,
			CommandLine: item.CommandLine,
		}
		lowerName := strings.ToLower(item.Name)
		if lowerName == "powershell.exe" || lowerName == "pwsh.exe" {
			proc.Wrapper = true
			proc.Role = detectTalonRole(item.CommandLine)
		} else {
			proc.Role = detectTalonRole(item.CommandLine)
		}
		outProcs = append(outProcs, proc)
	}
	sort.Slice(outProcs, func(i, j int) bool { return outProcs[i].PID < outProcs[j].PID })
	return outProcs, nil
}

func stopRuntime(installDir, dataDir string, parentPID int) (runtimeState, error) {
	procs, err := listInstallProcesses(installDir)
	if err != nil {
		return runtimeState{}, err
	}
	state := runtimeState{}
	for _, proc := range procs {
		if proc.PID == parentPID {
			continue
		}
		if proc.Wrapper && state.WrapperRole == "" {
			state.WrapperRole = proc.Role
		}
		state.Roles = appendRole(state.Roles, proc.Role)
		if proc.Role == "hub" && state.HubPort == "" {
			state.HubPort = hubPortFromCommandLine(proc.CommandLine)
		}
	}
	if state.WrapperRole != "" {
		state.Roles = appendRole(state.Roles, state.WrapperRole)
	}
	if len(state.Roles) == 0 {
		state.Roles = []string{"node"}
	}

	// Stop wrappers before their child nodes. A wrapper loops and would
	// otherwise relaunch the old binary while it is being replaced.
	sort.SliceStable(procs, func(i, j int) bool {
		if procs[i].Wrapper != procs[j].Wrapper {
			return procs[i].Wrapper
		}
		return procs[i].PID > procs[j].PID
	})
	var killErr error
	for _, proc := range procs {
		if proc.PID == parentPID || proc.PID == os.Getpid() {
			continue
		}
		if p, err := os.FindProcess(proc.PID); err == nil {
			_ = p.Kill()
		}
		if !waitForProcessExit(proc.PID, 5*time.Second) && processAlive(proc.PID) {
			killErr = fmt.Errorf("进程 %d 没有退出", proc.PID)
		}
	}
	time.Sleep(500 * time.Millisecond)
	return state, killErr
}

func startRuntime(state runtimeState, installDir, dataDir string) error {
	if state.WrapperRole != "" {
		scriptName := "run-" + state.WrapperRole + ".ps1"
		script := filepath.Join(installDir, scriptName)
		if fileExists(script) {
			_, err := executor.StartDetached("powershell.exe", []string{
				"-NoLogo", "-NoProfile", "-NonInteractive",
				"-ExecutionPolicy", "Bypass", "-WindowStyle", "Hidden",
				"-File", script,
			}, installDir, withoutRestartWaitEnv(os.Environ()))
			if err != nil {
				return fmt.Errorf("启动 %s 失败：%v", scriptName, err)
			}
			return nil
		}
	}

	exe := filepath.Join(installDir, "talond.exe")
	if !fileExists(exe) {
		exe = filepath.Join(installDir, "talon.exe")
	}
	if !fileExists(exe) {
		return fmt.Errorf("找不到新版本的 talon 可执行文件：%s", installDir)
	}
	roles := state.Roles
	if len(roles) == 0 {
		roles = []string{"node"}
	}
	for _, role := range roles {
		args := []string{role, "--data-dir", dataDir}
		if role == "hub" && state.HubPort != "" {
			args = append(args, "--port", state.HubPort)
		}
		if _, err := executor.StartDetached(exe, args, installDir, withoutRestartWaitEnv(os.Environ())); err != nil {
			return fmt.Errorf("启动 %s 失败：%v", role, err)
		}
	}
	return nil
}
