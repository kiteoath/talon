package hub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"talon/internal/config"
	"talon/internal/executor"
	"talon/internal/protocol"
)

// APIError is the protocol's uniform error shape.
type APIError struct {
	Code       string
	Message    string
	HTTPStatus int
	Detail     any
}

func (e *APIError) Error() string { return e.Code + ": " + e.Message }

func apiError(code, message string, status int) *APIError {
	return &APIError{Code: code, Message: message, HTTPStatus: status, Detail: map[string]any{}}
}

type apiErrorBody struct {
	OK      bool   `json:"ok"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Detail  any    `json:"detail"`
}

func apiErrorPayload(e *APIError) apiErrorBody {
	detail := e.Detail
	if detail == nil {
		detail = map[string]any{}
	}
	return apiErrorBody{OK: false, Code: e.Code, Message: e.Message, Detail: detail}
}

func writeAPIError(w http.ResponseWriter, e *APIError) {
	// Lease violations are a new API surface and use the nested error body
	// from the lease contract. Everything else keeps its historical flat
	// shape so existing callers are unaffected.
	if strings.HasPrefix(e.Code, "LEASE_") {
		status := e.HTTPStatus
		if status == 0 {
			status = 500
		}
		writeLeaseError(w, status, e.Code, e.Message)
		return
	}
	status := e.HTTPStatus
	if status == 0 {
		status = 500
	}
	writeJSON(w, status, apiErrorPayload(e))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	// shell.exec output can contain thousands of '<' characters; escaping
	// them to \u003c only inflates the HTTP response.
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeAuthError(w http.ResponseWriter) {
	writeJSON(w, http.StatusUnauthorized, apiErrorBody{
		OK:      false,
		Code:    "UNAUTHORIZED",
		Message: "missing or invalid bearer token",
		Detail:  map[string]any{},
	})
}

func requestToken(r *http.Request) string {
	const prefix = "bearer "
	auth := r.Header.Get("Authorization")
	if len(auth) > len(prefix) && strings.EqualFold(auth[:len(prefix)], prefix) {
		return strings.TrimSpace(auth[len(prefix):])
	}
	return strings.TrimSpace(r.URL.Query().Get("token"))
}

// hasBearerAuth reports whether the request explicitly chose the token path.
// Even a malformed/empty bearer value suppresses the pair-code fallback, so an
// invalid token cannot be combined with a valid pair code.
func hasBearerAuth(r *http.Request) bool {
	const prefix = "bearer "
	auth := r.Header.Get("Authorization")
	return len(auth) >= len(prefix) && strings.EqualFold(auth[:len(prefix)], prefix)
}

func (h *Hub) authorized(r *http.Request) bool {
	return h.adminAuthorized(requestToken(r))
}

func (h *Hub) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", h.handleHealth)
	mux.HandleFunc("/hub", h.handleWS)
	mux.HandleFunc("/", h.handleAPI)
	return mux
}

func (h *Hub) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, apiErrorBody{
			OK: false, Code: "INTERNAL", Message: "method not allowed", Detail: map[string]any{},
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"version":  protocol.Version,
		"protocol": protocol.Protocol,
	})
}

func (h *Hub) handleAPI(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(r) {
		writeAuthError(w)
		return
	}
	path := strings.Trim(r.URL.Path, "/")
	parts := strings.Split(path, "/")
	if len(parts) > 0 {
		if decoded, err := url.PathUnescape(parts[0]); err == nil {
			parts[0] = decoded
		}
	}
	if len(parts) > 1 {
		if decoded, err := url.PathUnescape(parts[1]); err == nil {
			parts[1] = decoded
		}
	}

	switch {
	case len(parts) == 1 && parts[0] == "nodes":
		if !allowMethod(w, r, http.MethodGet) {
			return
		}
		h.listNodes(w)
	case len(parts) == 2 && parts[0] == "nodes":
		h.nodeByID(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "nodes" && parts[2] == "approve":
		if !allowMethod(w, r, http.MethodPost) {
			return
		}
		h.approveNode(w, parts[1], true)
	case len(parts) == 3 && parts[0] == "nodes" && parts[2] == "reject":
		if !allowMethod(w, r, http.MethodPost) {
			return
		}
		h.approveNode(w, parts[1], false)
	case len(parts) == 2 && parts[0] == "pair" && parts[1] == "code":
		h.handlePairCode(w, r)
	case len(parts) == 1 && parts[0] == "lease":
		h.handleLease(w, r)
	case len(parts) == 2 && parts[0] == "lease":
		h.handleLeaseByID(w, r, parts[1])
	case len(parts) == 1 && parts[0] == "invoke":
		if !allowMethod(w, r, http.MethodPost) {
			return
		}
		h.handleInvoke(w, r)
	case len(parts) == 2 && parts[0] == "invoke" && parts[1] == "stream":
		if !allowMethod(w, r, http.MethodPost) {
			return
		}
		h.handleInvokeStream(w, r)
	case len(parts) == 2 && parts[0] == "exec" && parts[1] == "start":
		if !allowMethod(w, r, http.MethodPost) {
			return
		}
		h.handleExecStart(w, r)
	case len(parts) == 3 && parts[0] == "exec":
		h.handleExecSub(w, r, parts[1], parts[2])
	case len(parts) == 1 && parts[0] == "audit":
		if !allowMethod(w, r, http.MethodGet) {
			return
		}
		h.handleAudit(w, r)
	case len(parts) == 3 && parts[0] == "admin" && parts[1] == "token" && parts[2] == "reset":
		if !allowMethod(w, r, http.MethodPost) {
			return
		}
		h.handleTokenReset(w)
	default:
		writeAPIError(w, apiError("INTERNAL", "no such endpoint", 404))
	}
}

func allowMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	writeAPIError(w, apiError("INTERNAL", "method not allowed", 405))
	return false
}

// ------------------------------------------------------------------ nodes

func (h *Hub) listNodes(w http.ResponseWriter) {
	h.mu.RLock()
	list := make([]NodeRecord, 0, len(h.nodes))
	now := time.Now().Unix()
	for _, rec := range h.nodes {
		cp := snapshot(rec)
		if cp.ID == "local" {
			cp.Online = true
			cp.LastSeen = now
		}
		list = append(list, cp)
	}
	h.mu.RUnlock()

	sort.Slice(list, func(i, j int) bool {
		if (list[i].ID == "local") != (list[j].ID == "local") {
			return list[i].ID == "local"
		}
		if list[i].Name != list[j].Name {
			return list[i].Name < list[j].Name
		}
		return list[i].ID < list[j].ID
	})
	writeJSON(w, http.StatusOK, list)
}

type capabilityView struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

type nodeDetail struct {
	NodeRecord
	Capabilities []capabilityView `json:"capabilities"`
}

func (h *Hub) nodeByID(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		rec, ok := h.nodeSnapshot(id)
		if !ok {
			writeAPIError(w, apiError("NODE_OFFLINE", "node not found: "+id, 404))
			return
		}
		detail := nodeDetail{NodeRecord: rec, Capabilities: []capabilityView{}}
		for _, cap := range rec.Caps {
			enabled := true
			for _, disabled := range rec.DisabledCaps {
				if disabled == cap {
					enabled = false
					break
				}
			}
			detail.Capabilities = append(detail.Capabilities, capabilityView{Name: cap, Enabled: enabled})
		}
		writeJSON(w, http.StatusOK, detail)
	case http.MethodPatch:
		h.patchNode(w, r, id)
	case http.MethodDelete:
		h.deleteNode(w, id)
	default:
		w.Header().Set("Allow", "GET, PATCH, DELETE")
		writeAPIError(w, apiError("INTERNAL", "method not allowed", 405))
	}
}

func (h *Hub) nodeSnapshot(id string) (NodeRecord, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	rec, ok := h.nodes[id]
	if !ok {
		return NodeRecord{}, false
	}
	cp := snapshot(rec)
	if cp.ID == "local" {
		cp.Online = true
		cp.LastSeen = time.Now().Unix()
	}
	return cp, true
}

func (h *Hub) approveNode(w http.ResponseWriter, id string, approve bool) {
	h.mu.Lock()
	rec, ok := h.nodes[id]
	if !ok {
		h.mu.Unlock()
		writeAPIError(w, apiError("NODE_OFFLINE", "node not found: "+id, 404))
		return
	}
	if approve {
		rec.Approved = true
		rec.Status = "approved"
	} else {
		rec.Approved = false
		rec.Status = "rejected"
	}
	conn := h.conns[id]
	h.saveLocked()
	h.mu.Unlock()

	if conn != nil {
		if approve {
			_ = conn.send(protocol.Welcome{
				Type:       "welcome",
				NodeID:     id,
				Approved:   true,
				HubVersion: h.Version,
			})
		} else {
			_ = conn.send(protocol.Pending{Type: "pending", Message: "Hub 已拒绝该节点"})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Hub) patchNode(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		Name         *string   `json:"name"`
		Tags         *[]string `json:"tags"`
		DisabledCaps *[]string `json:"disabled_caps"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&body); err != nil {
		writeAPIError(w, apiError("INTERNAL", "invalid JSON body: "+err.Error(), 400))
		return
	}

	h.mu.Lock()
	rec, ok := h.nodes[id]
	if !ok {
		h.mu.Unlock()
		writeAPIError(w, apiError("NODE_OFFLINE", "node not found: "+id, 404))
		return
	}
	var normalizedTags []string
	if body.Tags != nil {
		normalized, err := config.NormalizeTags(*body.Tags)
		if err != nil {
			h.mu.Unlock()
			writeAPIError(w, apiError("INVALID", err.Error(), 400))
			return
		}
		normalizedTags = normalized
	}
	if body.Name != nil {
		rec.Name = *body.Name
	}
	if body.Tags != nil {
		rec.Tags = normalizedTags
		h.tagsPinned[id] = true
	}
	if body.DisabledCaps != nil {
		rec.DisabledCaps = append([]string{}, (*body.DisabledCaps)...)
	}
	h.saveLocked()
	h.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Hub) deleteNode(w http.ResponseWriter, id string) {
	if id == "local" {
		writeAPIError(w, apiError("DENIED", "the built-in local node cannot be deleted", 403))
		return
	}
	h.mu.Lock()
	_, ok := h.nodes[id]
	if !ok {
		h.mu.Unlock()
		writeAPIError(w, apiError("NODE_OFFLINE", "node not found: "+id, 404))
		return
	}
	conn := h.conns[id]
	delete(h.conns, id)
	delete(h.nodes, id)
	delete(h.nodeTokens, id)
	delete(h.tagsPinned, id)
	h.saveLocked()
	h.mu.Unlock()

	if conn != nil {
		conn.close()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ------------------------------------------------------------------ invoke

type invokeResponse struct {
	ExecID     string `json:"exec_id"`
	OK         bool   `json:"ok"`
	ExitCode   int    `json:"exit_code"`
	Output     string `json:"output"`
	DurationMS int64  `json:"duration_ms"`
}

func (h *Hub) decodeInvoke(w http.ResponseWriter, r *http.Request) (*InvokeRequest, bool) {
	var req InvokeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&req); err != nil {
		writeAPIError(w, apiError("INTERNAL", "invalid JSON body: "+err.Error(), 400))
		return nil, false
	}
	return &req, true
}

func (h *Hub) handleInvoke(w http.ResponseWriter, r *http.Request) {
	req, ok := h.decodeInvoke(w, r)
	if !ok {
		return
	}
	req.enforceLease = true
	defer h.releaseAutoLease(req)

	var out bytes.Buffer
	run, apiErr := h.prepareExec(req, func(stream string, data []byte) {
		out.Write(data)
	})
	if apiErr != nil {
		writeAPIError(w, apiErr)
		return
	}

	ctx := r.Context()
	run.setOutputLimit(h.MaxOutputBytes)
	h.launchExec(ctx, run, req)

	timer := time.NewTimer(time.Duration(req.TimeoutMS) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-run.done:
	case <-run.limitHit:
		if e := h.abortOutputLimit(run); e != nil {
			writeAPIError(w, e)
			return
		}
	case <-timer.C:
		if e := h.abortOutputLimit(run); e != nil {
			writeAPIError(w, e)
			return
		}
		h.signalExec(run, "TERM")
		h.finishExec(run, 124, 0, "TIMEOUT")
		writeAPIError(w, apiError("TIMEOUT", "execution exceeded timeout_ms", 504))
		return
	case <-ctx.Done():
		h.signalExec(run, "TERM")
		h.finishExec(run, 130, 0, "INTERNAL")
		return
	}

	if e := run.outputLimitError(); e != nil {
		writeAPIError(w, e)
		return
	}
	chunks, code, durationMS, errCode := run.result()
	if errCode != "" {
		writeAPIError(w, executionError(errCode))
		return
	}
	if len(chunks) > 0 && out.Len() == 0 {
		for _, ch := range chunks {
			if b, err := base64.StdEncoding.DecodeString(ch.Data); err == nil {
				out.Write(b)
			}
		}
	}
	writeJSON(w, http.StatusOK, invokeResponse{
		ExecID:     run.ID,
		OK:         errCode == "" && code == 0,
		ExitCode:   code,
		Output:     out.String(),
		DurationMS: durationMS,
	})
}

func executionError(code string) *APIError {
	switch code {
	case "NODE_OFFLINE":
		return apiError("NODE_OFFLINE", "node went offline during execution", 503)
	case "NODE_PENDING":
		return apiError("NODE_PENDING", "node is waiting for approval", 409)
	case "CAP_DISABLED":
		return apiError("CAP_DISABLED", "capability disabled on this node", 403)
	case "CAP_NOT_SUPPORTED":
		return apiError("CAP_NOT_SUPPORTED", "node does not support this capability", 501)
	case "TIMEOUT":
		return apiError("TIMEOUT", "execution timed out", 504)
	default:
		return apiError("INTERNAL", "execution failed: "+code, 500)
	}
}

// outputLimitDetail is a struct (not a map) so the JSON field order follows the
// documented error body: limit_bytes then received_bytes.
type outputLimitDetail struct {
	LimitBytes    int64 `json:"limit_bytes"`
	ReceivedBytes int64 `json:"received_bytes"`
}

// outputLimitError returns the 413 payload once a run has crossed its cap, or
// nil when no bytes were dropped. This is also checked after a normal exit so
// a run that raced its own exec.exit can never be returned as a successful,
// silently truncated result.
func (r *ExecRun) outputLimitError() *APIError {
	limit, received, exceeded := r.outputLimitState()
	if !exceeded {
		return nil
	}
	return &APIError{
		Code:       "OUTPUT_LIMIT",
		Message:    "execution output exceeded max_output_bytes",
		HTTPStatus: http.StatusRequestEntityTooLarge,
		Detail: outputLimitDetail{
			LimitBytes:    limit,
			ReceivedBytes: received,
		},
	}
}

// abortOutputLimit stops the node-side execution and finalizes the run as a
// failure. Signal first so the producer halts, then claim the run so its
// remaining frames are ignored and it does not linger in the registry.
func (h *Hub) abortOutputLimit(run *ExecRun) *APIError {
	e := run.outputLimitError()
	if e == nil {
		return nil
	}
	h.signalExec(run, "TERM")
	h.finishExec(run, -1, 0, "OUTPUT_LIMIT")
	limit, received, _ := run.outputLimitState()
	log.Printf("talon hub: exec %s output exceeded max_output_bytes (%d > %d); sent exec.signal TERM",
		run.ID, received, limit)
	return e
}

type sseStart struct {
	ExecID string `json:"exec_id"`
}

type sseData struct {
	Stream string `json:"stream"`
	Chunk  string `json:"chunk"` // base64
}

type sseExit struct {
	Code       int   `json:"code"`
	DurationMS int64 `json:"duration_ms"`
}

func writeSSE(w http.ResponseWriter, flusher http.Flusher, event string, v any) {
	payload, err := marshalFrame(v)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, payload)
	flusher.Flush()
}

