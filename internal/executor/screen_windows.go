//go:build windows

package executor

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	user32 = syscall.NewLazyDLL("user32.dll")
	gdi32  = syscall.NewLazyDLL("gdi32.dll")

	procGetDC              = user32.NewProc("GetDC")
	procReleaseDC          = user32.NewProc("ReleaseDC")
	procGetSystemMetrics   = user32.NewProc("GetSystemMetrics")
	procSetProcessDPIAware = user32.NewProc("SetProcessDPIAware")
	procOpenInputDesktop   = user32.NewProc("OpenInputDesktop")
	procCloseDesktop       = user32.NewProc("CloseDesktop")
	procCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	procCreateDIBSection   = gdi32.NewProc("CreateDIBSection")
	procSelectObject       = gdi32.NewProc("SelectObject")
	procBitBlt             = gdi32.NewProc("BitBlt")
	procDeleteObject       = gdi32.NewProc("DeleteObject")
	procDeleteDC           = gdi32.NewProc("DeleteDC")
)

const (
	smCXScreen   = 0
	smCYScreen   = 1
	srcCopy      = 0x00CC0020
	dibRGBColors = 0
	biRGB        = 0
)

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

type bitmapInfo struct {
	Header bitmapInfoHeader
	Colors [1]uint32
}

type ScreenSnapshotParams struct {
	Format   string `json:"format"`    // png（默认）或 jpeg
	MaxWidth int    `json:"max_width"` // 等比缩放到这个宽度；0 或不传 = 原始尺寸
	Quality  int    `json:"quality"`   // jpeg 质量 1-100，默认 80；png 忽略
}

type ScreenSnapshotResult struct {
	Width  int    `json:"width"`  // 实际返回图像的宽度（缩放后）
	Height int    `json:"height"` // 实际返回图像的高度（缩放后）
	Format string `json:"format"`
	Scaled bool   `json:"scaled"` // 是否因 max_width 做过缩放
	Data   string `json:"data"`   // base64
	Bytes  int    `json:"bytes"`
	Note   string `json:"note,omitempty"`
}

// dpiOnce 保证 DPI 感知只设一次：不设的话 4K 屏上截出来是 1/2 或 1/3 的
// 逻辑分辨率，坐标也会跟着错位。
//
// 执行器不是串行的：node 对每个 exec.start 起一个 goroutine，hub 的 local
// 执行也是每个 /invoke 一个 goroutine。两个并发的截图会同时走到这里，所以
// 不能用一个裸 bool 做一次性标记。sync.Once 同时提供互斥和 happens-before。
var dpiOnce sync.Once

func ensureDPIAware() {
	dpiOnce.Do(func() {
		// 优先 Per-Monitor V2（-4），老系统退回到 System DPI Aware
		if p := user32.NewProc("SetProcessDpiAwarenessContext"); p.Find() == nil {
			if r, _, _ := p.Call(uintptr(^uintptr(3))); r != 0 { // -4
				return
			}
		}
		_, _, _ = procSetProcessDPIAware.Call()
	})
}

// session0Alive 粗略判断当前进程是否运行在可截图的交互式会话里。
// Session 0（服务身份）没有可访问的输入桌面，BitBlt 出来是全黑。
func interactiveDesktopAvailable() bool {
	h, _, _ := procOpenInputDesktop.Call(0, 0, 0x0001 /* DESKTOP_READOBJECTS */)
	if h == 0 {
		return false
	}
	_, _, _ = procCloseDesktop.Call(h)
	return true
}

