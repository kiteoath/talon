//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"talon/internal/executor"
)

func waitForProcessExit(pid int, timeout time.Duration) bool {
	if pid <= 0 {
		return true
	}
	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Kill(pid, 0)
		if err == syscall.ESRCH {
			return true
		}
		if err != nil && err != syscall.EPERM {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

func listInstallProcesses(installDir string) ([]installProcess, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	installDir = filepath.Clean(installDir)
	self := os.Getpid()
	var out []installProcess
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 || pid == self {
			continue
		}
		exePath, err := os.Readlink(filepath.Join("/proc", entry.Name(), "exe"))
		if err != nil {
			continue
		}
		exePath = strings.TrimSuffix(exePath, " (deleted)")
		base := filepath.Base(exePath)
		if base != "talon" && base != "talond" && base != "talon-ui" {
			continue
		}
		if filepath.Clean(filepath.Dir(exePath)) != installDir {
			continue
		}
		raw, _ := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		commandLine := strings.TrimSpace(strings.ReplaceAll(string(raw), "\x00", " "))
		out = append(out, installProcess{
			PID:         pid,
			Name:        base,
			Executable:  exePath,
			CommandLine: commandLine,
			Role:        detectTalonRole(commandLine),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PID < out[j].PID })
	return out, nil
}

func activeTalonServices() []string {
	var services []string
	for _, name := range []string{"talon-node", "talon-hub"} {
		if exec.Command("systemctl", "is-active", "--quiet", name).Run() == nil {
			services = append(services, name)
		}
	}
	return services
}

func commandOutput(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

func stopRuntime(installDir, dataDir string, parentPID int) (runtimeState, error) {
	procs, err := listInstallProcesses(installDir)
	if err != nil {
		return runtimeState{}, err
	}
	state := runtimeState{Services: activeTalonServices()}
	for _, service := range state.Services {
		if strings.HasSuffix(service, "-hub") {
			state.Roles = appendRole(state.Roles, "hub")
		} else {
			state.Roles = appendRole(state.Roles, "node")
		}
	}
	for _, proc := range procs {
		state.Roles = appendRole(state.Roles, proc.Role)
		if proc.Role == "hub" && state.HubPort == "" {
			state.HubPort = hubPortFromCommandLine(proc.CommandLine)
		}
	}
	if len(state.Roles) == 0 {
		state.Roles = []string{"node"}
	}

	// Stop systemd first: Restart=always would race the replacement if the
	// service were left running with only its child killed.
	for _, service := range state.Services {
		if out, err := commandOutput("systemctl", "stop", service); err != nil {
			return state, fmt.Errorf("systemctl stop %s: %v: %s", service, err, strings.TrimSpace(string(out)))
		}
	}
	time.Sleep(700 * time.Millisecond)
	for _, proc := range procs {
		if proc.PID == parentPID || proc.PID == os.Getpid() {
			continue
		}
		_ = syscall.Kill(proc.PID, syscall.SIGTERM)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		alive := false
		for _, proc := range procs {
			if proc.PID == parentPID || proc.PID == os.Getpid() {
				continue
			}
			if processAlive(proc.PID) {
				alive = true
				break
			}
		}
		if !alive {
			return state, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	var killErr error
	for _, proc := range procs {
		if proc.PID == parentPID || proc.PID == os.Getpid() {
			continue
		}
		if processAlive(proc.PID) {
			if err := syscall.Kill(proc.PID, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
				killErr = fmt.Errorf("强制结束进程 %d 失败：%v", proc.PID, err)
			}
		}
	}
	time.Sleep(300 * time.Millisecond)
	return state, killErr
}

func startRuntime(state runtimeState, installDir, dataDir string) error {
	if len(state.Services) > 0 {
		for _, service := range state.Services {
			if out, err := commandOutput("systemctl", "start", service); err != nil {
				return fmt.Errorf("systemctl start %s: %v: %s", service, err, strings.TrimSpace(string(out)))
			}
		}
		return nil
	}
	exe := filepath.Join(installDir, "talon")
	if !fileExists(exe) {
		return fmt.Errorf("找不到新版本的 talon：%s", exe)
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
