package executor

import (
	"encoding/binary"
	"fmt"
	"image"
	"math/bits"
)

// x11PixelsToRGBA converts the ZPixmap payload of an X11 GetImage reply to an
// opaque image.RGBA.
//
// X sends pixels in the server's image byte order. The channel positions come
// from the visual's red/green/blue masks, so a 24/32-bit TrueColor server
// (XFCE/Xvnc, the common case) is handled without assuming BGRA layout. bpp is
// bits per pixel; stride is the number of bytes between scanline starts
// (X pads scanlines to the pixmap format's scanline-pad, normally 32 bits).
func x11PixelsToRGBA(data []byte, width, height, bpp, stride int, lsb bool, redMask, greenMask, blueMask uint32) (*image.RGBA, error) {
	if width <= 0 || height <= 0 {
		return nil, fmt.Errorf("bad image size %dx%d", width, height)
	}
	bytesPerPixel := bpp / 8
	if bytesPerPixel != 1 && bytesPerPixel != 2 && bytesPerPixel != 3 && bytesPerPixel != 4 {
		return nil, fmt.Errorf("unsupported X11 bits-per-pixel: %d", bpp)
	}
	if stride < width*bytesPerPixel {
		stride = width * bytesPerPixel
	}
	// The last scanline does not need its padding bytes.
	need := stride*(height-1) + width*bytesPerPixel
	if len(data) < need {
		return nil, fmt.Errorf("short X11 image data: got %d bytes, need %d", len(data), need)
	}

	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		row := data[y*stride:]
		dst := img.Pix[y*img.Stride:]
		for x := 0; x < width; x++ {
			src := row[x*bytesPerPixel:]
			var v uint32
			switch bytesPerPixel {
			case 4:
				if lsb {
					v = binary.LittleEndian.Uint32(src)
				} else {
					v = binary.BigEndian.Uint32(src)
				}
			case 3:
				if lsb {
					v = uint32(src[0]) | uint32(src[1])<<8 | uint32(src[2])<<16
				} else {
					v = uint32(src[0])<<16 | uint32(src[1])<<8 | uint32(src[2])
				}
			case 2:
				if lsb {
					v = uint32(binary.LittleEndian.Uint16(src))
				} else {
					v = uint32(binary.BigEndian.Uint16(src))
				}
			case 1:
				// 8-bit indexed/grayscale is not a TrueColor visual. Keep the
				// value as a gray level rather than failing the whole capture;
				// PseudoColor desktops are rare on the target platform.
				v = uint32(src[0])
				if redMask == 0 {
					redMask, greenMask, blueMask = 0xff, 0xff, 0xff
				}
			}
			d := dst[x*4:]
			d[0] = x11MaskTo8(v, redMask)
			d[1] = x11MaskTo8(v, greenMask)
			d[2] = x11MaskTo8(v, blueMask)
			d[3] = 0xff
		}
	}
	return img, nil
}

// x11MaskTo8 scales the bits selected by mask to a full 0..255 channel value.
func x11MaskTo8(v, mask uint32) uint8 {
	if mask == 0 {
		return 0
	}
	shift := uint(bits.TrailingZeros32(mask))
	max := mask >> shift
	if max == 0 {
		return 0
	}
	val := (v & mask) >> shift
	return uint8((val*0xff + max/2) / max)
}
