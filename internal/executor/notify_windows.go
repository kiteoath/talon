//go:build windows

package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// notifyUnavailable is the contract's terminal error: no bubble/tray, no
// message service. The error string is written verbatim into the executor's
// {"error":"..."} envelope, so it must stay exactly this value.
var notifyUnavailable = errors.New("NOTIFY_UNAVAILABLE")

var (
	notifyUser32   = syscall.NewLazyDLL("user32.dll")
	notifyShell32  = syscall.NewLazyDLL("shell32.dll")
	notifyKernel32 = syscall.NewLazyDLL("kernel32.dll")

	procNotifyCreateWindowExW  = notifyUser32.NewProc("CreateWindowExW")
	procNotifyDestroyWindow    = notifyUser32.NewProc("DestroyWindow")
	procNotifyLoadIconW        = notifyUser32.NewProc("LoadIconW")
	procNotifyGetMessageW      = notifyUser32.NewProc("GetMessageW")
	procNotifyTranslateMessage = notifyUser32.NewProc("TranslateMessage")
	procNotifyDispatchMessageW = notifyUser32.NewProc("DispatchMessageW")
	procNotifyPostMessageW     = notifyUser32.NewProc("PostMessageW")
	procNotifyShellNotifyIconW = notifyShell32.NewProc("Shell_NotifyIconW")
	procNotifyGetModuleHandleW = notifyKernel32.NewProc("GetModuleHandleW")
	procNotifyProcessSessionID = notifyKernel32.NewProc("ProcessIdToSessionId")
)

const (
	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifIcon = 0x00000002
	nifTip  = 0x00000004
	nifInfo = 0x00000010

	niiInfo    = 0x00000001
	niiNoSound = 0x00000010

	idiInformation = 32516

	wsPopup = 0x80000000
	wmClose = 0x0010

	createNoWindow = 0x08000000
)

// notifyIconData mirrors NOTIFYICONDATAW. Go's field layout matches the Win32
// struct on both 386 and amd64: HWND/HICON are pointer-sized and each is
// preceded by an odd number of DWORDs (forcing the same padding the C compiler
// inserts). cbSize is checked below before the first call.
type notifyIconData struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uTimeoutOrVer    uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         [16]byte
	hBalloonIcon     uintptr
}

type notifyPoint struct {
	x int32
	y int32
}

type notifyMsg struct {
	hwnd     uintptr
	message  uint32
	wParam   uintptr
	lParam   uintptr
	time     uint32
	pt       notifyPoint
	lPrivate uint32
}

type notifyWindowResult struct {
	ok  bool
	err error
}

// notifyUIID hands every concurrent bubble a unique shell icon id. Sharing one
// id would make a second notification overwrite the first window's tray entry.
var notifyUIID atomic.Uint32

// notify is the Windows implementation of the capability.
//
// Channels are tried in the order the task requires short of WinRT toast:
// Shell_NotifyIcon balloon first, then the Terminal Services message service.
// WinRT is intentionally not used here: an unpackaged process has no registered
// AppUserModelID (and this task forbids writing system state or adding a Start
// Menu shortcut just to create one), so a raw Windows.UI.Notifications toast
// would either fail activation or be silently dropped. The balloon path is the
// documented desktop-app notification channel and needs no registration.
func notify(raw json.RawMessage) (any, error) {
	start := time.Now()
	req, err := parseNotifyParams(raw)
	if err != nil {
		return nil, err
	}

	bubbleErr := showTrayBubble(req)
	if bubbleErr == nil {
		log.Printf("notify: sent via bubble")
		return notifyResult{OK: true, Method: "bubble", DurationMS: time.Since(start).Milliseconds()}, nil
	}

	msgErr := showMessageBox(req)
	if msgErr == nil {
		log.Printf("notify: sent via msg")
		return notifyResult{OK: true, Method: "msg", DurationMS: time.Since(start).Milliseconds()}, nil
	}

	// Do not include title/body in any log line: notification content must not
	// leak into the node log. Only channel-level failure reasons are recorded.
	log.Printf("notify: no usable channel (bubble: %v; msg: %v)", bubbleErr, msgErr)
	return nil, notifyUnavailable
}

// showTrayBubble creates a hidden window on a dedicated OS thread, adds a tray
// icon, and asks the shell to display an info balloon. It returns as soon as
// the shell accepts both calls; a timer later posts WM_CLOSE so the window
// thread removes the icon and exits. The caller therefore never waits for the
// balloon to disappear.
func showTrayBubble(req notifyRequest) error {
	if unsafe.Sizeof(notifyIconData{}) != 976 && unsafe.Sizeof(uintptr(0)) == 8 {
		return fmt.Errorf("unexpected NOTIFYICONDATAW layout: %d bytes", unsafe.Sizeof(notifyIconData{}))
	}
	if unsafe.Sizeof(notifyIconData{}) != 956 && unsafe.Sizeof(uintptr(0)) == 4 {
		return fmt.Errorf("unexpected NOTIFYICONDATAW layout: %d bytes", unsafe.Sizeof(notifyIconData{}))
	}

	ready := make(chan notifyWindowResult, 1)
	go notifyBubbleThread(req, ready)

	select {
	case res := <-ready:
		return res.err
	case <-time.After(2 * time.Second):
		// Shell calls are normally instant. A hung call must not make the
		// executor look successful; two seconds also leaves room for the msg.exe
		// fallback inside the contract's five-second ceiling.
		return errors.New("Shell_NotifyIcon timed out")
	}
}

