package executor

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// 文件能力的硬上限。这些值必须和传输层的限制对齐，否则请求会在到达
// executor 之前就被 MaxBytesReader / SetReadLimit 截断：
//
//	hub /invoke 请求体上限 8 MiB；fs.write 的 3 MiB 内容 base64 后约 4 MiB
//	node 把 stdout 按 64 KiB 切片后再写 exec.data，每帧 base64 后约 85 KiB
//	fs.read 的 4 MiB 原始数据会变成约 5.6 MiB 结果 JSON，分多帧传回
//
// 更大的文件走分块：fs.read 带 offset/limit 循环拉，fs.write 用 append 续写。
const (
	defaultReadBytes = 512 << 10 // 不传 limit 时的默认分块
	maxReadBytes     = 4 << 20   // 单次 fs.read 上限
	maxWriteBytes    = 3 << 20   // 单次 fs.write 上限（base64 后 ~4 MiB）
	maxListEntries   = 2000      // fs.list 单页条目上限
)

// ---------------------------------------------------------------- fs.list

type FSListParams struct {
	Path string `json:"path"`
}

type FSEntry struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Dir     bool   `json:"dir"`
	ModTime string `json:"mod_time"`
	Mode    string `json:"mode,omitempty"`
}

type FSListResult struct {
	Path      string    `json:"path"`
	Entries   []FSEntry `json:"entries"`
	Truncated bool      `json:"truncated"`
}

func fsList(raw json.RawMessage) (any, error) {
	var p FSListParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("bad params: %w", err)
		}
	}
	if p.Path == "" {
		p.Path = "."
	}
	abs, err := filepath.Abs(p.Path)
	if err != nil {
		return nil, err
	}
	items, err := os.ReadDir(abs)
	if err != nil {
		return nil, err
	}
	out := FSListResult{Path: abs}
	for i, it := range items {
		if i >= maxListEntries {
			out.Truncated = true
			break
		}
		e := FSEntry{Name: it.Name(), Dir: it.IsDir()}
		if info, err := it.Info(); err == nil {
			e.Size = info.Size()
			e.ModTime = info.ModTime().UTC().Format(time.RFC3339)
			e.Mode = info.Mode().String()
		}
		out.Entries = append(out.Entries, e)
	}
	return out, nil
}

// ---------------------------------------------------------------- fs.read

type FSReadParams struct {
	Path   string `json:"path"`
	Offset int64  `json:"offset"`
	Limit  int64  `json:"limit"`
}

type FSReadResult struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Offset    int64  `json:"offset"`
	Data      string `json:"data"`
	Encoding  string `json:"encoding"` // base64
	Truncated bool   `json:"truncated"`
}

func fsRead(raw json.RawMessage) (any, error) {
	var p FSReadParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("bad params: %w", err)
	}
	if p.Path == "" {
		return nil, errors.New("path is required")
	}
	abs, err := filepath.Abs(p.Path)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(abs)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, errors.New("path is a directory; use fs.list")
	}
	// fs.read 不接收 ctx，读 named pipe / 设备会在 Read 上永久阻塞，占住
	// 一个执行 goroutine。只允许普通文件（符号链接在 Stat 时已解析到目标）。
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing to read non-regular file: %s", abs)
	}

	limit := p.Limit
	if limit <= 0 {
		limit = defaultReadBytes
	}
	if limit > maxReadBytes {
		limit = maxReadBytes
	}
	if p.Offset < 0 {
		p.Offset = 0
	}
	if p.Offset > info.Size() {
		p.Offset = info.Size()
	}
	// 这里没有 offset+limit 的运算：offset 已钳制到 [0, size]，limit 已
	// 钳制到 <= maxReadBytes，Seek 只接收钳制后的 offset，所以用户传
	// MaxInt64 也不会溢出成负数。
	if _, err := f.Seek(p.Offset, io.SeekStart); err != nil {
		return nil, err
	}

	buf := make([]byte, limit)
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, err
	}
	buf = buf[:n]

	remaining := info.Size() - p.Offset - int64(n)
	return FSReadResult{
		Path:      abs,
		Size:      info.Size(),
		Offset:    p.Offset,
		Data:      base64.StdEncoding.EncodeToString(buf),
		Encoding:  "base64",
		Truncated: remaining > 0,
	}, nil
}

// ---------------------------------------------------------------- fs.write

type FSWriteParams struct {
	Path     string `json:"path"`
	Content  string `json:"content"`
	Encoding string `json:"encoding"` // utf8 (default) | base64
	Append   bool   `json:"append"`
	Mkdirs   bool   `json:"mkdirs"`
}

type FSWriteResult struct {
	Path    string `json:"path"`
	Written int    `json:"written"`
	Created bool   `json:"created"`
}

func fsWrite(raw json.RawMessage) (any, error) {
	var p FSWriteParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("bad params: %w", err)
	}
	if p.Path == "" {
		return nil, errors.New("path is required")
	}
	abs, err := filepath.Abs(p.Path)
	if err != nil {
		return nil, err
	}

	var data []byte
	switch p.Encoding {
	case "", "utf8", "text":
		data = []byte(p.Content)
	case "base64":
		data, err = base64.StdEncoding.DecodeString(p.Content)
		if err != nil {
			return nil, fmt.Errorf("bad base64: %w", err)
		}
	default:
		return nil, fmt.Errorf("unknown encoding %q", p.Encoding)
	}
	if len(data) > maxWriteBytes {
		return nil, fmt.Errorf("content too large: %d bytes (max %d)", len(data), maxWriteBytes)
	}

	if p.Mkdirs {
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return nil, err
		}
	}

	// append 不要求文件已存在：O_CREATE 会创建它；mkdirs 只决定是否创建
	// 父目录。所以 append=true + mkdirs=true 对不存在的路径会“建目录 + 建
	// 文件”，分块续写的第一块可以直接这样用。
	_, statErr := os.Stat(abs)
	created := os.IsNotExist(statErr)

	flags := os.O_WRONLY | os.O_CREATE
	if p.Append {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(abs, flags, 0o644)
	if err != nil {
		return nil, err
	}
	n, werr := f.Write(data)
	cerr := f.Close()
	if werr != nil {
		return nil, werr
	}
	if cerr != nil {
		return nil, cerr
	}
	return FSWriteResult{Path: abs, Written: n, Created: created}, nil
}
