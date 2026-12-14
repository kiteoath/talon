package mcp

// Streamable HTTP transport tests: routing, JSON/SSE framing, batch handling,
// body limit, loopback validation and graceful shutdown.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func newHTTPTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	f := newFakeHub(t)
	ts := httptest.NewServer(NewHTTPHandler(f.serverFor(t, nil)))
	t.Cleanup(ts.Close)
	return ts
}

func postMCP(t *testing.T, url, body, accept string) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url+"/mcp", strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /mcp: %v", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp.StatusCode, resp.Header, data
}

func decodeObject(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("response is not a JSON object: %v :: %q", err, data)
	}
	return out
}

func rpcErrorCode(t *testing.T, resp map[string]any) int {
	t.Helper()
	rpcErr, ok := resp["error"].(map[string]any)
	if !ok {
		t.Fatalf("response has no error object: %v", resp)
	}
	return intOf(rpcErr["code"])
}

func ssePayloads(t *testing.T, body string) []map[string]any {
	t.Helper()
	var events []string
	for _, line := range strings.Split(body, "\n") {
		if line == "event: message" {
			events = append(events, "")
			continue
		}
		if strings.HasPrefix(line, "data: ") && len(events) > 0 {
			events[len(events)-1] = strings.TrimPrefix(line, "data: ")
		}
	}
	out := make([]map[string]any, 0, len(events))
	for _, event := range events {
		var msg map[string]any
		if err := json.Unmarshal([]byte(event), &msg); err != nil {
			t.Fatalf("SSE data is not JSON: %v :: %q", err, event)
		}
		out = append(out, msg)
	}
	if len(out) == 0 {
		t.Fatalf("no event: message frames in %q", body)
	}
	return out
}

func TestValidateLoopbackAddr(t *testing.T) {
	valid := []string{
		"127.0.0.1:18791",
		"127.0.0.1:0",
		"[::1]:18791",
		"localhost:18791",
		"LOCALHOST:18791",
	}
	for _, addr := range valid {
		if got, err := ValidateLoopbackAddr(addr); err != nil || got != addr {
			t.Errorf("ValidateLoopbackAddr(%q) = %q, %v; want accepted", addr, got, err)
		}
	}

	invalid := []string{
		"",
		":18791",
		"0.0.0.0:18791",
		"[::]:18791",
		"192.168.1.10:18791",
		"example.com:18791",
		"127.0.0.1",
		"localhost:port",
		"localhost:70000",
	}
	for _, addr := range invalid {
		if got, err := ValidateLoopbackAddr(addr); err == nil {
			t.Errorf("ValidateLoopbackAddr(%q) = %q, nil; want rejection", addr, got)
		}
	}
}

