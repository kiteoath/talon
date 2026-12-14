//go:build !linux

package executor

// Caps keeps a single implementation for every platform. The Linux probes are
// referenced there but must also compile on Windows/darwin; these stubs are
// only called from the runtime.GOOS == "linux" branch, which those builds never
// take.
func linuxDesktopAvailable() bool { return false }
func linuxNotifyAvailable() bool  { return false }
