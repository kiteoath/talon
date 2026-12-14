//go:build !windows

package main

import "os/exec"

// openLogFile opens a file with the desktop's default handler.
func openLogFile(path string) error {
	return startTrayProcess(detachedCmd("xdg-open", path))
}

// openDir opens a directory in the desktop's file manager.
func openDir(path string) error {
	return startTrayProcess(detachedCmd("xdg-open", path))
}

// openURL hands an http(s) URL to the desktop's default browser.
func openURL(raw string) error {
	return startTrayProcess(detachedCmd("xdg-open", raw))
}

func detachedCmd(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	configureDetached(cmd)
	return cmd
}
