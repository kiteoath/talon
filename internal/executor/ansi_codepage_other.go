//go:build !windows

package executor

// systemANSICodePage 在非 Windows 平台返回 65001：Unix 命令输出本来就是
// UTF-8，解码器应当直通。
func systemANSICodePage() uint32 {
	return 65001
}
