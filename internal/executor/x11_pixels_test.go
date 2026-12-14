package executor

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestX11PixelsToRGBARGBA32(t *testing.T) {
	// Little-endian 32bpp BGRX, the layout Xvnc normally produces.
	pixels := []uint32{
		0x00ff0000, // red
		0x0000ff00, // green
		0x000000ff, // blue
		0x00ffffff, // white
	}
	data := make([]byte, len(pixels)*4)
	for i, p := range pixels {
		binary.LittleEndian.PutUint32(data[i*4:], p)
	}
	img, err := x11PixelsToRGBA(data, 2, 2, 32, 8, true, 0x00ff0000, 0x0000ff00, 0x000000ff)
	if err != nil {
		t.Fatalf("x11PixelsToRGBA: %v", err)
	}
	want := [][3]uint8{
		{255, 0, 0}, {0, 255, 0},
		{0, 0, 255}, {255, 255, 255},
	}
	for i, w := range want {
		got := img.Pix[i*4:]
		if got[0] != w[0] || got[1] != w[1] || got[2] != w[2] || got[3] != 0xff {
			t.Fatalf("pixel %d = %v, want %v + alpha 255", i, got[:4], w)
		}
	}
}

func TestX11PixelsToRGBAScanlinePadding(t *testing.T) {
	// 24bpp, width 1: each scanline is padded to 4 bytes. Two rows: pixel 0
	// blue, pixel 1 red, with one pad byte per row.
	data := []byte{
		0xff, 0x00, 0x00, 0x00, // blue (BGR in LSB order)
		0x00, 0x00, 0xff, 0x00, // red
	}
	img, err := x11PixelsToRGBA(data, 1, 2, 24, 4, true, 0x00ff0000, 0x0000ff00, 0x000000ff)
	if err != nil {
		t.Fatalf("x11PixelsToRGBA: %v", err)
	}
	if got := img.Pix[0:3]; !bytes.Equal(got, []byte{0, 0, 255}) {
		t.Fatalf("row 0 = %v, want blue", got)
	}
	if got := img.Pix[4:7]; !bytes.Equal(got, []byte{255, 0, 0}) {
		t.Fatalf("row 1 = %v, want red", got)
	}
}

func TestX11PixelsToRGBAMaskScaling(t *testing.T) {
	// 16bpp RGB565: 0xf800 is full red, 0x07e0 full green, 0x001f full blue.
	data := make([]byte, 6)
	binary.LittleEndian.PutUint16(data[0:], 0xf800)
	binary.LittleEndian.PutUint16(data[2:], 0x07e0)
	binary.LittleEndian.PutUint16(data[4:], 0x001f)
	img, err := x11PixelsToRGBA(data, 3, 1, 16, 6, true, 0xf800, 0x07e0, 0x001f)
	if err != nil {
		t.Fatalf("x11PixelsToRGBA: %v", err)
	}
	if got := img.Pix[0:3]; !bytes.Equal(got, []byte{255, 0, 0}) {
		t.Fatalf("red = %v", got)
	}
	if got := img.Pix[4:7]; !bytes.Equal(got, []byte{0, 255, 0}) {
		t.Fatalf("green = %v", got)
	}
	if got := img.Pix[8:11]; !bytes.Equal(got, []byte{0, 0, 255}) {
		t.Fatalf("blue = %v", got)
	}
}

func TestX11PixelsToRGBAShortData(t *testing.T) {
	if _, err := x11PixelsToRGBA(make([]byte, 8), 2, 2, 32, 8, true, 0xff0000, 0xff00, 0xff); err == nil {
		t.Fatal("expected an error for a short payload")
	}
}
