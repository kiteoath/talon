package executor

import (
	"image"
	"testing"
)

func TestScaleBilinearUniform(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 4, 2))
	for i := 0; i < len(src.Pix); i += 4 {
		src.Pix[i+0] = 10
		src.Pix[i+1] = 20
		src.Pix[i+2] = 30
		src.Pix[i+3] = 0xFF
	}
	dst := scaleBilinear(src, 2, 1)
	if got := dst.Bounds().Dx(); got != 2 {
		t.Fatalf("width = %d, want 2", got)
	}
	if got := dst.Bounds().Dy(); got != 1 {
		t.Fatalf("height = %d, want 1", got)
	}
	for i := 0; i < len(dst.Pix); i += 4 {
		if dst.Pix[i] != 10 || dst.Pix[i+1] != 20 || dst.Pix[i+2] != 30 || dst.Pix[i+3] != 0xFF {
			t.Fatalf("pixel %d = %v, want [10 20 30 255]", i/4, dst.Pix[i:i+4])
		}
	}
}

func TestScaleBilinearAverages2x2(t *testing.T) {
	// 2x2 -> 1x1: the destination pixel center maps to the middle, so the
	// result is the average of all four source pixels.
	src := image.NewRGBA(image.Rect(0, 0, 2, 2))
	set := func(x, y int, v byte) {
		off := y*src.Stride + x*4
		src.Pix[off], src.Pix[off+1], src.Pix[off+2], src.Pix[off+3] = v, v, v, 0xFF
	}
	set(0, 0, 0)
	set(1, 0, 40)
	set(0, 1, 80)
	set(1, 1, 120)

	dst := scaleBilinear(src, 1, 1)
	if got := dst.Pix[0]; got != 60 {
		t.Fatalf("pixel = %d, want 60", got)
	}
}

func TestScaleBilinearKeepsSourceUntouched(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 2, 2))
	src.Pix[0] = 7
	_ = scaleBilinear(src, 1, 1)
	if src.Pix[0] != 7 {
		t.Fatalf("source pixel changed to %d", src.Pix[0])
	}
}
