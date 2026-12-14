//go:build windows

package executor

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	detachHelperEnv   = "TALON_DETACH_TEST_HELPER"
	detachPIDFileEnv  = "TALON_DETACH_TEST_PIDFILE"
	detachGoFileEnv   = "TALON_DETACH_TEST_GOFILE"
	detachGoFileValue = "1"
)

// TestDetachHelperProcess is only executed as a child with detachHelperEnv
// set. It waits until the parent has assigned it to a kill-on-close job, then
// starts a detached grandchild and writes the grandchild PID to a file.
func TestDetachHelperProcess(t *testing.T) {
	if os.Getenv(detachHelperEnv) != detachGoFileValue {
		t.Skip("detach helper is started by TestStartDetachedSurvivesParentExit")
	}
	goFile := os.Getenv(detachGoFileEnv)
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat(goFile); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", goFile)
		}
		time.Sleep(50 * time.Millisecond)
	}

	cmdPath, err := exec.LookPath("cmd.exe")
	if err != nil {
		t.Fatalf("cmd.exe: %v", err)
	}
	pid, err := StartDetached(cmdPath,
		[]string{"/c", "ping", "-n", "30", "127.0.0.1", ">", "nul"},
		os.Getenv("TEMP"), nil)
	if err != nil {
		t.Fatalf("StartDetached: %v", err)
	}
	if pid <= 0 {
		t.Fatalf("StartDetached returned invalid pid %d", pid)
	}
	if err := os.WriteFile(os.Getenv(detachPIDFileEnv), []byte(strconv.Itoa(pid)), 0o600); err != nil {
		t.Fatalf("write pid file: %v", err)
	}
}

func TestStartDetachedSurvivesParentExit(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	goFile := filepath.Join(dir, "go")
	helper := exec.Command(os.Args[0], "-test.run=^TestDetachHelperProcess$")
	helper.Env = append(os.Environ(),
		detachHelperEnv+"="+detachGoFileValue,
		detachPIDFileEnv+"="+pidFile,
		detachGoFileEnv+"="+goFile,
	)
	helper.Stdout = os.Stdout
	helper.Stderr = os.Stderr
	if err := helper.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}

	// Put the helper into a kill-on-close job that allows breakaway. Closing
	// the job after the helper exits is exactly what processTree does; the
	// detached grandchild must have escaped it.
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		_ = helper.Process.Kill()
		t.Fatalf("CreateJobObject: %v", err)
	}
	defer windows.CloseHandle(job)
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE |
		windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = helper.Process.Kill()
		t.Fatalf("SetInformationJobObject: %v", err)
	}
	process, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false,
		uint32(helper.Process.Pid),
	)
	if err != nil {
		_ = helper.Process.Kill()
		t.Fatalf("OpenProcess(helper): %v", err)
	}
	assignErr := windows.AssignProcessToJobObject(job, process)
	_ = windows.CloseHandle(process)
	if assignErr != nil {
		_ = helper.Process.Kill()
		t.Fatalf("AssignProcessToJobObject: %v", assignErr)
	}

	if err := os.WriteFile(goFile, []byte("go"), 0o600); err != nil {
		_ = helper.Process.Kill()
		t.Fatalf("write go file: %v", err)
	}
	if err := helper.Wait(); err != nil {
		t.Fatalf("helper exited with error: %v", err)
	}

	// The helper is gone. Closing the job handle kills every process still in
	// the job; a non-detached grandchild would disappear here too.
	if err := windows.CloseHandle(job); err != nil {
		t.Fatalf("CloseHandle(job): %v", err)
	}
	job = 0

	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("read grandchild pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid grandchild pid %q: %v", raw, err)
	}
	t.Cleanup(func() {
		_ = exec.Command("taskkill.exe", "/PID", strconv.Itoa(pid), "/T", "/F").Run()
	})

	if !windowsProcessAlive(t, pid) {
		t.Fatalf("detached grandchild %d died with the parent", pid)
	}
}

func windowsProcessAlive(t *testing.T, pid int) bool {
	t.Helper()
	const synchronize = 0x00100000
	h, err := syscall.OpenProcess(synchronize, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	event, err := syscall.WaitForSingleObject(h, 0)
	if err != nil {
		return false
	}
	return event == 258 // WAIT_TIMEOUT: still running
}