func (h *Hub) handleInvokeStream(w http.ResponseWriter, r *http.Request) {
	req, ok := h.decodeInvoke(w, r)
	if !ok {
		return
	}
	req.enforceLease = true
	defer h.releaseAutoLease(req)

	ctx := r.Context()
	events := make(chan sseData, 128)
	stop := make(chan struct{})
	defer close(stop)

	run, apiErr := h.prepareExec(req, func(stream string, data []byte) {
		ev := sseData{Stream: stream, Chunk: base64.StdEncoding.EncodeToString(data)}
		select {
		case events <- ev:
		case <-ctx.Done():
		case <-stop:
		}
	})
	if apiErr != nil {
		writeAPIError(w, apiErr)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		h.finishExec(run, -1, 0, "INTERNAL")
		writeAPIError(w, apiError("INTERNAL", "streaming unsupported", 500))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	writeSSE(w, flusher, "start", sseStart{ExecID: run.ID})
	run.setOutputLimit(h.MaxOutputBytes)
	h.launchExec(ctx, run, req)

	timer := time.NewTimer(time.Duration(req.TimeoutMS) * time.Millisecond)
	defer timer.Stop()

	writeAndDrain := func() {
		for {
			select {
			case ev := <-events:
				writeSSE(w, flusher, "data", ev)
			default:
				_, code, durationMS, _ := run.result()
				writeSSE(w, flusher, "exit", sseExit{Code: code, DurationMS: durationMS})
				return
			}
		}
	}

	for {
		select {
		case ev := <-events:
			writeSSE(w, flusher, "data", ev)
		case <-run.limitHit:
			// The error event must be the last frame: no exit event follows a
			// truncated stream, so callers cannot mistake it for success.
			if e := h.abortOutputLimit(run); e != nil {
				writeSSE(w, flusher, "error", apiErrorPayload(e))
				return
			}
		case <-run.done:
			if e := run.outputLimitError(); e != nil {
				writeSSE(w, flusher, "error", apiErrorPayload(e))
				return
			}
			writeAndDrain()
			return
		case <-timer.C:
			if e := h.abortOutputLimit(run); e != nil {
				writeSSE(w, flusher, "error", apiErrorPayload(e))
				return
			}
			h.signalExec(run, "TERM")
			h.finishExec(run, 124, 0, "TIMEOUT")
			_, code, durationMS, _ := run.result()
			writeSSE(w, flusher, "exit", sseExit{Code: code, DurationMS: durationMS})
			return
		case <-ctx.Done():
			h.signalExec(run, "TERM")
			h.finishExec(run, 130, 0, "INTERNAL")
			return
		}
	}
}

// ------------------------------------------------------------------ exec

// writeExecAPIError writes the management API's existing flat error shape plus
// a nested {"error":{code,message}} mirror. The task contract spells exec
// errors in the nested form while the rest of the hub has always used the flat
// form documented in PROTOCOL.md; emitting both keeps /exec/* compatible with
// either caller without touching /invoke's wire format.
func writeExecAPIError(w http.ResponseWriter, e *APIError) {
	status := e.HTTPStatus
	if status == 0 {
		status = 500
	}
	detail := e.Detail
	if detail == nil {
		detail = map[string]any{}
	}
	writeJSON(w, status, map[string]any{
		"ok":      false,
		"code":    e.Code,
		"message": e.Message,
		"detail":  detail,
		"error": map[string]string{
			"code":    e.Code,
			"message": e.Message,
		},
	})
}

// handleExecStart creates an asynchronous execution and returns its id
// immediately, so an interactive client can poll the log and feed input while
// the process is still running.
func (h *Hub) handleExecStart(w http.ResponseWriter, r *http.Request) {
	req, ok := h.decodeInvoke(w, r)
	if !ok {
		return
	}
	// timeout_ms:0 is meaningful here (interactive session, no deadline), so
	// keep prepareExec from applying the /invoke 20s default.
	req.noTimeout = req.TimeoutMS <= 0

	run, apiErr := h.prepareExec(req, nil)
	if apiErr != nil {
		writeExecAPIError(w, apiErr)
		return
	}
	// The management request finishes as soon as the id is returned; the run
	// must not inherit its context or it would be cancelled immediately.
	h.launchExec(context.Background(), run, req)

	if req.TimeoutMS > 0 {
		go func() {
			timer := time.NewTimer(time.Duration(req.TimeoutMS) * time.Millisecond)
			defer timer.Stop()
			select {
			case <-run.done:
			case <-timer.C:
				h.signalExec(run, "TERM")
				h.finishExec(run, 124, 0, "TIMEOUT")
			}
		}()
	}

	writeJSON(w, http.StatusOK, map[string]string{"exec_id": run.ID})
}

func (h *Hub) handleExecSub(w http.ResponseWriter, r *http.Request, id, sub string) {
	h.mu.RLock()
	run := h.execs[id]
	h.mu.RUnlock()
	if run == nil {
		writeExecAPIError(w, apiError("NOT_FOUND", "unknown exec: "+id, 404))
		return
	}

	switch sub {
	case "log":
		if !allowMethod(w, r, http.MethodGet) {
			return
		}
		offset := 0
		if raw := r.URL.Query().Get("offset"); raw != "" {
			if v, err := strconv.Atoi(raw); err == nil && v > 0 {
				offset = v
			}
		}
		chunks, code, durationMS, _ := run.result()
		// seq starts at 1; offset is inclusive. Build a non-nil slice so an
		// empty log serializes as [] rather than null.
		log := make([]ExecChunk, 0, len(chunks))
		for _, ch := range chunks {
			if ch.Seq >= offset {
				log = append(log, ch)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"exec_id":     id,
			"chunks":      log,
			"exited":      run.finished.Load(),
			"code":        code,
			"duration_ms": durationMS,
		})
	case "input":
		if !allowMethod(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Data string `json:"data"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&body); err != nil {
			writeExecAPIError(w, apiError("INTERNAL", "invalid JSON body: "+err.Error(), 400))
			return
		}
		data, err := base64.StdEncoding.DecodeString(body.Data)
		if err != nil {
			writeExecAPIError(w, apiError("INTERNAL", "input data is not valid base64: "+err.Error(), 400))
			return
		}
		if !run.Pty {
			writeExecAPIError(w, apiError("NOT_PTY", "exec session was not started with pty:true", 409))
			return
		}
		if run.finished.Load() {
			writeExecAPIError(w, apiError("EXITED", "exec session has already exited", 409))
			return
		}
		if run.NodeID == "local" {
			if run.input == nil {
				writeExecAPIError(w, apiError("NOT_PTY", "exec session has no pty input", 409))
				return
			}
			if err := run.input.Write(data); err != nil {
				status := 409
				code := "EXITED"
				if errors.Is(err, executor.ErrNotPTY) {
					code = "NOT_PTY"
				}
				writeExecAPIError(w, apiError(code, err.Error(), status))
				return
			}
		} else {
			h.mu.RLock()
			c := h.conns[run.NodeID]
			h.mu.RUnlock()
			if c == nil {
				writeExecAPIError(w, apiError("NODE_OFFLINE", "node went offline during execution", 503))
				return
			}
			if err := c.send(protocol.ExecInput{
				Type: "exec.input",
				ID:   run.ID,
				Data: base64.StdEncoding.EncodeToString(data),
			}); err != nil {
				c.close()
				writeExecAPIError(w, apiError("NODE_OFFLINE", "node went offline during execution", 503))
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case "resize":
		if !allowMethod(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Cols int `json:"cols"`
			Rows int `json:"rows"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
			writeExecAPIError(w, apiError("INTERNAL", "invalid JSON body: "+err.Error(), 400))
			return
		}
		if body.Cols <= 0 || body.Rows <= 0 || body.Cols > 1000 || body.Rows > 1000 {
			writeExecAPIError(w, apiError("INTERNAL", "cols and rows must be between 1 and 1000", 400))
			return
		}
		if !run.Pty {
			writeExecAPIError(w, apiError("NOT_PTY", "exec session was not started with pty:true", 409))
			return
		}
		if run.finished.Load() {
			writeExecAPIError(w, apiError("EXITED", "exec session has already exited", 409))
			return
		}
		if run.NodeID == "local" {
			if run.input == nil {
				writeExecAPIError(w, apiError("NOT_PTY", "exec session has no pty input", 409))
				return
			}
			if err := run.input.Resize(body.Cols, body.Rows); err != nil {
				writeExecAPIError(w, apiError("EXITED", err.Error(), 409))
				return
			}
		} else {
			h.mu.RLock()
			c := h.conns[run.NodeID]
			h.mu.RUnlock()
			if c == nil {
				writeExecAPIError(w, apiError("NODE_OFFLINE", "node went offline during execution", 503))
				return
			}
			if err := c.send(protocol.ExecResize{
				Type: "exec.resize",
				ID:   run.ID,
				Cols: body.Cols,
				Rows: body.Rows,
			}); err != nil {
				c.close()
				writeExecAPIError(w, apiError("NODE_OFFLINE", "node went offline during execution", 503))
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case "signal":
		if !allowMethod(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Signal string `json:"signal"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
			writeExecAPIError(w, apiError("INTERNAL", "invalid JSON body: "+err.Error(), 400))
			return
		}
		if body.Signal == "" {
			body.Signal = "TERM"
		}
		h.signalExec(run, body.Signal)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeExecAPIError(w, apiError("INTERNAL", "no such endpoint", 404))
	}
}

// ------------------------------------------------------------------ audit

func (h *Hub) handleTokenReset(w http.ResponseWriter) {
	token, err := config.GenerateToken()
	if err != nil {
		writeAPIError(w, apiError("INTERNAL", "cannot generate token: "+err.Error(), 500))
		return
	}
	if err := config.SaveHub(h.DataDir, token); err != nil {
		writeAPIError(w, apiError("INTERNAL", "cannot write config.toml: "+err.Error(), 500))
		return
	}

	h.mu.Lock()
	h.NodeToken = token
	conns := make([]*Conn, 0, len(h.conns))
	for _, c := range h.conns {
		conns = append(conns, c)
	}
	h.saveLocked()
	h.mu.Unlock()

	for _, c := range conns {
		c.close()
	}
	log.Printf("talon hub: node token reset; dropped %d live node connection(s)", len(conns))
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

func (h *Hub) handleAudit(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			limit = v
		}
	}
	if limit > 1000 {
		limit = 1000
	}
	host := r.URL.Query().Get("host")
	action := r.URL.Query().Get("action")

	h.mu.RLock()
	entries := make([]AuditEntry, 0, len(h.audits))
	for i := len(h.audits) - 1; i >= 0 && len(entries) < limit; i-- {
		e := h.audits[i]
		if host != "" && e.Host != host {
			continue
		}
		if action != "" && e.Action != action {
			continue
		}
		entries = append(entries, e)
	}
	h.mu.RUnlock()
	writeJSON(w, http.StatusOK, entries)
}
