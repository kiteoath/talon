//go:build !windows && !linux

package ui

import (
	"fmt"
	"time"
)

func processAlive(pid int) bool { return false }

func platformProcessStarted(pid int) (time.Time, error) {
	return time.Time{}, fmt.Errorf("当前平台不支持读取进程启动时间")
}

func platformProcessArgs(pid int) ([]string, error) {
	return nil, fmt.Errorf("当前平台不支持读取进程命令行")
}

func platformTerminateProcess(pid int) error {
	return fmt.Errorf("当前平台不支持结束节点进程")
}

func platformFindNodeProcesses(nodeExe, dataDir string) ([]serviceProcess, error) {
	return nil, fmt.Errorf("当前平台不支持按命令行查找节点进程")
}
