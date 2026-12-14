//go:build !windows

package main

import "os/exec"

// configureDetached is a no-op outside Windows; the tray callbacks that use it
// are never installed there.
func configureDetached(cmd *exec.Cmd) {}