func TestHTTPInitializeAndToolCall(t *testing.T) {
	ts := newHTTPTestServer(t)

	status, headers, body := postMCP(t, ts.URL,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		"application/json")
	if status != http.StatusOK {
		t.Fatalf("initialize status = %d, body=%s", status, body)
	}
	if ct := headers.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("initialize Content-Type = %q", ct)
	}
	init := decodeObject(t, body)
	result, _ := init["result"].(map[string]any)
	if got := stringOf(result["protocolVersion"]); got != ProtocolVersion {
		t.Fatalf("protocolVersion = %q, want %q", got, ProtocolVersion)
	}

	status, _, body = postMCP(t, ts.URL,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"talon_nodes","arguments":{}}}`,
		"")
	if status != http.StatusOK {
		t.Fatalf("tools/call status = %d, body=%s", status, body)
	}
	call := decodeObject(t, body)
	res, _ := call["result"].(map[string]any)
	if res == nil || res["isError"] == true {
		t.Fatalf("talon_nodes result = %v", call)
	}
	content, _ := res["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("talon_nodes returned no content: %v", res)
	}
	first, _ := content[0].(map[string]any)
	if !strings.Contains(stringOf(first["text"]), `"id":"local"`) {
		t.Fatalf("talon_nodes text = %q", first["text"])
	}
}

func TestHTTPEventStream(t *testing.T) {
	ts := newHTTPTestServer(t)

	status, headers, body := postMCP(t, ts.URL,
		`{"jsonrpc":"2.0","id":9,"method":"ping"}`,
		"application/json, text/event-stream")
	if status != http.StatusOK {
		t.Fatalf("SSE status = %d, body=%s", status, body)
	}
	if ct := headers.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("SSE Content-Type = %q", ct)
	}
	if !strings.Contains(string(body), "event: message\n") {
		t.Fatalf("SSE body lacks event: message: %q", body)
	}
	msgs := ssePayloads(t, string(body))
	if len(msgs) != 1 || intOf(msgs[0]["id"]) != 9 {
		t.Fatalf("SSE payloads = %v", msgs)
	}
}

func TestHTTPBatch(t *testing.T) {
	ts := newHTTPTestServer(t)

	batch := `[
		{"jsonrpc":"2.0","id":1,"method":"ping"},
		{"jsonrpc":"2.0","method":"notifications/initialized","params":{}},
		{"jsonrpc":"2.0","id":"two","method":"tools/list"}
	]`
	status, _, body := postMCP(t, ts.URL, batch, "application/json")
	if status != http.StatusOK {
		t.Fatalf("batch status = %d, body=%s", status, body)
	}
	var responses []map[string]any
	if err := json.Unmarshal(body, &responses); err != nil {
		t.Fatalf("batch response is not an array: %v :: %q", err, body)
	}
	if len(responses) != 2 {
		t.Fatalf("batch responses = %d, want 2 (notification omitted): %v", len(responses), responses)
	}
	if intOf(responses[0]["id"]) != 1 || stringOf(responses[1]["id"]) != "two" {
		t.Fatalf("batch ids = %v", responses)
	}

	// Same batch over SSE: one event per response, still an array-shaped result
	// only over the JSON path. SSE emits each response as its own message.
	status, headers, body := postMCP(t, ts.URL, batch, "text/event-stream")
	if status != http.StatusOK || !strings.HasPrefix(headers.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("SSE batch status=%d ct=%q", status, headers.Get("Content-Type"))
	}
	if msgs := ssePayloads(t, string(body)); len(msgs) != 2 {
		t.Fatalf("SSE batch events = %d, want 2: %v", len(msgs), msgs)
	}

	// A batch of only notifications gets no response at all.
	status, _, body = postMCP(t, ts.URL,
		`[{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}]`, "application/json")
	if status != http.StatusAccepted || len(bytes.TrimSpace(body)) != 0 {
		t.Fatalf("notification-only batch status=%d body=%q", status, body)
	}
}

func TestHTTPRoutingAndErrors(t *testing.T) {
	ts := newHTTPTestServer(t)

	// GET /mcp is 405 with Allow: POST.
	resp, err := http.Get(ts.URL + "/mcp")
	if err != nil {
		t.Fatalf("GET /mcp: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != "POST" {
		t.Fatalf("GET /mcp status=%d allow=%q", resp.StatusCode, resp.Header.Get("Allow"))
	}

	// Other paths are 404, even with POST or a trailing slash.
	for _, path := range []string{"/", "/mcp/", "/other"} {
		resp, err := http.Post(ts.URL+path, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("POST %s status = %d, want 404", path, resp.StatusCode)
		}
	}

	// Malformed JSON is a JSON-RPC parse error over HTTP 200.
	status, _, body := postMCP(t, ts.URL, `{not json`, "application/json")
	if status != http.StatusOK {
		t.Fatalf("parse error status = %d, want 200", status)
	}
	if code := rpcErrorCode(t, decodeObject(t, body)); code != -32700 {
		t.Fatalf("parse error code = %d, want -32700", code)
	}

	// Unknown method and bad params are JSON-RPC errors over HTTP 200.
	status, _, body = postMCP(t, ts.URL, `{"jsonrpc":"2.0","id":3,"method":"no/such"}`, "application/json")
	if status != http.StatusOK {
		t.Fatalf("unknown method status = %d", status)
	}
	if code := rpcErrorCode(t, decodeObject(t, body)); code != -32601 {
		t.Fatalf("unknown method code = %d, want -32601", code)
	}
	status, _, body = postMCP(t, ts.URL,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"arguments":{}}}`, "application/json")
	if status != http.StatusOK {
		t.Fatalf("bad params status = %d", status)
	}
	if code := rpcErrorCode(t, decodeObject(t, body)); code != -32602 {
		t.Fatalf("bad params code = %d, want -32602", code)
	}

	// Syntactically valid but not an object/batch is Invalid Request.
	status, _, body = postMCP(t, ts.URL, `123`, "application/json")
	if status != http.StatusOK {
		t.Fatalf("invalid request status = %d", status)
	}
	if code := rpcErrorCode(t, decodeObject(t, body)); code != -32600 {
		t.Fatalf("invalid request code = %d, want -32600", code)
	}
}

func TestHTTPBodyLimit(t *testing.T) {
	ts := newHTTPTestServer(t)

	huge := strings.Repeat(" ", MaxHTTPBody+1)
	status, _, body := postMCP(t, ts.URL, huge, "application/json")
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413 (body=%q)", status, body)
	}
}

func TestHTTPConcurrentCalls(t *testing.T) {
	ts := newHTTPTestServer(t)

	const n = 10
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, err := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(
				`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"talon_exec","arguments":{"host":"local","command":"echo hi"}}}`))
			if err != nil {
				errs <- err
				return
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				errs <- err
				return
			}
			defer resp.Body.Close()
			data, _ := io.ReadAll(resp.Body)
			var msg map[string]any
			if err := json.Unmarshal(data, &msg); err != nil {
				errs <- err
				return
			}
			if resp.StatusCode != http.StatusOK || msg["result"] == nil {
				errs <- io.ErrUnexpectedEOF
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent call failed: %v", err)
	}
}

func TestServeHTTPGracefulShutdown(t *testing.T) {
	f := newFakeHub(t)
	s := f.serverFor(t, nil)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ServeHTTP(ctx, ln, s) }()

	// Wait until the server answers before asking it to stop.
	url := "http://" + ln.Addr().String() + "/mcp"
	deadline := time.Now().Add(2 * time.Second)
	for {
		resp, err := http.Post(url, "application/json",
			strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		if err == nil {
			resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("server never became ready: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServeHTTP returned %v, want nil after graceful shutdown", err)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("ServeHTTP did not return within the 5s shutdown window")
	}
}
