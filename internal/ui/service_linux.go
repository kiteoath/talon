//go:build linux

package ui

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// clockTicks is the usual Linux USER_HZ. Go cannot call sysconf without cgo;
// 100 is correct on every mainstream Linux build and only affects the displayed
// start time, never the running/stopped decision.
const clockTicks = 100

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func platformProcessStarted(pid int) (time.Time, error) {
	if pid <= 0 {
		return time.Time{}, fmt.Errorf("无效 PID %d", pid)
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return time.Time{}, err
	}
	text := string(data)
	// The comm field is parenthesised and may contain spaces; skip past the
	// final ')' before splitting the remaining fields.
	end := strings.LastIndexByte(text, ')')
	if end < 0 || end+2 > len(text) {
		return time.Time{}, fmt.Errorf("无法解析 /proc/%d/stat", pid)
	}
	fields := strings.Fields(text[end+2:])
	// fields[0] is state (field 3), so starttime (field 22) is fields[19].
	if len(fields) <= 19 {
		return time.Time{}, fmt.Errorf("/proc/%d/stat 缺少 starttime", pid)
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	boot, err := bootTime()
	if err != nil {
		return time.Time{}, err
	}
	return boot.Add(time.Duration(ticks) * time.Second / clockTicks), nil
}

func bootTime() (time.Time, error) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "btime ") {
			sec, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "btime ")), 10, 64)
			if err != nil {
				return time.Time{}, err
			}
			return time.Unix(sec, 0), nil
		}
	}
	return time.Time{}, fmt.Errorf("/proc/stat 没有 btime")
}

func platformProcessArgs(pid int) ([]string, error) {
	if pid <= 0 {
		return nil, fmt.Errorf("无效 PID %d", pid)
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return nil, err
	}
	text := strings.TrimRight(string(raw), "\x00")
	if text == "" {
		return nil, nil
	}
	return strings.Split(text, "\x00"), nil
}

func platformTerminateProcess(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("无效 PID %d", pid)
	}
	if !processAlive(pid) {
		return nil
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("向进程 %d 发送 SIGTERM 失败：%v", pid, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("强制结束进程 %d 失败：%v", pid, err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("进程 %d 没有退出", pid)
}

func platformFindNodeProcesses(nodeExe, dataDir string) ([]serviceProcess, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var out []serviceProcess
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		if err != nil {
			continue
		}
		parts := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
		if len(parts) < 2 || parts[1] != "node" {
			continue
		}
		if !samePath(parts[0], nodeExe) {
			if link, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil && samePath(link, nodeExe) {
				parts[0] = link
			}
		}
		if !matchesNodeArgs(parts, nodeExe, dataDir) {
			continue
		}
		started, _ := platformProcessStarted(pid)
		out = append(out, serviceProcess{PID: pid, Started: started, Source: "command-line"})
	}
	return out, nil
}
