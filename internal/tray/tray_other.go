//go:build !windows && !linux

package tray

// Run is the empty implementation for platforms without a tray backend
// (macOS, BSD). Linux uses tray_linux.go (D-Bus StatusNotifierItem, pure Go);
// Windows uses tray_windows.go. The caller still runs the real business loop
// and sees no error.
func Run(opts Options) {}

// Stop is a no-op on platforms without a tray.
func Stop() {}
