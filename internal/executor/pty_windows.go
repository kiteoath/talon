//go:build windows

package executor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ptyCols = 120
	ptyRows = 30
)

// PTYSession is a Windows pseudoconsole (ConPTY) session.
//
// Output is read straight from the pseudoconsole's output pipe, so VT escape
// sequences and CRLF pairs reach the caller unchanged. Input is written to the
// input pipe; ConPTY itself echoes it back as part of the output stream.
type PTYSession struct {
	console    windows.Handle
	consoleIn  windows.Handle
	consoleOut windows.Handle
	input      *os.File
	output     *os.File
	process    windows.Handle

	done     chan struct{}
	doneOnce sync.Once

	consoleOnce sync.Once
	closeOnce   sync.Once
	waitOnce    sync.Once
	exitCode    int
	waitErr     error
}

// StartPTY starts command inside a ConPTY pseudoconsole. An empty command
// starts an interactive PowerShell; a non-empty command is run by the same
// PowerShell host shell.exec uses, but without -NonInteractive so prompts and
// wizards work.
func StartPTY(ctx context.Context, p ShellParams) (*PTYSession, error) {
	name, args := ptyCommand(p.Command)
	exe, err := exec.LookPath(name)
	if err != nil {
		return nil, fmt.Errorf("find %s: %w", name, err)
	}
	commandLine := windows.ComposeCommandLine(append([]string{exe}, args...))
	commandUTF16, err := windows.UTF16FromString(commandLine)
	if err != nil {
		return nil, fmt.Errorf("encode command line: %w", err)
	}

	var cwdUTF16 *uint16
	if p.Cwd != "" {
		cwdUTF16, err = windows.UTF16PtrFromString(p.Cwd)
		if err != nil {
			return nil, fmt.Errorf("encode cwd: %w", err)
		}
	}
	envBlock, err := ptyEnvBlock(p.Env)
	if err != nil {
		return nil, err
	}
	var envPtr *uint16
	if len(envBlock) > 0 {
		envPtr = &envBlock[0]
	}

	sa := windows.SecurityAttributes{
		Length:        uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		InheritHandle: 1,
	}
	var inRead, inWrite, outRead, outWrite windows.Handle
	if err := windows.CreatePipe(&inRead, &inWrite, &sa, 0); err != nil {
		return nil, fmt.Errorf("CreatePipe(input): %w", err)
	}
	if err := windows.CreatePipe(&outRead, &outWrite, &sa, 0); err != nil {
		windows.CloseHandle(inRead)
		windows.CloseHandle(inWrite)
		return nil, fmt.Errorf("CreatePipe(output): %w", err)
	}
	// Only the pseudoconsole needs the inherited ends. CreateProcess is called
	// with bInheritHandles=false, but keeping our ends non-inheritable avoids
	// leaking them into unrelated children of this process.
	_ = windows.SetHandleInformation(inWrite, windows.HANDLE_FLAG_INHERIT, 0)
	_ = windows.SetHandleInformation(outRead, windows.HANDLE_FLAG_INHERIT, 0)

	var console windows.Handle
	if err := windows.CreatePseudoConsole(
		windows.Coord{X: ptyCols, Y: ptyRows},
		inRead, outWrite, 0, &console,
	); err != nil {
		windows.CloseHandle(inRead)
		windows.CloseHandle(inWrite)
		windows.CloseHandle(outRead)
		windows.CloseHandle(outWrite)
		return nil, fmt.Errorf("CreatePseudoConsole: %w", err)
	}
	// Keep our copies of the console-facing pipe ends for the lifetime of the
	// session. closeConsole releases them after the child exits, which is also
	// what lets the output reader observe EOF once the console's last frame has
	// been drained.
	fail := func(err error) (*PTYSession, error) {
		windows.ClosePseudoConsole(console)
		windows.CloseHandle(inRead)
		windows.CloseHandle(inWrite)
		windows.CloseHandle(outRead)
		windows.CloseHandle(outWrite)
		return nil, err
	}

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return fail(fmt.Errorf("proc thread attribute list: %w", err))
	}
	defer attrs.Delete()
	// UpdateProcThreadAttribute expects the HPCON value itself, not a pointer
	// to it (an HPCON is an opaque handle). Reinterpret the handle bits through
	// an unsafe.Pointer variable so this stays a single, documented conversion
	// instead of a bare uintptr -> unsafe.Pointer cast that go vet rejects.
	var consoleValue unsafe.Pointer
	*(*uintptr)(unsafe.Pointer(&consoleValue)) = uintptr(console)
	if err := attrs.Update(
		windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE,
		consoleValue,
		unsafe.Sizeof(console),
	); err != nil {
		return fail(fmt.Errorf("set pseudoconsole attribute: %w", err))
	}

	si := &windows.StartupInfoEx{
		StartupInfo: windows.StartupInfo{
			Cb: uint32(unsafe.Sizeof(windows.StartupInfoEx{})),
			// If the host's std handles are redirected (IDE, service, or a
			// node started with output to a file), CreateProcess normally
			// lets the child inherit those instead of attaching it to the
			// pseudoconsole. Explicitly asking for std handles with null
			// values makes ConPTY supply the console handles itself.
			Flags: windows.STARTF_USESTDHANDLES,
		},
		ProcThreadAttributeList: attrs.List(),
	}
	pi := new(windows.ProcessInformation)
	const flags = windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT
	if err := windows.CreateProcess(
		nil, &commandUTF16[0], nil, nil, false, flags,
		envPtr, cwdUTF16, &si.StartupInfo, pi,
	); err != nil {
		return fail(fmt.Errorf("CreateProcess: %w", err))
	}
	windows.CloseHandle(pi.Thread)

	s := &PTYSession{
		console:    console,
		consoleIn:  inRead,
		consoleOut: outWrite,
		input:      os.NewFile(uintptr(inWrite), "conpty-input"),
		output:     os.NewFile(uintptr(outRead), "conpty-output"),
		process:    pi.Process,
		done:       make(chan struct{}),
	}
	// Ask ConPTY for an initial frame. Some conhost versions keep the first VT
	// render (the shell's banner/prompt) queued until they see a resize.
	_ = windows.ResizePseudoConsole(console, windows.Coord{X: ptyCols, Y: ptyRows})
	go func() {
		select {
		case <-ctx.Done():
			// Matches exec.CommandContext: cancellation terminates the child.
			_ = windows.TerminateProcess(pi.Process, 1)
		case <-s.done:
		}
	}()
	return s, nil
}

