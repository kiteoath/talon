//go:build windows

package executor

import (
	"errors"
	"os"
	"os/exec"
	"unsafe"

	"golang.org/x/sys/windows"
)

// processTree 用 Windows Job Object 管理一棵非 PTY 命令的进程树。
//
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE 是最后一道保险：即使 shellExec 的
// kill 没来得及执行，只要句柄被关闭，Job 里的所有进程也会被内核终止。
// 与 process.start 使用的 platformProc 相互独立，避免共享句柄生命周期。
type processTree struct {
	job  windows.Handle
	proc *os.Process
}

func newProcessTree() (*processTree, error) {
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
	return &processTree{job: job}, nil
}

// prepare 在 Windows 上不需要额外设置：CreateProcess 之后把进程挂进 Job
// 即可，子进程创建时会自动继承 Job 归属。
func (t *processTree) prepare(cmd *exec.Cmd) {
	_ = cmd
}

// attach 在 Start 之后调用。AssignProcessToJobObject 要的是进程句柄，不是
// PID；OpenProcess 拿到的句柄在赋值后即可关闭，Job 自己持有引用。
func (t *processTree) attach(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return errors.New("process tree: process is not started")
	}
	// 保留直接子进程句柄作为最小兜底：如果 AssignProcessToJobObject 失败
	// （例如进程已退出，或宿主本身被不允许 breakaway 的 Job 包住），超时
	// 时至少还能像旧实现一样杀掉直接子进程，而不是让 Wait 永久挂住。
	t.proc = cmd.Process
	process, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false,
		uint32(cmd.Process.Pid),
	)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	return windows.AssignProcessToJobObject(t.job, process)
}

func (t *processTree) kill() {
	if t.job != 0 {
		_ = windows.TerminateJobObject(t.job, 1)
	}
	// Job 未成功挂上时的兜底；挂上时直接子进程已被 TerminateJobObject
	// 终止，这里的 Kill 只会返回 already finished，无副作用。
	if t.proc != nil {
		_ = t.proc.Kill()
	}
}

func (t *processTree) close() {
	if t.job != 0 {
		_ = windows.CloseHandle(t.job)
		t.job = 0
	}
}
