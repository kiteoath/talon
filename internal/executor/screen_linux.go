//go:build linux

package executor

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"strings"

	"github.com/jezek/xgb/xproto"
)

type ScreenSnapshotParams struct {
	Format   string `json:"format"`    // png（默认）或 jpeg
	MaxWidth int    `json:"max_width"` // 等比缩放到这个宽度；0 或不传 = 原始尺寸
	Quality  int    `json:"quality"`   // jpeg 质量 1-100，默认 80；png 忽略
}

type ScreenSnapshotResult struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Format string `json:"format"`
	Scaled bool   `json:"scaled"`
	Data   string `json:"data"` // base64
	Bytes  int    `json:"bytes"`
}

// screenSnapshot captures the X11 root window with GetImage (ZPixmap) and
// converts the server's pixel layout to image.RGBA. The parameter validation,
// scaling and encoding follow the Windows implementation exactly; only the
// capture step is platform specific.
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
	case "jpeg":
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

	session, err := openX11()
	if err != nil {
		return nil, err
	}
	defer session.Close()

	width, height := session.width, session.height
	if width <= 0 || height <= 0 || width > 0xffff || height > 0xffff {
		return nil, fmt.Errorf("bad screen size: %dx%d", width, height)
	}
	geom, err := xproto.GetGeometry(session.conn, xproto.Drawable(session.root)).Reply()
	if err != nil {
		return nil, errDesktopUnavailable
	}
	depth := geom.Depth
	format, ok := x11PixmapFormat(session, depth)
	if !ok {
		return nil, fmt.Errorf("no pixmap format for depth %d", depth)
	}
	bpp := int(format.BitsPerPixel)
	if bpp == 0 {
		bpp = int(depth)
	}
	scanlinePad := int(format.ScanlinePad)
	if scanlinePad <= 0 {
		scanlinePad = 32
	}
	bytesPerPixel := bpp / 8
	if bytesPerPixel <= 0 {
		return nil, fmt.Errorf("unsupported bits-per-pixel %d", bpp)
	}
	padBytes := scanlinePad / 8
	if padBytes <= 0 {
		padBytes = 4
	}
	stride := ((width*bytesPerPixel + padBytes - 1) / padBytes) * padBytes

	// GetImage's request has no pixel payload; the reply may be several MiB.
	// xgb reads the whole reply, so a 1400x1050x32 root is about 5.9 MiB.
	imageReply, err := xproto.GetImage(
		session.conn,
		xproto.ImageFormatZPixmap,
		xproto.Drawable(session.root),
		0, 0,
		uint16(width), uint16(height),
		^uint32(0),
	).Reply()
	if err != nil {
		return nil, errDesktopUnavailable
	}

	visual, ok := x11RootVisual(session, depth)
	if !ok {
		return nil, fmt.Errorf("no visual for root depth %d", depth)
	}
	img, err := x11PixelsToRGBA(
		imageReply.Data,
		width, height, bpp, stride,
		session.setup.ImageByteOrder == 0, // LSBFirst == 0
		visual.RedMask, visual.GreenMask, visual.BlueMask,
	)
	if err != nil {
		return nil, err
	}

	outW, outH := width, height
	scaled := false
	if p.MaxWidth > 0 && p.MaxWidth < width {
		outW = p.MaxWidth
		outH = (height*outW + width/2) / width
		if outH < 1 {
			outH = 1
		}
		img = scaleBilinear(img, outW, outH)
		scaled = true
	}

	var out bytes.Buffer
	switch p.Format {
	case "jpeg":
		err = jpeg.Encode(&out, img, &jpeg.Options{Quality: p.Quality})
	default:
		err = png.Encode(&out, img)
	}
	if err != nil {
		return nil, fmt.Errorf("%s encode: %w", p.Format, err)
	}
	const maxShotBytes = 8 << 20
	if out.Len() > maxShotBytes {
		return nil, errors.New("snapshot too large")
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
