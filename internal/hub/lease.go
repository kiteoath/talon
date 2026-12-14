package hub

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	leaseResourceScreen = "screen"
	defaultLeaseTTLMS   = int64(300_000)
	minLeaseTTLMS       = int64(5_000)
	maxLeaseTTLMS       = int64(1_800_000)
	// A call without lease_id holds an automatic lease for this long. It is
	// released as soon as the invocation returns, so the value only has to
	// cover one snapshot/act operation.
	autoLeaseTTL = 30 * time.Second
)

// lease is one screen lease. Access is guarded by Hub.mu.
type lease struct {
	id        string
	resource  string
	session   string
	expiresAt time.Time
	ttl       time.Duration
	// auto marks a short lease created implicitly by a call without
	// lease_id. Only automatic leases are released when that call returns;
	// an explicit POST /lease renewal clears the flag.
	auto bool
}

type leaseView struct {
	LeaseID   string `json:"lease_id"`
	Resource  string `json:"resource"`
	Session   string `json:"session"`
	ExpiresAt int64  `json:"expires_at"`
	TTLMS     int64  `json:"ttl_ms"`
}

func (l *lease) view() leaseView {
	return leaseView{
		LeaseID:   l.id,
		Resource:  l.resource,
		Session:   l.session,
		ExpiresAt: l.expiresAt.Unix(),
		TTLMS:     l.ttl.Milliseconds(),
	}
}

// writeLeaseError emits the nested error body defined by the lease contract.
// Lease errors are new, so they do not have to preserve the older flat shape
// used by /invoke and the management API.
func writeLeaseError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": message,
		},
	})
}

func leaseHeldMessage(l *lease) string {
	return fmt.Sprintf("%s is held by session %s until %s",
		l.resource, l.session, l.expiresAt.UTC().Format(time.RFC3339))
}

// pruneLeasesLocked drops expired leases. Caller holds h.mu. Cleanup is lazy:
// there is no background ticker, but every lease endpoint and every guarded
// invocation calls this before inspecting the map.
func (h *Hub) pruneLeasesLocked(now time.Time) {
	for id, l := range h.leases {
		if !l.expiresAt.After(now) {
			delete(h.leases, id)
		}
	}
}

// leaseForResourceLocked returns the live lease for resource, if any. Caller
// holds h.mu. There is at most one lease per resource.
func (h *Hub) leaseForResourceLocked(resource string) *lease {
	for _, l := range h.leases {
		if l.resource == resource {
			return l
		}
	}
	return nil
}

func newLeaseID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "l_" + hex.EncodeToString(b[:]), nil
}

// createLeaseLocked creates a lease, retrying on the (astronomically unlikely)
// id collision. Caller holds h.mu.
func (h *Hub) createLeaseLocked(resource, session string, ttl time.Duration, now time.Time, auto bool) (*lease, error) {
	for attempt := 0; attempt < 10; attempt++ {
		id, err := newLeaseID()
		if err != nil {
			return nil, err
		}
		if _, exists := h.leases[id]; exists {
			continue
		}
		l := &lease{
			id:        id,
			resource:  resource,
			session:   session,
			expiresAt: now.Add(ttl),
			ttl:       ttl,
			auto:      auto,
		}
		h.leases[id] = l
		return l, nil
	}
	return nil, errors.New("could not allocate a unique lease id")
}

// handleLease implements GET /lease and POST /lease.
func (h *Hub) handleLease(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.listLeases(w)
	case http.MethodPost:
		h.createLease(w, r)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeLeaseError(w, http.StatusMethodNotAllowed, "INTERNAL", "method not allowed")
	}
}

func (h *Hub) listLeases(w http.ResponseWriter) {
	now := time.Now()
	h.mu.Lock()
	h.pruneLeasesLocked(now)
	list := make([]leaseView, 0, len(h.leases))
	for _, l := range h.leases {
		list = append(list, l.view())
	}
	h.mu.Unlock()

	sort.Slice(list, func(i, j int) bool {
		if list[i].ExpiresAt != list[j].ExpiresAt {
			return list[i].ExpiresAt < list[j].ExpiresAt
		}
		return list[i].LeaseID < list[j].LeaseID
	})
	writeJSON(w, http.StatusOK, map[string]any{"leases": list})
}

