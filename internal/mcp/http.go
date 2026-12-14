package mcp

// Streamable HTTP transport (MCP.md §2/§7): one endpoint, POST /mcp. The
// transport only owns HTTP concerns (routing, size limit, SSE framing,
// shutdown); every JSON-RPC message goes through Server.Handle so stdio and
// HTTP share dispatch, tools and error mapping byte-for-byte.
//
// Server itself is safe for concurrent use: Config, tools and byName are
// immutable after New, Client's Base/Token are immutable, and net/http.Client
// is documented as safe for concurrent use. Tool handlers only touch maps they
// allocate per call.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// MaxHTTPBody is the request-body limit for POST /mcp (8 MiB).
const MaxHTTPBody = 8 << 20

const (
	httpReadHeaderTimeout = 10 * time.Second
	httpIdleTimeout       = 2 * time.Minute
	httpShutdownTimeout   = 5 * time.Second
)

// NewHTTPHandler returns the Streamable HTTP handler for s. It is safe to
// serve any number of concurrent requests.
func NewHTTPHandler(s *Server) http.Handler {
	return &httpHandler{srv: s}
}

type httpHandler struct {
	srv *Server
}

func (h *httpHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Contract: a single endpoint. Everything else is 404, including paths
	// that merely look similar (/mcp/, /mcp/v1).
	if r.URL.Path != "/mcp" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed; use POST /mcp", http.StatusMethodNotAllowed)
		return
	}

	// MaxBytesReader also stops a lying Content-Length and makes the server
	// close the connection instead of draining a huge body.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxHTTPBody))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body exceeds 8 MiB", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "cannot read request body", http.StatusBadRequest)
		return
	}

	h.serveRPC(w, r, body)
}

// serveRPC decodes one JSON-RPC message or a batch and writes the responses.
// JSON-RPC level failures are always HTTP 200 (MCP.md §2).
func (h *httpHandler) serveRPC(w http.ResponseWriter, r *http.Request, body []byte) {
	trimmed := bytes.TrimSpace(body)

	var responses []*rpcResponse
	batch := false
	switch {
	case len(trimmed) == 0 || !json.Valid(trimmed):
		responses = []*rpcResponse{rpcFailure(nil, -32700, "Parse error")}
	case trimmed[0] == '[':
		batch = true
		responses = handleBatch(r.Context(), h.srv, trimmed)
	case trimmed[0] == '{':
		if resp := h.srv.Handle(r.Context(), trimmed); resp != nil {
			responses = append(responses, resp)
		}
	default:
		// Syntactically valid JSON but not a JSON-RPC object or batch.
		responses = []*rpcResponse{rpcFailure(nil, -32600, "Invalid Request")}
	}

	writeRPCResponses(w, r, responses, batch)
}

// handleBatch processes a JSON-RPC batch in order. Notifications produce no
// entry, so a batch of only notifications yields an empty slice (HTTP 202).
func handleBatch(ctx context.Context, s *Server, body []byte) []*rpcResponse {
	var items []json.RawMessage
	if err := json.Unmarshal(body, &items); err != nil {
		return []*rpcResponse{rpcFailure(nil, -32700, "Parse error")}
	}
	if len(items) == 0 {
		// JSON-RPC 2.0: an empty batch is one Invalid Request *object*, not
		// an empty array.
		return []*rpcResponse{rpcFailure(nil, -32600, "Invalid Request")}
	}

	out := make([]*rpcResponse, 0, len(items))
	for _, item := range items {
		item = bytes.TrimSpace(item)
		// A non-object element is valid JSON but an invalid JSON-RPC
		// message; Server.Handle would report -32700 for it, so screen it
		// here to keep the batch error code correct.
		if len(item) == 0 || item[0] != '{' {
			out = append(out, rpcFailure(nil, -32600, "Invalid Request"))
			continue
		}
		if resp := s.Handle(ctx, item); resp != nil {
			out = append(out, resp)
		}
	}
	return out
}

func writeRPCResponses(w http.ResponseWriter, r *http.Request, responses []*rpcResponse, batch bool) {
	if len(responses) == 0 {
		// All notifications, no JSON-RPC response. MCP Streamable HTTP uses
		// 202 Accepted with an empty body.
		w.WriteHeader(http.StatusAccepted)
		return
	}

	if wantsEventStream(r) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		for _, resp := range responses {
			data, err := json.Marshal(resp)
			if err != nil {
				continue
			}
			// One event per JSON-RPC response, data is exactly one line
			// (json.Marshal never emits a raw newline).
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", data)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		return
	}

	var payload any = responses[0]
	if batch {
		payload = responses
	}
	data, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, "cannot encode JSON-RPC response", http.StatusInternalServerError)
		return
	}
	data = append(data, '\n')
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// wantsEventStream reports whether the client explicitly accepts SSE. A plain
// Accept: */* stays on the JSON path (MCP.md §2).
func wantsEventStream(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept"), ",") {
		mediaType := strings.TrimSpace(strings.SplitN(part, ";", 2)[0])
		if strings.EqualFold(mediaType, "text/event-stream") {
			return true
		}
	}
	return false
}

// ValidateLoopbackAddr validates a --http listen address. Only 127.0.0.1,
// [::1] and localhost are allowed; 0.0.0.0, :: and an empty host are refused
// (MCP.md §7). A port is required; port 0 asks the OS for a free port.
func ValidateLoopbackAddr(addr string) (string, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", errors.New("address is empty")
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("invalid listen address %q: %w", addr, err)
	}
	if strings.TrimSpace(port) == "" {
		return "", fmt.Errorf("invalid listen address %q: missing port", addr)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return "", fmt.Errorf("invalid listen address %q: bad port", addr)
	}
	switch strings.ToLower(host) {
	case "127.0.0.1", "::1", "localhost":
		return addr, nil
	default:
		if host == "" {
			return "", errors.New("host is empty; use 127.0.0.1:<port>, [::1]:<port> or localhost:<port>")
		}
		return "", fmt.Errorf("host %q is not loopback", host)
	}
}

// HTTPEndpoint formats a listener address as the MCP endpoint URL. It uses the
// actual bound address, so port 0 is reported with the port the OS chose.
func HTTPEndpoint(addr net.Addr) string {
	host, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		return "http://" + addr.String() + "/mcp"
	}
	return "http://" + net.JoinHostPort(host, port) + "/mcp"
}

// ServeHTTP serves MCP over HTTP until ctx is canceled, then gracefully shuts
// down within 5 seconds. The caller is responsible for creating the listener,
// validating that it is loopback, and announcing the endpoint.
func ServeHTTP(ctx context.Context, ln net.Listener, s *Server) error {
	srv := &http.Server{
		Handler:           NewHTTPHandler(s),
		ReadHeaderTimeout: httpReadHeaderTimeout,
		IdleTimeout:       httpIdleTimeout,
		MaxHeaderBytes:    1 << 20,
	}

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), httpShutdownTimeout)
		defer cancel()
		shutdownErr := srv.Shutdown(shutdownCtx)
		if shutdownErr != nil {
			// A tool call that ignored cancellation cannot block process
			// exit forever: close the listener and active connections.
			_ = srv.Close()
		}
		serveErr := <-errCh
		if shutdownErr != nil {
			return shutdownErr
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return serveErr
		}
		return nil
	}
}