func screenSnapshot(raw json.RawMessage) (any, error) {
	var p ScreenSnapshotParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("bad params: %w", err)
		}
	}
	p.Format = strings.ToLower(strings.TrimSpace(p.Format))
	if p.Format == "" {
		p.Format = "png"
	}
	switch p.Format {
	case "png":
		// quality / max_width 的默认值在下面处理；png 不使用 quality。
	case "jpeg":
		// JPEG 质量默认 80：1280 宽的桌面截图通常能压到 100~200 KB，
		// 在弱网上远小于原始 PNG。
		if p.Quality == 0 {
			p.Quality = 80
		}
		if p.Quality < 1 || p.Quality > 100 {
			return nil, fmt.Errorf("quality must be 1-100, got %d", p.Quality)
		}
	default:
		return nil, fmt.Errorf("unsupported format %q (want png or jpeg)", p.Format)
	}
	if p.MaxWidth < 0 {
		return nil, fmt.Errorf("max_width must be >= 0, got %d", p.MaxWidth)
	}
	if !interactiveDesktopAvailable() {
		return nil, errors.New("no interactive desktop: the node is running in Session 0 (service/S4U) or the session is locked; use an interactive logon session")
	}

	ensureDPIAware()

	w, _, _ := procGetSystemMetrics.Call(smCXScreen)
	h, _, _ := procGetSystemMetrics.Call(smCYScreen)
	width, height := int(int32(w)), int(int32(h))
	if width <= 0 || height <= 0 {
		return nil, fmt.Errorf("bad screen metrics: %dx%d", width, height)
	}

	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return nil, errors.New("GetDC(NULL) failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return nil, errors.New("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(memDC)

	// 32 位 DIB，负高度 = 自上而下存放，省掉一次整屏翻转。
	//
	// 这里用 CreateDIBSection 而不是 CreateCompatibleBitmap + GetDIBits：
	// 后者要求位图未被选入任何 DC，否则返回 0 且 GetLastError 仍是 0
	// （表现为 "The operation completed successfully"），极难排查；
	// CreateDIBSection 直接给出像素指针，还省掉一次整屏拷贝。
	bi := bitmapInfo{}
	bi.Header.Size = uint32(unsafe.Sizeof(bi.Header))
	bi.Header.Width = int32(width)
	bi.Header.Height = -int32(height)
	bi.Header.Planes = 1
	bi.Header.BitCount = 32
	bi.Header.Compression = biRGB

	var bits unsafe.Pointer
	hbm, _, derr := procCreateDIBSection.Call(
		screenDC,
		uintptr(unsafe.Pointer(&bi)),
		dibRGBColors,
		uintptr(unsafe.Pointer(&bits)),
		0, 0,
	)
	if hbm == 0 {
		return nil, fmt.Errorf("CreateDIBSection failed: %v", derr)
	}
	defer procDeleteObject.Call(hbm)
	if bits == nil {
		return nil, errors.New("CreateDIBSection returned nil bits")
	}

	// 注意 defer 是逆序执行的：先恢复 memDC 原来的位图，再 DeleteObject(hbm)，
	// 最后才 DeleteDC(memDC) / ReleaseDC(screenDC)。位图仍被选入 DC 时
	// DeleteObject 会失败，所以这个顺序不能调换。
	old, _, serr := procSelectObject.Call(memDC, hbm)
	if old == 0 || old == ^uintptr(0) { // NULL / HGDI_ERROR
		return nil, fmt.Errorf("SelectObject failed: %v", serr)
	}
	defer procSelectObject.Call(memDC, old)

	if r, _, berr := procBitBlt.Call(memDC, 0, 0, uintptr(width), uintptr(height),
		screenDC, 0, 0, srcCopy); r == 0 {
		return nil, fmt.Errorf("BitBlt failed: %v", berr)
	}

	// GDI 给的是 BGRA，Go 的 image.RGBA 要 RGBA。
	//
	// bits 指向 DIB 段内存，DeleteObject(hbm) 之后就会失效；这里在返回之前
	// 一次性拷进 Go 堆上的 image.RGBA，后续缩放与编码只读 img，不再碰 bits。
	// 上面的 defer 要等函数返回才执行，所以拷贝一定发生在释放之前。
	src := unsafe.Slice((*byte)(bits), width*height*4)
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := 0; i < len(src); i += 4 {
		img.Pix[i+0] = src[i+2]
		img.Pix[i+1] = src[i+1]
		img.Pix[i+2] = src[i+0]
		img.Pix[i+3] = 0xFF
	}

	// 可选等比缩小：只在 max_width 小于原始宽度时生效，不放大。
	//
	// 双线性插值用标准库手写（internal/executor/scale.go），不引入
	// golang.org/x/image。屏幕截图不是摄影作品，双线性足以保留文字
	// 可读性，同时把 2560 宽压到 1280 宽后 JPEG 体积降到 100~200 KB。
	outW, outH := width, height
	scaled := false
	if p.MaxWidth > 0 && p.MaxWidth < width {
		outW = p.MaxWidth
		outH = (height*outW + width/2) / width // 四舍五入，保持宽高比
		if outH < 1 {
			outH = 1
		}
		img = scaleBilinear(img, outW, outH)
		scaled = true
	}

	var out bytes.Buffer
	var err error
	switch p.Format {
	case "jpeg":
		err = jpeg.Encode(&out, img, &jpeg.Options{Quality: p.Quality})
	default: // png
		err = png.Encode(&out, img)
	}
	if err != nil {
		return nil, fmt.Errorf("%s encode: %w", p.Format, err)
	}
	// 8 MiB 是协议给 screen.snapshot 输出定的上限（PROTOCOL §5.2）。
	// 结果 JSON 里还要再 base64 一次，node 会在发 exec.data 前把整个 JSON
	// 切成小块，所以这里不需要为了 WS 帧上限再压这个值。
	const maxShotBytes = 8 << 20
	if out.Len() > maxShotBytes {
		return nil, fmt.Errorf("screenshot too large: %d bytes (max %d)", out.Len(), maxShotBytes)
	}

	return ScreenSnapshotResult{
		Width:  outW,
		Height: outH,
		Format: p.Format,
		Scaled: scaled,
		Data:   base64.StdEncoding.EncodeToString(out.Bytes()),
		Bytes:  out.Len(),
	}, nil
}
