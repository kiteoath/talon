package executor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
)

// Errors returned by PTYInput when the caller tries to drive a session that
// cannot accept input.
var (
	// ErrNotPTY marks a shell.exec run that was not started with pty:true.
	ErrNotPTY = errors.New("shell.exec session is not a pty")
	// ErrPTYExited marks a pty session whose process has already exited.
	ErrPTYExited = errors.New("shell.exec pty session has exited")
)

// PTYInput routes input to one interactive session.
//
// The hub (local runs) or node (remote runs) creates a PTYInput before the
// executor starts, so input bytes that arrive before StartPTY has finished
// setting up the console are buffered instead of lost. StartPTY's shell path
// binds the real writer with Bind and marks the session finished with Exit.
type PTYInput struct {
	mu          sync.Mutex
	w           io.Writer
	pending     []byte
	exited      bool
	resize      func(cols, rows int) error
	pendingCols int
	pendingRows int
	hasResize   bool
}

// ptyResizer is optionally implemented by a PTYSession that can apply terminal
// dimensions (the Linux real-TTY session). Windows keeps its historical
// behaviour: an exec.resize frame is buffered but has no effect there.
type ptyResizer interface {
	Resize(cols, rows int) error
}

// NewPTYInput creates an input queue for one pty session.
func NewPTYInput() *PTYInput { return &PTYInput{} }

// Bind attaches the session writer and flushes anything buffered before the
// session became ready. Writes are serialized with the flush so ordering is
// preserved.
func (in *PTYInput) Bind(w io.Writer) {
	if in == nil {
		return
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.exited {
		return
	}
	in.w = w
	if r, ok := w.(ptyResizer); ok {
		in.resize = r.Resize
		if in.hasResize {
			_ = r.Resize(in.pendingCols, in.pendingRows)
			in.hasResize = false
		}
	}
	if len(in.pending) > 0 {
		_, _ = w.Write(in.pending)
		in.pending = nil
	}
}

// Write queues data until Bind has run, then writes it straight through.
func (in *PTYInput) Write(p []byte) error {
	if in == nil {
		return ErrNotPTY
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.exited {
		return ErrPTYExited
	}
	if in.w == nil {
		// Interactive clients can POST input immediately after /exec/start
		// returns, before ConPTY finished spawning. Keep that early input.
		in.pending = append(in.pending, p...)
		return nil
	}
	_, err := in.w.Write(p)
	return err
}

// Resize applies an exec.resize frame. Frames that arrive before StartPTY has
// bound the session are remembered and applied by Bind, so a resize sent
// immediately after /exec/start is not lost. Platforms without a resizer keep
// the request pending without error (historical Windows behaviour).
func (in *PTYInput) Resize(cols, rows int) error {
	if in == nil {
		return ErrNotPTY
	}
	if cols <= 0 || rows <= 0 {
		return errors.New("invalid pty size")
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.exited {
		return ErrPTYExited
	}
	if in.resize == nil {
		in.pendingCols, in.pendingRows = cols, rows
		in.hasResize = true
		return nil
	}
	return in.resize(cols, rows)
}

// Exit marks the session closed. Later writes report ErrPTYExited.
func (in *PTYInput) Exit() {
	if in == nil {
		return
	}
	in.mu.Lock()
	in.exited = true
	in.pending = nil
	in.w = nil
	in.resize = nil
	in.hasResize = false
	in.mu.Unlock()
}

type ptyInputContextKey struct{}

// WithPTYInput carries the session input queue through executor.Run without
// changing its signature.
func WithPTYInput(ctx context.Context, in *PTYInput) context.Context {
	return context.WithValue(ctx, ptyInputContextKey{}, in)
}

func ptyInputFromContext(ctx context.Context) *PTYInput {
	in, _ := ctx.Value(ptyInputContextKey{}).(*PTYInput)
	return in
}

// IsPTY reports whether raw shell.exec params request an interactive session.
func IsPTY(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var p ShellParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return false
	}
	return p.Pty
}
