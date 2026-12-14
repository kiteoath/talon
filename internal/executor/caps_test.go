package executor

import (
	"reflect"
	"testing"
)

func TestComposeCaps(t *testing.T) {
	// browser.cdp 是全平台基础能力：它只要节点的网络能连到浏览器的调试端口，
	// 不依赖桌面线程、不依赖外部命令。
	core := []string{"sys.info", "shell.exec", "fs.list", "fs.read", "fs.write", "process.manage", "browser.cdp"}
	all := append(append([]string{}, core...), "screen.snapshot", "computer.act", "notify")

	tests := []struct {
		name    string
		goos    string
		desktop bool
		notify  bool
		want    []string
	}{
		{"windows always full", "windows", false, false, all},
		{"linux headless", "linux", false, false, core},
		{"linux desktop only", "linux", true, false, append(append([]string{}, core...), "screen.snapshot", "computer.act")},
		{"linux notify only", "linux", false, true, append(append([]string{}, core...), "notify")},
		{"linux full", "linux", true, true, all},
		{"darwin core", "darwin", false, false, core},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := composeCaps(tc.goos, tc.desktop, tc.notify); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("composeCaps(%q, %v, %v) = %v, want %v", tc.goos, tc.desktop, tc.notify, got, tc.want)
			}
		})
	}
}
