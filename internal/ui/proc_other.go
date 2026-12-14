//go:build !windows

package ui

import "fmt"

func platformStopNode(exe string) error {
	return fmt.Errorf("一键更新只支持 Windows")
}

func platformRestartNode(exe, dataDir string) (bool, error) {
	return false, fmt.Errorf("一键更新只支持 Windows")
}

func platformRestartNodeWithPair(exe, dataDir, code string) (bool, error) {
	return false, fmt.Errorf("配对只支持 Windows")
}

func platformStopNodeProcesses(exe string) error {
	return fmt.Errorf("配对只支持 Windows")
}

func platformRestartRole(exe, dataDir, role string) (bool, error) {
	return false, fmt.Errorf("一键更新只支持 Windows")
}
