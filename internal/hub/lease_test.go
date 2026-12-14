package hub

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newLeaseTestHub(t *testing.T) (*Hub, *httptest.Server) {
	t.Helper()
	h := New(Config{DataDir: t.TempDir(), NodeToken: "test-token"})
	srv := httptest.NewServer(h.routes())
	t.Cleanup(srv.Close)
	return h, srv
}

func leaseRequest(t *testing.T, srv *httptest.Server, method, path, body string) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, srv.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer test-token")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s %s: bad JSON %q: %v", method, path, raw, err)
		}
	}
	return resp.StatusCode, out
}

func hasScreenLease(h *Hub) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.leaseForResourceLocked(leaseResourceScreen) != nil
}

func errorCode(t *testing.T, body map[string]any) string {
	t.Helper()
	e, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("missing nested error in %v", body)
	}
	code, _ := e["code"].(string)
	return code
}

func TestLeaseTTLBounds(t *testing.T) {
	_, srv := newLeaseTestHub(t)
	for _, ttl := range []int{4000, 2000000, -1} {
		status, body := leaseRequest(t, srv, http.MethodPost, "/lease",
			`{"resource":"screen","session":"s","ttl_ms":`+jsonNumber(ttl)+`}`)
		if status != http.StatusBadRequest {
			t.Fatalf("ttl %d: status=%d want 400 (%v)", ttl, status, body)
		}
		if got := errorCode(t, body); got != "INVALID_TTL" {
			t.Fatalf("ttl %d: code=%q want INVALID_TTL", ttl, got)
		}
	}
}

func jsonNumber(v int) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestLeaseIdempotentRenewAndDeleteOwnership(t *testing.T) {
	h, srv := newLeaseTestHub(t)

	status, first := leaseRequest(t, srv, http.MethodPost, "/lease",
		`{"resource":"screen","session":"owner","ttl_ms":5000}`)
	if status != http.StatusCreated {
		t.Fatalf("create status=%d body=%v", status, first)
	}
	id, _ := first["lease_id"].(string)
	if !strings.HasPrefix(id, "l_") {
		t.Fatalf("lease_id=%q", id)
	}

	// Another session cannot take or renew the screen lease.
	status, body := leaseRequest(t, srv, http.MethodPost, "/lease",
		`{"resource":"screen","session":"intruder","ttl_ms":300000}`)
	if status != http.StatusConflict || errorCode(t, body) != "LEASE_HELD" {
		t.Fatalf("conflict status=%d body=%v", status, body)
	}

	// Same session gets the same id.
	status, second := leaseRequest(t, srv, http.MethodPost, "/lease",
		`{"resource":"screen","session":"owner","ttl_ms":10000}`)
	if status != http.StatusCreated || second["lease_id"] != id {
		t.Fatalf("renew status=%d first=%v second=%v", status, first, second)
	}

	// Wrong session cannot delete it.
	status, _ = leaseRequest(t, srv, http.MethodDelete, "/lease/"+id+"?session=intruder", "")
	if status != http.StatusNotFound {
		t.Fatalf("foreign delete status=%d want 404", status)
	}
	if !hasScreenLease(h) {
		t.Fatal("foreign delete removed the lease")
	}

	// The owner can.
	status, body = leaseRequest(t, srv, http.MethodDelete, "/lease/"+id+"?session=owner", "")
	if status != http.StatusOK || body["ok"] != true {
		t.Fatalf("owner delete status=%d body=%v", status, body)
	}
	status, list := leaseRequest(t, srv, http.MethodGet, "/lease", "")
	if status != http.StatusOK || len(list["leases"].([]any)) != 0 {
		t.Fatalf("list after delete status=%d body=%v", status, list)
	}
}

func TestLeaseExpiryIsLazy(t *testing.T) {
	h, srv := newLeaseTestHub(t)
	status, body := leaseRequest(t, srv, http.MethodPost, "/lease",
		`{"resource":"screen","session":"owner","ttl_ms":5000}`)
	if status != http.StatusCreated {
		t.Fatalf("create status=%d body=%v", status, body)
	}
	id, _ := body["lease_id"].(string)

	h.mu.Lock()
	h.leases[id].expiresAt = time.Now().Add(-time.Second)
	h.mu.Unlock()

	status, list := leaseRequest(t, srv, http.MethodGet, "/lease", "")
	if status != http.StatusOK || len(list["leases"].([]any)) != 0 {
		t.Fatalf("expired lease still listed: status=%d body=%v", status, list)
	}

	// After expiry the resource is free for another session.
	status, body = leaseRequest(t, srv, http.MethodPost, "/lease",
		`{"resource":"screen","session":"other","ttl_ms":5000}`)
	if status != http.StatusCreated {
		t.Fatalf("post-expiry create status=%d body=%v", status, body)
	}
}

func TestGateInvokeLease(t *testing.T) {
	h, _ := newLeaseTestHub(t)

	// No holder: an automatic lease is created and released by the handler.
	req := &InvokeRequest{Action: "computer.act", Session: "main", Params: json.RawMessage(`{"action":"click"}`)}
	if err := h.gateInvokeLease(req); err != nil {
		t.Fatalf("no-holder gate: %v", err)
	}
	if req.autoLeaseID == "" || !hasScreenLease(h) {
		t.Fatal("automatic lease was not created")
	}
	h.releaseAutoLease(req)
	if hasScreenLease(h) {
		t.Fatal("automatic lease was not released")
	}

	// Explicit lease from one session accepts only that session.
	owner := &InvokeRequest{Action: "screen.snapshot", Session: "owner"}
	if err := h.gateInvokeLease(owner); err != nil {
		t.Fatalf("owner auto gate: %v", err)
	}
	id := owner.autoLeaseID
	owner.autoLeaseID = ""
	// Turn the automatic lease into an explicit one, as POST /lease would.
	h.mu.Lock()
	h.leases[id].auto = false
	h.mu.Unlock()

	withID := func(session string) *InvokeRequest {
		return &InvokeRequest{
			Action:  "computer.act",
			Session: session,
			Params:  json.RawMessage(`{"lease_id":"` + id + `"}`),
		}
	}
	ownerReq := withID("owner")
	if err := h.gateInvokeLease(ownerReq); err != nil {
		t.Fatalf("owner with lease_id: %v", err)
	}
	if strings.Contains(string(ownerReq.Params), "lease_id") {
		t.Fatalf("lease_id reached the dispatch params: %s", ownerReq.Params)
	}
	if err := h.gateInvokeLease(withID("intruder")); err == nil || err.Code != "LEASE_INVALID" {
		t.Fatalf("foreign lease: %v", err)
	}
	// A held screen lease blocks another session only when it omits lease_id.
	blocked := &InvokeRequest{Action: "computer.act", Session: "intruder"}
	if err := h.gateInvokeLease(blocked); err == nil || err.Code != "LEASE_HELD" {
		t.Fatalf("blocked no-lease call: %v", err)
	}
	// Non-screen actions are unaffected.
	if err := h.gateInvokeLease(&InvokeRequest{Action: "sys.info", Session: "intruder"}); err != nil {
		t.Fatalf("non-screen action: %v", err)
	}
}
