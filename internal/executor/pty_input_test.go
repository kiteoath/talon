package executor

import (
	"bytes"
	"fmt"
	"testing"
)

type fakeResizableWriter struct {
	buf     bytes.Buffer
	resizes []string
}

func (f *fakeResizableWriter) Write(p []byte) (int, error) { return f.buf.Write(p) }
func (f *fakeResizableWriter) Resize(cols, rows int) error {
	f.resizes = append(f.resizes, fmt.Sprintf("%dx%d", cols, rows))
	return nil
}

func TestPTYInputBuffersInputAndResizeUntilBind(t *testing.T) {
	in := NewPTYInput()
	if err := in.Write([]byte("echo hi\n")); err != nil {
		t.Fatalf("Write before Bind: %v", err)
	}
	if err := in.Resize(100, 40); err != nil {
		t.Fatalf("Resize before Bind: %v", err)
	}
	w := &fakeResizableWriter{}
	in.Bind(w)
	if got := w.buf.String(); got != "echo hi\n" {
		t.Fatalf("buffered input = %q", got)
	}
	if len(w.resizes) != 1 || w.resizes[0] != "100x40" {
		t.Fatalf("pending resize not applied: %v", w.resizes)
	}

	if err := in.Resize(120, 30); err != nil {
		t.Fatalf("Resize after Bind: %v", err)
	}
	if len(w.resizes) != 2 || w.resizes[1] != "120x30" {
		t.Fatalf("resize after Bind = %v", w.resizes)
	}

	in.Exit()
	if err := in.Write([]byte("x")); err != ErrPTYExited {
		t.Fatalf("Write after Exit = %v, want ErrPTYExited", err)
	}
	if err := in.Resize(80, 24); err != ErrPTYExited {
		t.Fatalf("Resize after Exit = %v, want ErrPTYExited", err)
	}
}
