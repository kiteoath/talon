//go:build windows

package executor

import (
	"errors"
	"os"
	"os/exec"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 每个后台进程一个 Job Object。KILL_ON_JOB_CLOSE 在内核里兜底：
// node 正常退出、崩溃或被强杀时，进程退出会关闭所有句柄，job 随之关闭，
// 整棵进程树被内核杀掉，不依赖 node 执行任何清理代码。
type platformProc struct {
	mu     sync.Mutex
	job    windows.Handle
	proc   *os.Process
	closed bool
}

func prepareProcessCommand(cmd *exec.Cmd) {
	// 子进程通过 CreateProcess 正常创建；Job Object 在 Start 之后立即挂上。
	// 与 shell.exec 一样不创建可见控制台窗口（talond.exe 是 GUI 子系统，
	// 没有可继承的控制台）。
	hideConsoleWindow(cmd)
}

func attachProcessToPlatform(cmd *exec.Cmd) (*platformProc, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}

	process, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false,
		uint32(cmd.Process.Pid),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	defer windows.CloseHandle(process)

	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	return &platformProc{job: job, proc: cmd.Process}, nil
}

func (p *platformProc) terminate(signal string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("process already exited")
	}
	// Windows 没有可移植的 SIGTERM；TERM 与 KILL 都终止 job 里的整棵树，
	// 用不同的退出码把调用方选择的语义保留在 exit_code 里。
	code := uint32(137) // 128 + SIGKILL
	if signal == "TERM" {
		code = 143 // 128 + SIGTERM
	}
	if p.job != 0 {
		return windows.TerminateJobObject(p.job, code)
	}
	return p.proc.Kill()
}

func (p *platformProc) release() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	if p.job != 0 {
		// KILL_ON_JOB_CLOSE：关掉最后一个句柄时，残留的后代也会被杀掉。
		_ = windows.CloseHandle(p.job)
		p.job = 0
	}
}

func processExitCode(state *os.ProcessState, err error) int {
	if state == nil {
		if err != nil {
			return 1
		}
		return 0
	}
	return state.ExitCode()
}
