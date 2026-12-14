package mcp

// stdio transport: one JSON-RPC 2.0 message per line. stdout is reserved for
// responses; all diagnostics go to the standard logger (a file when run through
// cmd/talon) or stderr.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
)

// Serve reads newline-delimited requests until stdin closes. Requests are
// handled concurrently (a long talon_exec must not block ping), but every
// response is written atomically under one mutex.
func Serve(ctx context.Context, in io.Reader, out io.Writer, srv *Server) error {
	reader := bufio.NewReaderSize(in, 64<<10)

	var wg sync.WaitGroup
	var writeMu sync.Mutex
	var writeErr error
	// Bounded concurrency keeps a pipelining client from spawning unbounded
	// goroutines; 32 matches the hub's per-node background process limit.
	sem := make(chan struct{}, 32)

	handle := func(line string) {
		defer wg.Done()
		defer func() { <-sem }()

		resp := srv.Handle(ctx, []byte(line))
		if resp == nil {
			return
		}
		data, err := json.Marshal(resp)
		if err != nil {
			return
		}
		data = append(data, '\n')

		writeMu.Lock()
		defer writeMu.Unlock()
		if writeErr != nil {
			return
		}
		if _, err := out.Write(data); err != nil {
			writeErr = err
		}
	}

	for {
		line, err := reader.ReadString('\n')
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			sem <- struct{}{}
			wg.Add(1)
			go handle(trimmed)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			wg.Wait()
			return err
		}
	}
	wg.Wait()
	return writeErr
}
