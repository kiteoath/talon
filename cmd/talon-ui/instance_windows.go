//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// Instance object names. The prefix is part of the launcher contract and must
// not change; role and data dir are hashed into the suffix so a node window and
// a hub window can be open at the same time.
const instancePrefix = `Global\TalonUI`

type instanceNames struct {
	mutex string
	event string
}

type instanceLock struct {
	mutex     windows.Handle
	event     windows.Handle
	eventName string
}

func instanceObjectNames(dataDir, role string) instanceNames {
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		abs = dataDir
	}
	key := strings.ToLower(filepath.Clean(abs))
	if role == "" {
		role = "node"
	}
	sum := sha256.Sum256([]byte(role + "\x00" + key))
	suffix := role + "." + hex.EncodeToString(sum[:8])
	return instanceNames{
		mutex: instancePrefix + `.Mutex.` + suffix,
		event: instancePrefix + `.Activate.` + suffix,
	}
}

// acquireSingleInstance creates the named mutex. When it already exists the
// returned lock has already=true and only carries the activation event name;
// the caller signals it and exits 0.
func acquireSingleInstance(dataDir, role string) (lock *instanceLock, already bool, err error) {
	names := instanceObjectNames(dataDir, role)
	mutexName := windows.StringToUTF16Ptr(names.mutex)

	h, err := windows.CreateMutex(nil, false, mutexName)
	if err != nil {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return &instanceLock{eventName: names.event}, true, nil
		}
		return nil, false, fmt.Errorf("create mutex %s: %w", names.mutex, err)
	}

	lock = &instanceLock{mutex: h, eventName: names.event}
	event, eventErr := windows.CreateEvent(nil, 0, 0, windows.StringToUTF16Ptr(names.event))
	if eventErr != nil && !errors.Is(eventErr, windows.ERROR_ALREADY_EXISTS) {
		// Single instance still works without activation; keep the mutex.
		fmt.Fprintf(os.Stderr, "talon-ui: create activation event: %v\n", eventErr)
		return lock, false, nil
	}
	lock.event = event
	return lock, false, nil
}

// signal wakes the first instance. A second process may start between the
// first process's CreateMutex and CreateEvent, so opening the event is retried
// briefly instead of silently losing the activation.
func (l *instanceLock) signal() error {
	if l == nil {
		return errors.New("no instance lock")
	}
	if l.event == 0 && l.eventName != "" {
		deadline := time.Now().Add(2 * time.Second)
		for {
			h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, windows.StringToUTF16Ptr(l.eventName))
			if err == nil {
				l.event = h
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("open activation event: %w", err)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	if l.event == 0 {
		return errors.New("activation event is unavailable")
	}
	if err := windows.SetEvent(l.event); err != nil {
		return fmt.Errorf("set activation event: %w", err)
	}
	return nil
}

// watch blocks until a second instance signals, then calls activate. It loops
// so every subsequent launch also raises the existing window.
func (l *instanceLock) watch(activate func()) {
	if l == nil {
		return
	}
	event := l.event
	if event == 0 {
		return
	}
	for {
		ev, err := windows.WaitForSingleObject(event, windows.INFINITE)
		if err != nil || ev != windows.WAIT_OBJECT_0 {
			return
		}
		if activate != nil {
			activate()
		}
	}
}

func (l *instanceLock) release() {
	if l == nil {
		return
	}
	if l.event != 0 {
		_ = windows.CloseHandle(l.event)
		l.event = 0
	}
	if l.mutex != 0 {
		_ = windows.CloseHandle(l.mutex)
		l.mutex = 0
	}
}

var (
	user32                  = windows.NewLazySystemDLL("user32.dll")
	procShowWindow          = user32.NewProc("ShowWindow")
	procBringWindowToTop    = user32.NewProc("BringWindowToTop")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")

	focusSelf     uint32
	focusTarget   windows.HWND
	focusCallback = syscall.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
		var pid uint32
		if _, err := windows.GetWindowThreadProcessId(hwnd, &pid); err != nil || pid != focusSelf {
			return 1
		}
		if windows.IsWindowVisible(hwnd) {
			focusTarget = hwnd
		}
		return 1
	})
)

// focusWindow raises this process's visible top-level window. Wails exposes
// show/unminimise but no focus call, so the final foreground step is Win32.
// It is called only from the single instance watcher, one activation at a time.
func focusWindow() {
	focusSelf = uint32(os.Getpid())
	focusTarget = 0
	_ = windows.EnumWindows(focusCallback, nil)
	if focusTarget == 0 {
		return
	}
	const swRestore = 9
	_, _, _ = procShowWindow.Call(uintptr(focusTarget), swRestore)
	_, _, _ = procBringWindowToTop.Call(uintptr(focusTarget))
	_, _, _ = procSetForegroundWindow.Call(uintptr(focusTarget))
}
