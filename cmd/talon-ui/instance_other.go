//go:build !windows

package main

// Non-Windows stub. Talon's shipping target is Windows; this keeps the package
// buildable for go vet/test on other platforms.
type instanceLock struct{}

func acquireSingleInstance(dataDir, role string) (*instanceLock, bool, error) {
	return &instanceLock{}, false, nil
}

func (l *instanceLock) signal() error { return nil }

func (l *instanceLock) watch(activate func()) {}

func (l *instanceLock) release() {}

func focusWindow() {}
