//go:build !windows

package executor

import (
	"errors"
	"os"
	"os/exec"
	"sync"
	"syscall"
)

// 非 Windows 平台用独立进程组近似 Job Object：kill 时向 -pid 发信号，
// 能带走整组；node 自己被强杀时没有内核级兜底（Linux 属于二期）。
type platformProc struct {
	mu     sync.Mutex
	pid    int
	closed bool
}

func prepareProcessCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func attachProcessToPlatform(cmd *exec.Cmd) (*platformProc, error) {
	return &platformProc{pid: cmd.Process.Pid}, nil
}

func (p *platformProc) terminate(signal string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("process already exited")
	}
	sig := syscall.SIGTERM
	if signal == "KILL" {
		sig = syscall.SIGKILL
	}
	return syscall.Kill(-p.pid, sig)
}

func (p *platformProc) release() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
}

func processExitCode(state *os.ProcessState, err error) int {
	if state == nil {
		if err != nil {
			return 1
		}
		return 0
	}
	if code := state.ExitCode(); code >= 0 {
		return code
	}
	if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return 1
}