func (h *Hub) createLease(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Resource string `json:"resource"`
		Session  string `json:"session"`
		TTLMS    *int64 `json:"ttl_ms"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		writeLeaseError(w, http.StatusBadRequest, "INVALID_JSON", "invalid JSON body: "+err.Error())
		return
	}

	resource := strings.TrimSpace(body.Resource)
	if resource == "" {
		resource = leaseResourceScreen
	}
	if resource != leaseResourceScreen {
		writeLeaseError(w, http.StatusBadRequest, "INVALID_RESOURCE",
			fmt.Sprintf("unsupported lease resource %q (want %q)", resource, leaseResourceScreen))
		return
	}
	session := body.Session
	if session == "" {
		session = "main"
	}

	ttlMS := defaultLeaseTTLMS
	if body.TTLMS != nil {
		ttlMS = *body.TTLMS
	}
	if ttlMS == 0 {
		ttlMS = defaultLeaseTTLMS
	}
	if ttlMS < minLeaseTTLMS || ttlMS > maxLeaseTTLMS {
		writeLeaseError(w, http.StatusBadRequest, "INVALID_TTL",
			fmt.Sprintf("ttl_ms must be between %d and %d", minLeaseTTLMS, maxLeaseTTLMS))
		return
	}
	ttl := time.Duration(ttlMS) * time.Millisecond

	now := time.Now()
	h.mu.Lock()
	h.pruneLeasesLocked(now)
	current := h.leaseForResourceLocked(resource)
	if current != nil {
		if current.session != session {
			message := leaseHeldMessage(current)
			h.mu.Unlock()
			writeLeaseError(w, http.StatusConflict, "LEASE_HELD", message)
			return
		}
		// Same session: idempotent re-request, so return the same id and
		// renew its expiry.
		current.expiresAt = now.Add(ttl)
		current.ttl = ttl
		current.auto = false
		view := current.view()
		h.mu.Unlock()
		writeJSON(w, http.StatusCreated, view)
		return
	}

	l, err := h.createLeaseLocked(resource, session, ttl, now, false)
	if err != nil {
		h.mu.Unlock()
		writeLeaseError(w, http.StatusInternalServerError, "INTERNAL", "cannot create lease: "+err.Error())
		return
	}
	view := l.view()
	h.mu.Unlock()
	writeJSON(w, http.StatusCreated, view)
}

// leaseSessionFromDelete extracts the caller's session for DELETE /lease/{id}.
// The contract does not prescribe a carrier, so query, header and a small JSON
// body are all accepted. An omitted session defaults to "main", matching the
// rest of the hub.
func leaseSessionFromDelete(r *http.Request) string {
	if s := strings.TrimSpace(r.URL.Query().Get("session")); s != "" {
		return s
	}
	if s := strings.TrimSpace(r.Header.Get("X-Talon-Session")); s != "" {
		return s
	}
	if s := strings.TrimSpace(r.Header.Get("X-Session")); s != "" {
		return s
	}
	if r.Body != nil {
		var body struct {
			Session string `json:"session"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body); err == nil {
			if s := strings.TrimSpace(body.Session); s != "" {
				return s
			}
		}
	}
	return "main"
}

// handleLeaseByID implements DELETE /lease/{id}.
func (h *Hub) handleLeaseByID(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodDelete {
		w.Header().Set("Allow", "DELETE")
		writeLeaseError(w, http.StatusMethodNotAllowed, "INTERNAL", "method not allowed")
		return
	}
	session := leaseSessionFromDelete(r)

	now := time.Now()
	h.mu.Lock()
	h.pruneLeasesLocked(now)
	l := h.leases[id]
	if l == nil || l.session != session {
		h.mu.Unlock()
		writeLeaseError(w, http.StatusNotFound, "LEASE_NOT_FOUND",
			fmt.Sprintf("lease not found or does not belong to session %s", session))
		return
	}
	delete(h.leases, id)
	h.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// leaseIDFromParams reports whether params carries a lease_id field and, if so,
// its string value. An absent field means "no lease"; a present but non-string
// or null field yields the empty string with provided=true and is rejected as
// LEASE_INVALID by the caller.
func leaseIDFromParams(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return "", false
	}
	v, ok := obj["lease_id"]
	if !ok {
		return "", false
	}
	var id string
	if err := json.Unmarshal(v, &id); err != nil {
		return "", true
	}
	return id, true
}

// stripLeaseID removes lease_id before the request is dispatched. The node has
// no lease concept; the hub is the only component that may see it.
func stripLeaseID(raw json.RawMessage) json.RawMessage {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return raw
	}
	if _, ok := obj["lease_id"]; !ok {
		return raw
	}
	delete(obj, "lease_id")
	out, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return out
}

// gateInvokeLease enforces the lease contract for screen.snapshot and
// computer.act. It must run after request defaults (session, params) and after
// the node/capability checks, but before the run is registered. It records the
// id of an automatic lease on req so the handler can release it after the
// invocation returns.
func (h *Hub) gateInvokeLease(req *InvokeRequest) *APIError {
	if req.Action != "screen.snapshot" && req.Action != "computer.act" {
		return nil
	}
	leaseID, provided := leaseIDFromParams(req.Params)

	now := time.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pruneLeasesLocked(now)

	if provided {
		l := h.leases[leaseID]
		if leaseID == "" || l == nil || l.resource != leaseResourceScreen ||
			l.session != req.Session || !l.expiresAt.After(now) {
			return apiError("LEASE_INVALID",
				fmt.Sprintf("lease %q is expired or does not belong to session %s", leaseID, req.Session), 409)
		}
		req.Params = stripLeaseID(req.Params)
		return nil
	}

	current := h.leaseForResourceLocked(leaseResourceScreen)
	if current != nil {
		if current.session != req.Session {
			return apiError("LEASE_HELD", leaseHeldMessage(current), 409)
		}
		// Same session is not mutually exclusive.
		return nil
	}

	l, err := h.createLeaseLocked(leaseResourceScreen, req.Session, autoLeaseTTL, now, true)
	if err != nil {
		return apiError("INTERNAL", "cannot create lease: "+err.Error(), 500)
	}
	req.autoLeaseID = l.id
	return nil
}

// releaseAutoLease releases the short implicit lease created for a call that
// did not pass lease_id. It is safe to call when no automatic lease was made.
func (h *Hub) releaseAutoLease(req *InvokeRequest) {
	if req.autoLeaseID == "" {
		return
	}
	h.mu.Lock()
	if l := h.leases[req.autoLeaseID]; l != nil && l.auto {
		delete(h.leases, req.autoLeaseID)
	}
	h.mu.Unlock()
	req.autoLeaseID = ""
}
