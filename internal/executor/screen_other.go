//go:build !windows && !linux

package executor

import (
	"encoding/json"
	"errors"
)

// screenSnapshot 在非 Windows 平台尚未实现。
// Linux 需要 X11（XGetImage）或 Wayland（xdg-desktop-portal ScreenCast），
// 两者的授权模型完全不同，留到 Linux 那期一起做。
func screenSnapshot(_ json.RawMessage) (any, error) {
	return nil, errors.New("screen.snapshot is not implemented on this platform yet")
}