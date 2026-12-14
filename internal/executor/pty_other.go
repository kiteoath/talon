//go:build !windows && !linux

package executor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
)

// PTYSession is a best-effort interactive session for non-Windows builds.
//
// A real TTY is not allocated: stdin and stdout are plain pipes connected to
// the shell. Interactive command prompts that only check isatty may behave
// differently from a terminal, but line-oriented REPLs and input forwarding
// work. Windows is the platform that requires a real ConPTY.
type PTYSession struct {
	cmd    *exec.Cmd
	input  *os.File
	output *os.File

	waitOnce  sync.Once
	closeOnce sync.Once
	exitCode  int
	waitErr   error
}

// StartPTY starts command with pipes standing in for the terminal.
func StartPTY(ctx context.Context, p ShellParams) (*PTYSession, error) {
	name, args := ptyCommand(p.Command)
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = p.Cwd
	if len(p.Env) > 0 {
		cmd.Env = mergedEnv(p.Env)
	}

	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = outW

	if err := cmd.Start(); err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		return nil, err
	}
	// Only the child keeps the console-facing ends after Start.
	_ = inR.Close()
	_ = outW.Close()

	return &PTYSession{cmd: cmd, input: inW, output: outR}, nil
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

func (s *PTYSession) Read(p []byte) (int, error)  { return s.output.Read(p) }
func (s *PTYSession) Write(p []byte) (int, error) { return s.input.Write(p) }

// Wait reaps the child and returns its exit code.
func (s *PTYSession) Wait() (int, error) {
	s.waitOnce.Do(func() {
		err := s.cmd.Wait()
		if err == nil {
			s.exitCode = 0
			return
		}
		s.waitErr = err
		if ee, ok := err.(*exec.ExitError); ok {
			s.exitCode = ee.ExitCode()
		} else {
			s.exitCode = 1
		}
	})
	return s.exitCode, s.waitErr
}

// Close kills a still-running child and releases the pipes.
func (s *PTYSession) Close() error {
	s.closeOnce.Do(func() {
		if s.cmd.Process != nil && s.cmd.ProcessState == nil {
			_ = s.cmd.Process.Kill()
		}
		_ = s.input.Close()
		_ = s.output.Close()
	})
	return nil
}
