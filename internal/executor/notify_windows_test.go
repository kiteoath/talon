//go:build windows

package executor

import (
	"testing"
	"unsafe"
)

// TestNotifyIconDataLayout pins the hand-written NOTIFYICONDATAW mirror to the
// sizes the Win32 SDK documents for the two supported Windows architectures.
// A wrong cbSize makes every Shell_NotifyIcon call fail with a generic error.
func TestNotifyIconDataLayout(t *testing.T) {
	want := uintptr(956) // 386
	if unsafe.Sizeof(uintptr(0)) == 8 {
		want = 976 // amd64
	}
	if got := unsafe.Sizeof(notifyIconData{}); got != want {
		t.Fatalf("NOTIFYICONDATAW = %d bytes, want %d", got, want)
	}
}
