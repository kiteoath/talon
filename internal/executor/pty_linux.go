//go:build linux

package executor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
)

const (
	ptyDefaultCols = 80
	ptyDefaultRows = 24
)

// PTYSession is a real Linux TTY backed by /dev/ptmx through creack/pty.
// Stdin/stdout/stderr all refer to the same slave device, so `tty`, `isatty`
// and `[ -t 0 ]` observe a genuine terminal. Output keeps the kernel's CRLF
// and escape sequences untouched.
type PTYSession struct {
	cmd    *exec.Cmd
	master *os.File
	done   chan struct{}

	waitOnce  sync.Once
	closeOnce sync.Once
	exitCode  int
	waitErr   error
}

// StartPTY starts command on a new pseudo terminal, defaulting to 80x24 until
// an exec.resize frame says otherwise.
func StartPTY(ctx context.Context, p ShellParams) (*PTYSession, error) {
	name, args := ptyCommand(p.Command)
	cmd := exec.Command(name, args...)
	cmd.Dir = p.Cwd
	if len(p.Env) > 0 {
		cmd.Env = mergedEnv(p.Env)
	}

	master, err := pty.StartWithSize(cmd, &pty.Winsize{
		Rows: ptyDefaultRows,
		Cols: ptyDefaultCols,
	})
	if err != nil {
		return nil, fmt.Errorf("start pty: %w", err)
	}
	s := &PTYSession{
		cmd:    cmd,
		master: master,
		done:   make(chan struct{}),
	}

	// Cancellation mirrors exec.CommandContext, but with the task's required
	// shutdown order: SIGHUP first (so the shell can run its traps and let
	// children exit), then SIGKILL after a grace period. All descendants share
	// the child's session/process group because pty.Start sets Setsid.
	go func() {
		select {
		case <-ctx.Done():
			s.hangupAndKill()
		case <-s.done:
		}
	}()
	return s, nil
}

func ptyCommand(command string) (string, []string) {
	if command != "" {
		return shellCommand(command)
	}
	if _, err := exec.LookPath("bash"); err == nil {
		return "bash", []string{"-li"}
	}
	return "/bin/sh", []string{"-i"}
}

func mergedEnv(extra map[string]string) []string {
	byKey := make(map[string]string)
	for _, entry := range os.Environ() {
		if i := strings.IndexByte(entry, '='); i > 0 {
			byKey[entry[:i]] = entry
		}
	}
	for k, v := range extra {
		byKey[k] = k + "=" + v
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, byKey[k])
	}
	return out
}

func (s *PTYSession) Read(p []byte) (int, error)  { return s.master.Read(p) }
func (s *PTYSession) Write(p []byte) (int, error) { return s.master.Write(p) }

// Resize applies an exec.resize frame through TIOCSWINSZ. It is discovered by
// PTYInput.Bind through a small interface, so executor.Run's signature stays
// unchanged.
func (s *PTYSession) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 || cols > 0xffff || rows > 0xffff {
		return fmt.Errorf("invalid pty size %dx%d", cols, rows)
	}
	if s.master == nil {
		return fmt.Errorf("pty session is closed")
	}
	return pty.Setsize(s.master, &pty.Winsize{
		Rows: uint16(rows),
		Cols: uint16(cols),
	})
}

// Wait reaps the child and reports its exit code. It is idempotent because
// shell_pty.go and Close may both call it.
func (s *PTYSession) Wait() (int, error) {
	s.waitOnce.Do(func() {
		err := s.cmd.Wait()
		// A non-zero exit status is normal PTY output (the shell ran and
		// returned a code), not a transport failure. shellExecPTY treats a
		// non-nil waitErr as "could not run", so only report real Wait
		// failures here; the exit code already carries the status.
		if _, ok := err.(*exec.ExitError); ok {
			err = nil
		}
		s.exitCode = processExitCode(s.cmd.ProcessState, err)
		s.waitErr = err
		close(s.done)
	})
	return s.exitCode, s.waitErr
}

// Close sends SIGHUP to the terminal's process group, gives it a short grace
// period, then escalates to SIGKILL. Wait is always called afterwards so the
// child is reaped and no zombie is left behind.
func (s *PTYSession) Close() error {
	s.closeOnce.Do(func() {
		select {
		case <-s.done:
		default:
			s.hangupAndKill()
			// Ensure reaping even if the caller's Wait has not been reached.
			_, _ = s.Wait()
		}
		if s.master != nil {
			_ = s.master.Close()
		}
	})
	return nil
}

func (s *PTYSession) hangupAndKill() {
	if s.cmd == nil || s.cmd.Process == nil {
		return
	}
	pid := s.cmd.Process.Pid
	// Negative pid targets the whole process group (the child is a session and
	// process-group leader thanks to pty.Start's Setsid). Signal the child
	// directly as well in case the group kill is unavailable.
	_ = syscall.Kill(-pid, syscall.SIGHUP)
	_ = s.cmd.Process.Signal(syscall.SIGHUP)
	select {
	case <-s.done:
		return
	case <-time.After(2 * time.Second):
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = s.cmd.Process.Kill()
}
