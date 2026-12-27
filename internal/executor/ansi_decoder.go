package executor

import (
	"sync"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

// streamDecoder 把某一系统 ANSI 代码页的字节流增量转成 UTF-8。
//
// shellCommand() 在 Windows 上让 PowerShell 用系统 ANSI 代码页
// ([System.Text.Encoding]::Default) 输出，因此管道里拿到的是 ANSI 字节；
// Windows 原生 ANSI 程序（hostname.exe、ipconfig 等）的输出也走这个编码。
// 上层（/invoke、/invoke/stream、exec.data、process.log）一律按 UTF-8 解码，
// 所以这里必须在到达 sink 之前完成转码。
//
// 转码必须是流式的：os/exec 的管道复制可能把任意一个多字节字符切成两个
// Write 调用。这里把不完整的多字节尾部留在 pending 里，等下一个 Write
// 补齐；不会把 lead byte 当完整字符发出去，也不会丢字。
type streamDecoder struct {
	mu      sync.Mutex
	tr      transform.Transformer // nil 表示直通（UTF-8 或未知/单字节代码页）
	pending []byte
}

// newANSIDecoder 为指定代码页创建流式解码器。codepage 作为参数注入是为了
// 让非 Windows 主机也能用 936 等代码页做单元测试。
func newANSIDecoder(codepage uint32) *streamDecoder {
	return &streamDecoder{tr: ansiTransformer(codepage)}
}

func ansiTransformer(codepage uint32) transform.Transformer {
	// 65001 就是 UTF-8，无需转换；0 视为未启用转换。
	if codepage == 0 || codepage == 65001 {
		return nil
	}
	var enc encoding.Encoding
	switch codepage {
	case 936: // 简体中文 GBK（中文 Windows 的 ANSI 代码页）
		enc = simplifiedchinese.GBK
	case 54936:
		enc = simplifiedchinese.GB18030
	case 950:
		enc = traditionalchinese.Big5
	case 932:
		enc = japanese.ShiftJIS
	case 949:
		enc = korean.EUCKR
	case 1250:
		enc = charmap.Windows1250
	case 1251:
		enc = charmap.Windows1251
	case 1252:
		enc = charmap.Windows1252
	case 1253:
		enc = charmap.Windows1253
	case 1254:
		enc = charmap.Windows1254
	case 1255:
		enc = charmap.Windows1255
	case 1256:
		enc = charmap.Windows1256
	case 1257:
		enc = charmap.Windows1257
	case 1258:
		enc = charmap.Windows1258
	case 874:
		enc = charmap.Windows874
	default:
		// 未知代码页不冒险转换（ASCII 兼容的单字节代码页直通时 ASCII 部分
		// 仍然正确）。
		return nil
	}
	return enc.NewDecoder()
}

// Write 转换 p 并返回已就绪的 UTF-8 字节；末尾不完整的多字节序列会暂存。
func (d *streamDecoder) Write(p []byte) []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.tr == nil {
		return append([]byte(nil), p...)
	}
	if len(p) > 0 {
		d.pending = append(d.pending, p...)
	}
	return d.transformLocked(false)
}

// Flush 在流结束时调用：正常情况下没有残留；只有输出在半个字符处被截断
// 时，才把残留字节按 atEOF 解出来，避免静默丢字节。
func (d *streamDecoder) Flush() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.tr == nil || len(d.pending) == 0 {
		return nil
	}
	return d.transformLocked(true)
}

func (d *streamDecoder) transformLocked(atEOF bool) []byte {
	var out []byte
	for len(d.pending) > 0 {
		// GBK/Big5 等双字节编码转 UTF-8 最多放大到 2 倍；GB18030 4 字节
		// 最多 4 字节 UTF-8。多留余量避免频繁 ErrShortDst。
		dst := make([]byte, len(d.pending)*4+16)
		nDst, nSrc, err := d.tr.Transform(dst, d.pending, atEOF)
		out = append(out, dst[:nDst]...)
		d.pending = append(d.pending[:0], d.pending[nSrc:]...)
		if err == nil {
			// 全部消费完（err == nil 时约定 nSrc == 输入长度）。
			if len(d.pending) == 0 {
				break
			}
			if nSrc == 0 && nDst == 0 {
				break
			}
			continue
		}
		if err == transform.ErrShortDst {
			continue
		}
		// ErrShortSrc：剩余的是不完整多字节序列，留在 pending 等下一次
		// Write；atEOF=true 时解码器一般会以替换符结束而不是报这个错。
		break
	}
	return out
}
