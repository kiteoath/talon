package executor

import (
	"image"
	"math"
)

// scaleBilinear resizes an opaque RGBA image to dstW×dstH with bilinear
// interpolation. It is deliberately standard-library-only: x/image/draw's
// ApproxBiLinear would be nicer, but the project keeps a single third-party
// dependency (gorilla/websocket).
//
// Screenshots are opaque (alpha is forced to 255 by the capture path), so the
// alpha channel is not interpolated.
func scaleBilinear(src *image.RGBA, dstW, dstH int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if dstW <= 0 || dstH <= 0 || sw <= 0 || sh <= 0 {
		return dst
	}

	xRatio := float64(sw) / float64(dstW)
	yRatio := float64(sh) / float64(dstH)
	for y := 0; y < dstH; y++ {
		// 像素中心对齐：把目标像素中心映射回源图，再取相邻 4 个点。
		sy := (float64(y)+0.5)*yRatio - 0.5
		y0 := int(math.Floor(sy))
		fy := sy - float64(y0)
		if y0 < 0 {
			y0, fy = 0, 0
		}
		if y0 >= sh-1 {
			y0, fy = sh-1, 0
		}
		y1 := y0 + 1
		if y1 >= sh {
			y1 = sh - 1
		}
		row0 := (y0 + sb.Min.Y) * src.Stride
		row1 := (y1 + sb.Min.Y) * src.Stride

		for x := 0; x < dstW; x++ {
			sx := (float64(x)+0.5)*xRatio - 0.5
			x0 := int(math.Floor(sx))
			fx := sx - float64(x0)
			if x0 < 0 {
				x0, fx = 0, 0
			}
			if x0 >= sw-1 {
				x0, fx = sw-1, 0
			}
			x1 := x0 + 1
			if x1 >= sw {
				x1 = sw - 1
			}

			off00 := row0 + (x0+sb.Min.X)*4
			off10 := row0 + (x1+sb.Min.X)*4
			off01 := row1 + (x0+sb.Min.X)*4
			off11 := row1 + (x1+sb.Min.X)*4

			d := dst.Pix[y*dst.Stride+x*4:]
			for c := 0; c < 3; c++ {
				top := float64(src.Pix[off00+c])*(1-fx) + float64(src.Pix[off10+c])*fx
				bottom := float64(src.Pix[off01+c])*(1-fx) + float64(src.Pix[off11+c])*fx
				d[c] = uint8(top*(1-fy) + bottom*fy + 0.5)
			}
			d[3] = 0xFF
		}
	}
	return dst
}
