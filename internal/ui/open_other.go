//go:build !windows

package ui

import (
	"fmt"
	"os/exec"
	"runtime"
)

func platformOpenPath(path string, selectFile bool) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("无法打开文件管理器：%v", err)
	}
	// xdg-open / open 会立刻退出；不 wait 就留 <defunct> 僵尸（UI 进程还活着，
	// init 收不走）。Go 的 Cmd 虽有 GC finalizer 兜底，但那要等 GC，可能积很久。
	go func() { _ = cmd.Wait() }()
	return nil
}
