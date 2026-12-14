//go:build windows

package main

import "os/exec"

// openLogFile reveals a file in Explorer with it selected.
func openLogFile(path string) error {
	if err := startTrayProcess(detachedCmd("explorer.exe", "/select,"+path)); err == nil {
		return nil
	}
	return startTrayProcess(detachedCmd("notepad.exe", path))
}

// openDir opens a directory in Explorer.
func openDir(path string) error {
	return startTrayProcess(detachedCmd("explorer.exe", path))
}

// openURL hands an http(s) URL to the registered protocol handler.
func openURL(raw string) error {
	return startTrayProcess(detachedCmd("rundll32.exe", "url.dll,FileProtocolHandler", raw))
}

func detachedCmd(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	configureDetached(cmd)
	return cmd
}