// ptyCommand builds the PowerShell invocation for an interactive session.
// Unlike shellCommand it omits -NonInteractive and the output-encoding
// prelude; a real console (ConPTY) handles encoding, and prompts must work.
func ptyCommand(command string) (string, []string) {
	// No -NoLogo: an interactive session should show the shell's banner, which
	// is also the first thing a caller expects to see in /exec/{id}/log.
	args := []string{"-NoProfile", "-ExecutionPolicy", "Bypass"}
	if strings.TrimSpace(command) != "" {
		args = append(args, "-Command", command)
	}
	return "powershell.exe", args
}

// ptyEnvBlock merges extra variables over the parent environment and encodes
// the result the way CreateProcess expects (UTF-16, nul-separated, sorted,
// double-nul terminated). A nil/empty override set means "inherit".
func ptyEnvBlock(extra map[string]string) ([]uint16, error) {
	if len(extra) == 0 {
		return nil, nil
	}
	byKey := make(map[string]string)
	for _, entry := range os.Environ() {
		if i := strings.IndexByte(entry, '='); i > 0 {
			byKey[strings.ToUpper(entry[:i])] = entry
		}
	}
	for k, v := range extra {
		byKey[strings.ToUpper(k)] = k + "=" + v
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	block := make([]uint16, 0, 4096)
	for _, k := range keys {
		encoded, err := windows.UTF16FromString(byKey[k])
		if err != nil {
			return nil, fmt.Errorf("encode environment: %w", err)
		}
		block = append(block, encoded...)
	}
	block = append(block, 0)
	return block, nil
}

func (s *PTYSession) Read(p []byte) (int, error)  { return s.output.Read(p) }
func (s *PTYSession) Write(p []byte) (int, error) { return s.input.Write(p) }

// Wait blocks until the child exits, then closes the pseudoconsole so the
// output pipe drains and reaches EOF.
func (s *PTYSession) Wait() (int, error) {
	s.waitOnce.Do(func() {
		event, err := windows.WaitForSingleObject(s.process, windows.INFINITE)
		if err == nil && event != windows.WAIT_OBJECT_0 {
			err = fmt.Errorf("WaitForSingleObject returned %#x", event)
		}
		var code uint32
		if err == nil {
			err = windows.GetExitCodeProcess(s.process, &code)
		}
		s.exitCode = int(code)
		s.waitErr = err
		s.closeConsole()
		s.closeDone()
	})
	return s.exitCode, s.waitErr
}

// Close terminates the child if it is still running and releases every handle.
func (s *PTYSession) Close() error {
	s.closeOnce.Do(func() {
		_ = windows.TerminateProcess(s.process, 1)
		s.closeConsole()
		s.closeDone()
		if s.input != nil {
			_ = s.input.Close()
		}
		if s.output != nil {
			_ = s.output.Close()
		}
		if s.process != 0 {
			windows.CloseHandle(s.process)
		}
	})
	return nil
}

// closeConsole is idempotent because Wait and Close can race. Closing our
// copies of the console-facing pipe ends is what lets the output reader reach
// EOF after the child exits.
func (s *PTYSession) closeConsole() {
	s.consoleOnce.Do(func() {
		if s.console != 0 {
			windows.ClosePseudoConsole(s.console)
		}
		if s.consoleIn != 0 {
			windows.CloseHandle(s.consoleIn)
			s.consoleIn = 0
		}
		if s.consoleOut != 0 {
			windows.CloseHandle(s.consoleOut)
			s.consoleOut = 0
		}
	})
}

func (s *PTYSession) closeDone() {
	s.doneOnce.Do(func() { close(s.done) })
}
