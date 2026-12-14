package executor

import (
	"context"
	"errors"
	"time"
)

// shellExecPTY runs a shell.exec request inside a pseudo terminal.
//
// p.TimeoutMS defaults to no timeout here (unlike the one-shot path, whose
// default is 30s) because interactive sessions are expected to live until the
// caller sends "exit" or a KILL/TERM signal. An explicit positive timeout
// still applies.
func shellExecPTY(ctx context.Context, p ShellParams, sink func(Chunk)) (Result, error) {
	start := time.Now()

	runCtx := ctx
	cancel := func() {}
	// PTY calls default to no timeout, but exec_timeout_seconds is an upper
	// bound and still applies when configured.
	timeout := policyTimeout(ctx, time.Duration(p.TimeoutMS)*time.Millisecond, 0)
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()

	sess, err := StartPTY(runCtx, p)
	if err != nil {
		writeExecutorError(sink, err)
		return Result{ExitCode: 1, DurationMS: elapsed(start)}, err
	}
	defer sess.Close()

	if in := ptyInputFromContext(ctx); in != nil {
		in.Bind(sess)
		defer in.Exit()
	}

	// Read continuously: PTY output is forwarded exactly as it arrives, with
	// no line buffering and no interpretation of ANSI/CRLF.
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 32<<10)
		for {
			n, rerr := sess.Read(buf)
			if n > 0 && sink != nil {
				data := append([]byte(nil), buf[:n]...)
				sink(Chunk{Stream: "stdout", Data: data})
			}
			if rerr != nil {
				return
			}
		}
	}()

	code, waitErr := sess.Wait()
	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		// ConPTY normally closes the output pipe when the console closes; if a
		// platform keeps a read blocked, force it so this function cannot hang.
		_ = sess.Close()
		<-readDone
	}

	res := Result{ExitCode: code, DurationMS: elapsed(start)}
	switch {
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		res.TimedOut = true
		res.ExitCode = 124
		return res, nil
	case ctx.Err() != nil:
		res.ExitCode = 130
		return res, ctx.Err()
	case waitErr != nil:
		res.ExitCode = 1
		writeExecutorError(sink, waitErr)
		return res, waitErr
	}
	if res.ExitCode < 0 {
		res.ExitCode = 1
	}
	return res, nil
}
