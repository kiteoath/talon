package main

// SSE parsing and the streaming side of `talon exec --stream`.
//
// The hub's POST /invoke/stream speaks Server-Sent Events. The parser handles
// line framing, multi-line data and the blank-line separator, and skips event
// names it does not recognise. The stream consumer below maps `start`, `data`,
// `exit` and `error` onto terminal/byte-stream behavior.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"talon/internal/mcp"
)

// readSSE reads SSE frames from r and calls cb with the frame's event name and
// its data payload. Multiple `data:` lines are joined with "\n" as required by
// the SSE specification. Comment lines (starting with ':') and unknown fields
// are ignored, and event names this client does not know are skipped without
// error. A frame with no `event:` field is delivered as "message" (the SSE
// default), which callers may also ignore.
//
// CRLF and LF line endings are both accepted. EOF is a normal end of input.
// Per the SSE spec an event that is still incomplete at EOF is discarded: a
// frame is only dispatched after its terminating blank line.
func readSSE(r io.Reader, cb func(event string, data []byte) error) error {
	if r == nil {
		return nil
	}
	br := bufio.NewReader(r)

	var event string
	var data []string

	dispatch := func() error {
		// An event with no data field is not dispatched (SSE spec §9.2.6).
		if len(data) == 0 {
			event = ""
			return nil
		}
		name := event
		if name == "" {
			name = "message"
		}
		payload := []byte(strings.Join(data, "\n"))
		event = ""
		data = data[:0]
		switch name {
		case "message", "start", "data", "exit", "error":
			// Events this client understands.
		default:
			// Unknown event names are ignored rather than treated as a
			// protocol failure.
			return nil
		}
		if cb == nil {
			return nil
		}
		return cb(name, payload)
	}

	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			// Strip the line terminator. bufio.Reader can return a final
			// partial line together with io.EOF, so this also covers a file
			// that does not end in a newline.
			line = strings.TrimSuffix(line, "\n")
			line = strings.TrimSuffix(line, "\r")

			switch {
			case line == "":
				if derr := dispatch(); derr != nil {
					return derr
				}
			case strings.HasPrefix(line, ":"):
				// Comment / keep-alive; ignore.
			default:
				field, value := line, ""
				if i := strings.IndexByte(line, ':'); i >= 0 {
					field = line[:i]
					value = line[i+1:]
					// A single leading space after the colon is part of the
					// framing, not the value (SSE spec §9.2.6).
					if strings.HasPrefix(value, " ") {
						value = value[1:]
					}
				}
				switch field {
				case "event":
					event = value
				case "data":
					data = append(data, value)
				default:
					// id, retry and unknown fields carry no meaning here.
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// execStreamStart is the `start` event payload.
type execStreamStart struct {
	ExecID string `json:"exec_id"`
}

// execStreamData is the `data` event payload. Chunk is base64 of the raw bytes.
type execStreamData struct {
	Stream string `json:"stream"`
	Chunk  string `json:"chunk"`
}

// execStreamExit is the `exit` event payload.
type execStreamExit struct {
	Code       int   `json:"code"`
	DurationMS int64 `json:"duration_ms"`
}

// execStreamError is the `error` event payload.
type execStreamError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// errExecStreamDone stops readSSE once the terminal frame (exit or error) has
// been consumed. The server closes the response right after that frame; not
// waiting for EOF keeps Ctrl+C and pipe teardown from blocking on a lingering
// connection.
var errExecStreamDone = errors.New("exec stream complete")

// runExecStream performs POST /invoke/stream and writes decoded stdout/stderr
// bytes straight to os.Stdout/os.Stderr. It returns the remote exit code, 1 for
// transport/protocol failures, and 130 when interrupted by Ctrl+C.
func runExecStream(hubURL, token string, body map[string]any, timeout time.Duration) int {
	payload, err := json.Marshal(body)
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon exec: cannot encode request: %v\n", err)
		return 1
	}

	parent := context.Background()
	if timeout > 0 {
		requestTimeout := timeout + execRequestMargin
		if requestTimeout < timeout { // saturate instead of wrapping negative
			requestTimeout = timeout
		}
		var cancel context.CancelFunc
		parent, cancel = context.WithTimeout(parent, requestTimeout)
		defer cancel()
	}
	// NotifyContext closes the HTTP connection when Ctrl+C arrives; stop
	// unregisters the handler and lets the signal goroutine exit, so no
	// goroutine outlives this call.
	ctx, stop := signal.NotifyContext(parent, os.Interrupt)
	defer stop()

	client := mcp.NewClient(hubURL, token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, client.Base+"/invoke/stream", bytes.NewReader(payload))
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon exec: cannot create stream request: %v\n", err)
		return 1
	}
	req.Header.Set("Authorization", "Bearer "+client.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")

	httpClient := client.HTTP
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return reportExecStreamContext(ctx.Err())
		}
		return reportExecError(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return reportExecStreamHTTPError(resp)
	}

	var (
		exitSeen   bool
		exitCode   int
		streamCode string
		streamMsg  string
	)
	readErr := readSSE(resp.Body, func(event string, data []byte) error {
		switch event {
		case "start":
			// The exec id is informational for a one-shot pipeline; there is
			// nothing to print without making the byte stream dirty.
			var start execStreamStart
			_ = json.Unmarshal(data, &start)
		case "data":
			var ev execStreamData
			if err := json.Unmarshal(data, &ev); err != nil {
				return fmt.Errorf("invalid data event: %w", err)
			}
			chunk, err := base64.StdEncoding.DecodeString(ev.Chunk)
			if err != nil {
				return fmt.Errorf("invalid base64 in data event: %w", err)
			}
			switch ev.Stream {
			case "stdout":
				_, err = os.Stdout.Write(chunk)
			case "stderr":
				_, err = os.Stderr.Write(chunk)
			default:
				// The protocol defines only stdout/stderr. Ignore unknown
				// stream names rather than corrupting the output pipes.
				return nil
			}
			if err != nil {
				return fmt.Errorf("cannot write %s: %w", ev.Stream, err)
			}
		case "exit":
			var ev execStreamExit
			if err := json.Unmarshal(data, &ev); err != nil {
				return fmt.Errorf("invalid exit event: %w", err)
			}
			exitSeen = true
			exitCode = ev.Code
			return errExecStreamDone
		case "error":
			var ev execStreamError
			_ = json.Unmarshal(data, &ev)
			streamCode = strings.TrimSpace(ev.Code)
			streamMsg = strings.TrimSpace(ev.Message)
			if streamCode == "" {
				streamCode = "INTERNAL"
			}
			if streamMsg == "" {
				streamMsg = strings.TrimSpace(string(data))
			}
			return errExecStreamDone
		default:
			// Unknown event types are ignored by design; the parser itself
			// does not treat them as errors.
		}
		return nil
	})

	if errors.Is(readErr, errExecStreamDone) {
		readErr = nil
	}
	if readErr != nil {
		if ctx.Err() != nil {
			return reportExecStreamContext(ctx.Err())
		}
		fmt.Fprintf(os.Stderr, "talon exec: stream interrupted: %v\n", readErr)
		return 1
	}
	if streamCode != "" || streamMsg != "" {
		if streamMsg == "" {
			streamMsg = "stream error"
		}
		fmt.Fprintf(os.Stderr, "talon exec: %s: %s\n", streamCode, streamMsg)
		return 1
	}
	if exitSeen {
		return exitCode
	}

	// EOF without a terminal frame: the connection dropped before the hub
	// could report an exit code.
	if ctx.Err() != nil {
		return reportExecStreamContext(ctx.Err())
	}
	fmt.Fprintln(os.Stderr, "talon exec: stream ended before exit event")
	return 1
}

// reportExecStreamContext maps the stream request's context error to the CLI's
// exit codes: Ctrl+C is 130, a client deadline is a transport failure (1).
func reportExecStreamContext(err error) int {
	switch {
	case errors.Is(err, context.Canceled):
		fmt.Fprintln(os.Stderr, "talon exec: interrupted")
		return 130
	case errors.Is(err, context.DeadlineExceeded):
		fmt.Fprintln(os.Stderr, "talon exec: HUB_UNREACHABLE: request deadline exceeded")
		return 1
	default:
		fmt.Fprintf(os.Stderr, "talon exec: HUB_UNREACHABLE: %v\n", err)
		return 1
	}
}

// reportExecStreamHTTPError handles errors the hub returns before switching to
// text/event-stream (bad body, auth failure, unknown node, ...). Those use the
// same flat/nested JSON error shapes as the rest of the management API.
func reportExecStreamHTTPError(resp *http.Response) int {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	var obj map[string]any
	_ = json.Unmarshal(raw, &obj)

	code := execStringValue(obj, "code")
	message := execStringValue(obj, "message")
	if nested, ok := obj["error"].(map[string]any); ok {
		if code == "" {
			code = execStringValue(nested, "code")
		}
		if message == "" {
			message = execStringValue(nested, "message")
		}
	}
	if resp.StatusCode == http.StatusUnauthorized {
		code = "UNAUTHORIZED"
	}
	if code == "" {
		code = fmt.Sprintf("HTTP_%d", resp.StatusCode)
	}
	if message == "" {
		message = strings.TrimSpace(string(raw))
	}
	if message == "" {
		message = fmt.Sprintf("hub returned HTTP %d", resp.StatusCode)
	}
	fmt.Fprintf(os.Stderr, "talon exec: %s: %s\n", code, message)
	return 1
}