func notifyBubbleThread(req notifyRequest, ready chan<- notifyWindowResult) {
	// The window is thread-affine: create, message loop, and DestroyWindow must
	// all happen on this same OS thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hwnd, err := createNotifyWindow()
	if err != nil {
		ready <- notifyWindowResult{err: err}
		return
	}

	icon, _, _ := procNotifyLoadIconW.Call(0, idiInformation)
	if icon == 0 {
		icon, _, _ = procNotifyLoadIconW.Call(0, 32512) // IDI_APPLICATION
	}

	uid := notifyUIID.Add(1)
	nid := notifyIconData{
		cbSize: uint32(unsafe.Sizeof(notifyIconData{})),
		hWnd:   hwnd,
		uID:    uid,
		uFlags: nifTip,
		hIcon:  icon,
	}
	if icon != 0 {
		nid.uFlags |= nifIcon
	}
	copyUTF16(nid.szTip[:], "Talon")

	r, _, callErr := procNotifyShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	if r == 0 {
		destroyNotifyWindow(hwnd)
		ready <- notifyWindowResult{err: fmt.Errorf("Shell_NotifyIcon(NIM_ADD): %v", callErr)}
		return
	}

	nid.uFlags = nifInfo
	nid.dwInfoFlags = niiInfo
	if !req.Sound {
		nid.dwInfoFlags |= niiNoSound
	}
	nid.uTimeoutOrVer = notifyDisplayMS(req.Duration)
	copyUTF16(nid.szInfo[:], req.Body)
	copyUTF16(nid.szInfoTitle[:], req.Title)

	r, _, callErr = procNotifyShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
	if r == 0 {
		_, _, _ = procNotifyShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
		destroyNotifyWindow(hwnd)
		ready <- notifyWindowResult{err: fmt.Errorf("Shell_NotifyIcon(NIM_MODIFY): %v", callErr)}
		return
	}

	ready <- notifyWindowResult{ok: true}

	// Keep the window alive long enough for the shell to own the balloon, then
	// ask this thread to tear everything down. PostMessage is safe cross-thread;
	// DestroyWindow is not, so the message loop performs the destroy.
	life := time.Duration(notifyDisplayMS(req.Duration)+2000) * time.Millisecond
	time.AfterFunc(life, func() {
		_, _, _ = procNotifyPostMessageW.Call(hwnd, wmClose, 0, 0)
	})

	var msg notifyMsg
	for {
		r, _, _ := procNotifyGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 || msg.message == wmClose {
			break
		}
		_, _, _ = procNotifyTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procNotifyDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	_, _, _ = procNotifyShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	destroyNotifyWindow(hwnd)
}

func createNotifyWindow() (uintptr, error) {
	className, err := syscall.UTF16PtrFromString("STATIC")
	if err != nil {
		return 0, err
	}
	windowName, err := syscall.UTF16PtrFromString("")
	if err != nil {
		return 0, err
	}
	hInstance, _, _ := procNotifyGetModuleHandleW.Call(0)
	hwnd, _, callErr := procNotifyCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(windowName)),
		wsPopup,
		0, 0, 0, 0,
		0, 0,
		hInstance,
		0,
	)
	if hwnd == 0 {
		return 0, fmt.Errorf("CreateWindowExW: %v", callErr)
	}
	return hwnd, nil
}

func destroyNotifyWindow(hwnd uintptr) {
	if hwnd != 0 {
		_, _, _ = procNotifyDestroyWindow.Call(hwnd)
	}
}

// showMessageBox is the last-resort channel. msg.exe exiting 0 is not proof of
// delivery: on a blocked session it prints an error to stdout/stderr and still
// exits 0 (observed on this Windows build). Therefore success requires both a
// zero exit status and no diagnostic output.
func showMessageBox(req notifyRequest) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	target := "*"
	var sessionID uint32
	if r, _, _ := procNotifyProcessSessionID.Call(uintptr(os.Getpid()), uintptr(unsafe.Pointer(&sessionID))); r != 0 {
		target = strconv.FormatUint(uint64(sessionID), 10)
	}

	text := req.Title + "\r\n\r\n" + req.Body
	exe := "msg.exe"
	if root := os.Getenv("SystemRoot"); root != "" {
		candidate := filepath.Join(root, "System32", "msg.exe")
		if _, err := os.Stat(candidate); err == nil {
			exe = candidate
		}
	}

	cmd := exec.CommandContext(ctx, exe, target, "/TIME:5", text)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return errors.New("msg.exe timed out")
	}
	if err != nil {
		return fmt.Errorf("msg.exe: %w", err)
	}
	if diag := strings.TrimSpace(string(out)); diag != "" {
		// Never echo msg.exe's output: some builds/localizations may include
		// the message text in diagnostics, and notification content must not
		// reach the log. The final executor error is the contract's
		// NOTIFY_UNAVAILABLE anyway; this reason is only for channel selection.
		return errors.New("msg.exe reported a delivery error")
	}
	return nil
}

func copyUTF16(dst []uint16, s string) {
	units := syscall.StringToUTF16(s)
	if len(units) == 0 {
		return
	}
	n := len(units) - 1 // drop the terminating NUL
	if n > len(dst)-1 {
		n = len(dst) - 1
	}
	copy(dst[:n], units[:n])
	dst[n] = 0
}
