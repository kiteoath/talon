package executor

import (
	"bytes"
	"testing"
)

// GBK 编码的「冰糖小丸子」（中文 Windows ACP=936 下 hostname.exe 的输出）。
var gbkHostname = []byte{0xB1, 0xF9, 0xCC, 0xC7, 0xD0, 0xA1, 0xCD, 0xE8, 0xD7, 0xD3}

func TestANSIDecoderGBK(t *testing.T) {
	d := newANSIDecoder(936)
	got := append(d.Write(gbkHostname), d.Flush()...)
	if string(got) != "冰糖小丸子" {
		t.Fatalf("got %q, want %q", got, "冰糖小丸子")
	}
	if bytes.Contains(got, []byte("\uFFFD")) {
		t.Fatalf("output contains U+FFFD: %q", got)
	}
}

func TestANSIDecoderSplitEverywhere(t *testing.T) {
	want := "冰糖小丸子\r\n"
	src := append(append([]byte(nil), gbkHostname...), '\r', '\n')

	for cut := 1; cut < len(src); cut++ {
		d := newANSIDecoder(936)
		var out []byte
		out = append(out, d.Write(src[:cut])...)
		// 切在双字节中间时，第一段不能吐出半个字符或替换符。
		if bytes.Contains(out, []byte("\uFFFD")) {
			t.Fatalf("cut %d: partial output contains U+FFFD: %q", cut, out)
		}
		out = append(out, d.Write(src[cut:])...)
		out = append(out, d.Flush()...)
		if string(out) != want {
			t.Fatalf("cut %d: got %q, want %q", cut, out, want)
		}
		if bytes.Contains(out, []byte("\uFFFD")) {
			t.Fatalf("cut %d: output contains U+FFFD: %q", cut, out)
		}
	}
}

func TestANSIDecoderByteByByte(t *testing.T) {
	d := newANSIDecoder(936)
	var out []byte
	for i := range gbkHostname {
		chunk := d.Write(gbkHostname[i : i+1])
		if bytes.Contains(chunk, []byte("\uFFFD")) {
			t.Fatalf("byte %d: chunk contains U+FFFD: %q", i, chunk)
		}
		// Write 只能吐出完整的 UTF-8 字符，不能把半个字符发出去。
		if !isCompleteUTF8(chunk) {
			t.Fatalf("byte %d: incomplete UTF-8 emitted: % x", i, chunk)
		}
		out = append(out, chunk...)
	}
	out = append(out, d.Flush()...)
	if string(out) != "冰糖小丸子" {
		t.Fatalf("got %q, want %q", out, "冰糖小丸子")
	}
	if bytes.Contains(out, []byte("\uFFFD")) {
		t.Fatalf("output contains U+FFFD: %q", out)
	}
}

func TestANSIDecoderASCIIUnchanged(t *testing.T) {
	d := newANSIDecoder(936)
	src := []byte("hello world\r\n\x00\x7f")
	got := append(d.Write(src), d.Flush()...)
	if !bytes.Equal(got, src) {
		t.Fatalf("got % x, want % x", got, src)
	}
}

func TestANSIDecoderUTF8NoConversion(t *testing.T) {
	// ACP=65001 时输出本来就是 UTF-8，必须逐字节直通（即使内容不是合法 UTF-8）。
	d := newANSIDecoder(65001)
	got := append(d.Write(gbkHostname), d.Flush()...)
	if !bytes.Equal(got, gbkHostname) {
		t.Fatalf("ACP=65001 converted bytes: got % x, want % x", got, gbkHostname)
	}

	utf8Text := []byte("冰糖小丸子\r\n")
	d2 := newANSIDecoder(65001)
	got2 := append(d2.Write(utf8Text), d2.Flush()...)
	if !bytes.Equal(got2, utf8Text) {
		t.Fatalf("ACP=65001 altered UTF-8: got %q, want %q", got2, utf8Text)
	}
}

func TestANSIDecoderZeroCodePagePassthrough(t *testing.T) {
	d := newANSIDecoder(0)
	got := append(d.Write(gbkHostname), d.Flush()...)
	if !bytes.Equal(got, gbkHostname) {
		t.Fatalf("codepage 0 converted bytes: got % x, want % x", got, gbkHostname)
	}
}

func TestNamedWriterStreamsDecodedChunks(t *testing.T) {
	var chunks []Chunk
	w := &writerSet{sink: func(c Chunk) { chunks = append(chunks, c) }}
	nw := namedWriter{stream: "stdout", set: w, dec: newANSIDecoder(936)}

	// 故意在双字节中间切开喂给 writer。
	if _, err := nw.Write(gbkHostname[:3]); err != nil {
		t.Fatal(err)
	}
	if _, err := nw.Write(gbkHostname[3:]); err != nil {
		t.Fatal(err)
	}
	var out []byte
	for _, c := range chunks {
		out = append(out, c.Data...)
	}
	if string(out) != "冰糖小丸子" {
		t.Fatalf("got %q, want %q", out, "冰糖小丸子")
	}
	for _, c := range chunks {
		if c.Stream != "stdout" {
			t.Fatalf("unexpected stream %q", c.Stream)
		}
		if !isCompleteUTF8(c.Data) {
			t.Fatalf("chunk is not complete UTF-8: % x", c.Data)
		}
	}
}

func isCompleteUTF8(b []byte) bool {
	for len(b) > 0 {
		if b[0] < 0x80 {
			b = b[1:]
			continue
		}
		var n int
		switch {
		case b[0]&0xE0 == 0xC0:
			n = 2
		case b[0]&0xF0 == 0xE0:
			n = 3
		case b[0]&0xF8 == 0xF0:
			n = 4
		default:
			return false
		}
		if len(b) < n {
			return false
		}
		b = b[n:]
	}
	return true
}
