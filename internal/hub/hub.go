package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"talon/internal/config"
	"talon/internal/protocol"
)

// Config is the subset of hub settings that come from flags and config.toml.
type Config struct {
	Port          int
	DataDir       string
	NodeToken     string
	AdminToken    string
	AdminPinned   bool
	FailThreshold int
	FailWindow    time.Duration
	Lockout       time.Duration
	TrustedProxy  []string

	// MaxOutputBytes caps the decoded stdout+stderr bytes of one /invoke or
	// /invoke/stream execution. <=0 disables the cap.
	MaxOutputBytes int64
	// MaxConnections caps the number of live upgraded /hub WebSockets.
	// <=0 disables the cap.
	MaxConnections int

	// OnListening is an optional observer called after the loopback listener
	// is up. It must not block; the tray only records the state.
	OnListening func(addr string)
}

// Hub is the central registry, WebSocket server and management API.
type Hub struct {
	Port           int
	DataDir        string
	Version        string
	NodeToken      string // guarded by mu: POST /admin/token/reset replaces it
	AdminToken     string
	AdminPinned    bool
	FailThreshold  int
	FailWindow     time.Duration
	Lockout        time.Duration
	MaxOutputBytes int64
	MaxConnections int
	trusted        map[string]struct{}
	onListening    func(string)

	mu        sync.RWMutex
	wsConns   int // live upgraded /hub WebSockets, guarded by mu
	nodes     map[string]*NodeRecord
	conns     map[string]*Conn
	execs     map[string]*ExecRun
	execOrder []string
	audits    []AuditEntry
	bans      map[string]int64   // remote IP -> unix expiry
	failures  map[string][]int64 // remote IP -> failure unix seconds

	// pairCodes holds outstanding one-time pairing codes. They are deliberately
	// memory-only: a hub restart invalidates every unredeemed code.
	pairCodes map[string]pairCode
	// nodeTokens maps node_id -> SHA-256 (hex) of that node's dedicated token.
	// Only the hash is persisted; the plaintext token exists only in the
	// node's own config.toml and in the welcome frame that delivered it.
	nodeTokens map[string]string
	// tagsPinned marks records whose tags were edited on the Hub; node
	// hellos do not overwrite those.
	tagsPinned map[string]bool
	// leases holds screen leases. They are deliberately memory-only: a lease
	// protects a live screen operation, and a hub restart has no operation to
	// protect. Expiry is still checked lazily on every access.
	leases map[string]*lease
}

// New creates a hub, loads persisted state, and registers the built-in local
// node.
func New(cfg Config) *Hub {
	if cfg.FailThreshold <= 0 {
		cfg.FailThreshold = 5
	}
	if cfg.FailWindow <= 0 {
		cfg.FailWindow = 5 * time.Minute
	}
	if cfg.Lockout <= 0 {
		cfg.Lockout = 15 * time.Minute
	}
	trusted := make(map[string]struct{}, len(cfg.TrustedProxy))
	for _, p := range cfg.TrustedProxy {
		p = normalizeIP(p)
		if p != "" {
			trusted[p] = struct{}{}
		}
	}
	if len(trusted) == 0 {
		trusted["127.0.0.1"] = struct{}{}
	}

	h := &Hub{
		Port:           cfg.Port,
		DataDir:        cfg.DataDir,
		Version:        protocol.Version,
		NodeToken:      cfg.NodeToken,
		AdminToken:     cfg.AdminToken,
		AdminPinned:    cfg.AdminPinned,
		FailThreshold:  cfg.FailThreshold,
		FailWindow:     cfg.FailWindow,
		Lockout:        cfg.Lockout,
		MaxOutputBytes: cfg.MaxOutputBytes,
		MaxConnections: cfg.MaxConnections,
		trusted:        trusted,
		onListening:    cfg.OnListening,
		nodes:          make(map[string]*NodeRecord),
		conns:          make(map[string]*Conn),
		execs:          make(map[string]*ExecRun),
		bans:           make(map[string]int64),
		failures:       make(map[string][]int64),
		pairCodes:      make(map[string]pairCode),
		nodeTokens:     make(map[string]string),
		tagsPinned:     make(map[string]bool),
		leases:         make(map[string]*lease),
	}
	h.mu.Lock()
	h.loadStoreLocked()
	h.nodes["local"] = newLocalRecord()
	h.mu.Unlock()
	return h
}

// Run serves the management API and the /hub WebSocket endpoint on loopback
// until ctx is cancelled.
func (h *Hub) Run(ctx context.Context) error {
	addr := fmt.Sprintf("127.0.0.1:%d", h.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}
	srv := &http.Server{
		Handler:           h.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(ln)
	}()
	fmt.Printf("talon hub listening on http://%s (ws /hub), data-dir=%s\n", ln.Addr(), h.DataDir)
	log.Printf("talon hub: listening on http://%s (ws /hub), data-dir=%s", ln.Addr(), h.DataDir)
	if h.onListening != nil {
		h.onListening(ln.Addr().String())
	}

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		h.mu.Lock()
		for _, c := range h.conns {
			c.close()
		}
		h.mu.Unlock()
		return nil
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// --------------------------------------------------------------------- auth

// secureEqual compares two secrets in constant time, independent of their
// lengths (both sides are hashed first).
func secureEqual(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

// nodeAuthorized reports whether token may open the node WebSocket: either the
// current shared node token or a pair-issued token bound to some node id.
//
// The dedicated tokens are stored as SHA-256 hashes, so the comparison is made
// against the hash of the presented token. Management API authorization
// deliberately does not call this function: dedicated tokens can only connect
// to /hub.
func (h *Hub) nodeAuthorized(token string) bool {
	if token == "" {
		return false
	}
	presented := tokenHash(token)
	h.mu.RLock()
	current := h.NodeToken
	matched := false
	for _, stored := range h.nodeTokens {
		if subtle.ConstantTimeCompare([]byte(presented), []byte(stored)) == 1 {
			matched = true
			break
		}
	}
	h.mu.RUnlock()
	return matched || secureEqual(token, current)
}

// adminAuthorized accepts the current node token. When the operator passed an
// explicit --hub-token, that credential also remains valid for the management
// API (so resetting the node token does not lock an out-of-band admin out).
func (h *Hub) adminAuthorized(token string) bool {
	h.mu.RLock()
	nodeToken := h.NodeToken
	adminToken := h.AdminToken
	pinned := h.AdminPinned
	h.mu.RUnlock()
	if secureEqual(token, nodeToken) {
		return true
	}
	return pinned && secureEqual(token, adminToken)
}

// clientIP applies the trusted-proxy rule: only a peer listed in
// --trusted-proxies may speak for another address via X-Forwarded-For.
func (h *Hub) clientIP(r *http.Request) string {
	peer := r.RemoteAddr
	if host, _, err := net.SplitHostPort(peer); err == nil {
		peer = host
	}
	peer = normalizeIP(peer)
	if _, ok := h.trusted[peer]; ok {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			first := strings.TrimSpace(strings.Split(xff, ",")[0])
			if first != "" {
				return normalizeIP(first)
			}
		}
	}
	return peer
}

func normalizeIP(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	if zone := strings.LastIndexByte(s, '%'); zone >= 0 {
		s = s[:zone]
	}
	return strings.ToLower(s)
}

func (h *Hub) isBanned(ip string) bool {
	h.mu.Lock()
	until, ok := h.bans[ip]
	if ok && time.Now().Unix() >= until {
		delete(h.bans, ip)
		h.saveLocked()
		ok = false
	}
	h.mu.Unlock()
	return ok
}

func (h *Hub) recordFailure(ip string) {
	now := time.Now()
	cutoff := now.Add(-h.FailWindow).Unix()

	h.mu.Lock()
	list := h.failures[ip]
	kept := list[:0]
	for _, ts := range list {
		if ts > cutoff {
			kept = append(kept, ts)
		}
	}
	kept = append(kept, now.Unix())
	if len(kept) >= h.FailThreshold {
		until := now.Add(h.Lockout).Unix()
		h.bans[ip] = until
		delete(h.failures, ip)
		log.Printf("talon hub: banned %s for %s after %d failed token attempts (until unix %d)",
			ip, h.Lockout, len(kept), until)
	} else {
		h.failures[ip] = kept
		log.Printf("talon hub: failed token attempt from %s (%d/%d in window)",
			ip, len(kept), h.FailThreshold)
	}
	h.saveLocked()
	h.mu.Unlock()
}

// denyWS closes the connection without sending any WebSocket or business frame.
func denyWS(w http.ResponseWriter) {
	w.Header().Set("Connection", "close")
	w.WriteHeader(http.StatusUnauthorized)
}

// --------------------------------------------------------------------- WS

// Conn is one live node WebSocket connection.
type Conn struct {
	hub    *Hub
	ws     *websocket.Conn
	nodeID string

	writeMu     sync.Mutex
	closeOnce   sync.Once
	done        chan struct{}
	outstanding atomic.Int32
}

func newConn(h *Hub, ws *websocket.Conn, nodeID string) *Conn {
	return &Conn{hub: h, ws: ws, nodeID: nodeID, done: make(chan struct{})}
}

func (c *Conn) send(v any) error {
	payload, err := marshalFrame(v)
	if err != nil {
		return err
	}
	select {
	case <-c.done:
		return errors.New("connection closed")
	default:
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	// 与 node 侧使用同一套按帧大小估算的 deadline：小帧 10 秒，大帧按
	// 20 KiB/s 的慢链路加 5 秒余量，避免把正常的慢链路判成死连接。
	_ = c.ws.SetWriteDeadline(time.Now().Add(protocol.WriteDeadlineForFrame(len(payload))))
	return c.ws.WriteMessage(websocket.TextMessage, payload)
}

// marshalFrame encodes one WS frame without HTML escaping. encoding/json's
// default escapes <, > and & as \u003c/\u003e/\u0026; for a 3 MiB fs.write
// payload that is a 6x expansion, which can push exec.start past the node's
// 8 MiB read limit. JSON outside an HTML context does not need those escapes.
func marshalFrame(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	if buf.Len() > 0 {
		buf.Truncate(buf.Len() - 1) // drop Encoder's trailing newline
	}
	return buf.Bytes(), nil
}

func (c *Conn) close() {
	c.closeOnce.Do(func() {
		close(c.done)
		_ = c.ws.Close()
	})
}

func (c *Conn) pingLoop() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-ticker.C:
			// Three unanswered pings (10s apart) means offline.
			if c.outstanding.Load() >= 3 {
				c.close()
				return
			}
			ts := time.Now().UnixMilli()
			if err := c.send(protocol.Ping{Type: "ping", TS: ts}); err != nil {
				c.close()
				return
			}
			c.outstanding.Add(1)
		}
	}
}

func (c *Conn) readLoop() {
	for {
		_ = c.ws.SetReadDeadline(time.Now().Add(45 * time.Second))
		_, payload, err := c.ws.ReadMessage()
		if err != nil {
			return
		}
		var env protocol.Envelope
		if err := json.Unmarshal(payload, &env); err != nil {
			log.Printf("talon hub: malformed frame from %s", c.nodeID)
			continue
		}
		switch env.Type {
		case "pong":
			c.outstanding.Store(0)
			c.hub.touch(c.nodeID)
		case "exec.data":
			var f protocol.ExecData
			if err := json.Unmarshal(payload, &f); err != nil {
				continue
			}
			c.hub.handleRemoteData(c.nodeID, f.ID, f.Stream, f.Data)
		case "exec.exit":
			var f protocol.ExecExit
			if err := json.Unmarshal(payload, &f); err != nil {
				continue
			}
			c.hub.handleRemoteExit(c.nodeID, f.ID, f.Code, f.DurationMS)
		case "error":
			var f protocol.ErrorFrame
			_ = json.Unmarshal(payload, &f)
			log.Printf("talon hub: node %s reported %s: %s", c.nodeID, f.Code, f.Message)
		case "hello":
			// duplicate hello: ignore
		}
	}
}

// maxConnectionsDetail is a struct (not a map) so the JSON field order follows
// the documented error body: limit then current.
type maxConnectionsDetail struct {
	Limit   int `json:"limit"`
	Current int `json:"current"`
}

// acquireConn reserves one upgraded-WebSocket slot. The check and the increment
// happen under the same lock so concurrent handshakes cannot overshoot the
// configured ceiling. A non-nil return is the pre-upgrade 503 body.
func (h *Hub) acquireConn() *APIError {
	h.mu.Lock()
	defer h.mu.Unlock()
	limit := h.MaxConnections
	current := h.wsConns
	if limit > 0 && current >= limit {
		return &APIError{
			Code:       "TOO_MANY_CONNECTIONS",
			Message:    "hub at max_connections",
			HTTPStatus: http.StatusServiceUnavailable,
			Detail:     maxConnectionsDetail{Limit: limit, Current: current},
		}
	}
	h.wsConns++
	return nil
}

func (h *Hub) releaseConn() {
	h.mu.Lock()
	if h.wsConns > 0 {
		h.wsConns--
	}
	h.mu.Unlock()
}

func (h *Hub) handleWS(w http.ResponseWriter, r *http.Request) {
	ip := h.clientIP(r)
	// A banned peer is dropped before the token is even inspected, and the
	// attempt does not extend the ban.
	if h.isBanned(ip) {
		log.Printf("talon hub: rejected connection from banned %s", ip)
		denyWS(w)
		return
	}
	// Either the existing shared/dedicated bearer token or a one-time pair
	// code. A supplied Authorization header always selects the token path, so
	// an invalid token is never rescued by a pair header.
	paired := false
	if hasBearerAuth(r) || strings.TrimSpace(r.URL.Query().Get("token")) != "" {
		if !h.nodeAuthorized(requestToken(r)) {
			h.recordFailure(ip)
			denyWS(w)
			return
		}
	} else {
		pair := strings.TrimSpace(r.Header.Get("X-Talon-Pair"))
		if pair == "" || !h.consumePairCode(pair) {
			// The same 401 is used for missing, expired and already-used
			// codes so the response does not reveal which case applied.
			h.recordFailure(ip)
			denyWS(w)
			return
		}
		paired = true
	}

	// Reject at the HTTP layer, before websocket.Upgrade, so the caller gets a
	// normal 503 instead of an established connection. Only a real upgrade
	// handshake takes a slot; ordinary HTTP requests to /hub stay uncounted.
	if websocket.IsWebSocketUpgrade(r) {
		if apiErr := h.acquireConn(); apiErr != nil {
			writeAPIError(w, apiErr)
			return
		}
		defer h.releaseConn()
	}

	up := websocket.Upgrader{
		ReadBufferSize:  32 * 1024,
		WriteBufferSize: 32 * 1024,
		CheckOrigin:     func(*http.Request) bool { return true },
	}
	ws, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	// node 会把 stdout 按 64 KiB 切片后再写 exec.data，正常情况下单帧
	// base64 后约 85 KiB。8 MiB 是保留给旧版 node / 整块 4 MiB fs.read
	// 结果的兼容上限；单帧有界，但它不能替代对输出总量的限制。
	ws.SetReadLimit(8 << 20)
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))

	_, payload, err := ws.ReadMessage()
	if err != nil {
		_ = ws.Close()
		return
	}
	var hello protocol.Hello
	if err := json.Unmarshal(payload, &hello); err != nil || hello.Type != "hello" {
		writeWSFrame(ws, protocol.ErrorFrame{Type: "error", Code: "PROTOCOL_MISMATCH", Message: "expected hello"})
		_ = ws.Close()
		return
	}
	if hello.Node.Protocol != protocol.Protocol {
		writeWSFrame(ws, protocol.ErrorFrame{
			Type:    "error",
			Code:    "PROTOCOL_MISMATCH",
			Message: fmt.Sprintf("hub speaks protocol %d", protocol.Protocol),
		})
		_ = ws.Close()
		return
	}

	c, approved, old, issued, err := h.attachNode(hello.Node, ws, paired)
	if err != nil {
		log.Printf("talon hub: cannot issue a dedicated token: %v", err)
		writeWSFrame(ws, protocol.ErrorFrame{Type: "error", Code: "INTERNAL", Message: "cannot issue node token"})
		_ = ws.Close()
		return
	}
	if old != nil {
		old.close()
	}
	if err := c.send(protocol.Welcome{
		Type:       "welcome",
		NodeID:     c.nodeID,
		Approved:   approved,
		HubVersion: h.Version,
		NodeToken:  issued,
	}); err != nil {
		c.close()
		h.detach(c)
		return
	}
	if paired {
		// Never log the code or token itself.
		log.Printf("talon hub: paired node %s (%s), dedicated token issued", c.nodeID, hello.Node.Name)
	}
	if !approved {
		_ = c.send(protocol.Pending{Type: "pending", Message: "等待 Hub 批准"})
	}

	go c.pingLoop()
	c.readLoop()
	h.detach(c)
}

func writeWSFrame(ws *websocket.Conn, v any) {
	payload, err := marshalFrame(v)
	if err != nil {
		return
	}
	_ = ws.SetWriteDeadline(time.Now().Add(protocol.WriteDeadlineForFrame(len(payload))))
	_ = ws.WriteMessage(websocket.TextMessage, payload)
}

// stableNodeID derives identity from the node name only, so a token reset does
// not orphan the node's approval record.
func stableNodeID(name string) string {
	sum := sha256.Sum256([]byte(name))
	return "n_" + hex.EncodeToString(sum[:6])
}

// attachNode registers the live connection and returns whether it is already
// approved. When paired is true, the node is approved immediately (pairing is
// itself the operator's consent), and a fresh dedicated token replaces any
// previous one for the same node id. The returned token is empty on the
// ordinary shared/dedicated-token path.
func (h *Hub) attachNode(info protocol.NodeInfo, ws *websocket.Conn, paired bool) (*Conn, bool, *Conn, string, error) {
	name := info.Name
	if name == "" {
		name = "unnamed"
	}
	// PROTOCOL.md §12: a well-formed hello.node.node_id wins over the legacy
	// hostname-derived id. A malformed claim is ignored (with a warning audit)
	// rather than allowed to create a second identity for the same node.
	derived := stableNodeID(name)
	id := derived
	claimed := strings.TrimSpace(info.NodeID)
	invalidNodeID := claimed != "" && !config.ValidNodeID(claimed)
	if claimed != "" && !invalidNodeID {
		id = claimed
	}

	// Generate the secret before taking the lock; only its hash is kept.
	var issued string
	if paired {
		token, err := config.GeneratePairToken()
		if err != nil {
			return nil, false, nil, "", err
		}
		issued = token
	}

	c := newConn(h, ws, id)

	now := time.Now().Unix()
	h.mu.Lock()
	migratedFrom := ""
	if id != derived && h.nodes[id] == nil {
		if source := h.migrationSourceLocked(derived, id); source != nil {
			migratedFrom = source.ID
			h.rekeyNodeLocked(migratedFrom, id)
		}
	}
	if migratedFrom != "" {
		h.appendAuditLocked(AuditEntry{
			TS:           now,
			Host:         migratedFrom,
			Action:       "migrated",
			ParamsDigest: migratedFrom + " -> " + id,
		})
		log.Printf("talon hub: migrated %s -> %s (%s)", migratedFrom, id, name)
	}
	if invalidNodeID {
		h.appendAuditLocked(AuditEntry{
			TS:           now,
			Host:         id,
			Action:       "warn",
			ParamsDigest: fmt.Sprintf("invalid node_id %q ignored; using %s", claimed, id),
		})
		log.Printf("talon hub: warn: invalid node_id %q from %s ignored; using %s", claimed, name, id)
	}
	// A reinstall that lost config.toml brings a new random node_id. Drop any
	// offline same-name/same-platform remnants before creating the new record,
	// so the old identity does not accumulate as a ghost (PROTOCOL.md §12.1).
	// Online records, other-platform records and built-ins are never touched.
	h.replaceStaleNodesLocked(name, info.OS, id)
	rec, exists := h.nodes[id]
	if !exists {
		rec = &NodeRecord{
			ID:           id,
			Name:         name,
			Platform:     info.OS,
			Status:       "pending",
			LastSeen:     now,
			Caps:         append([]string{}, info.Caps...),
			DisabledCaps: []string{},
			Tags:         []string{},
		}
		h.nodes[id] = rec
	} else {
		rec.Name = name
		rec.Platform = info.OS
		rec.Caps = append([]string{}, info.Caps...)
		rec.DisabledCaps = nonNil(rec.DisabledCaps)
		rec.Tags = nonNil(rec.Tags)
		// A rejected node that reconnects is normally re-queued for approval.
		// A migrated record is the exception: its Status must survive the
		// re-key byte-for-byte (PROTOCOL.md §12), including "rejected".
		if migratedFrom == "" && (rec.Status == "rejected" || rec.Status == "") {
			rec.Status = "pending"
			rec.Approved = false
		}
	}
	if paired {
		rec.Status = "approved"
		rec.Approved = true
	}
	if rec.Status == "" {
		if rec.Approved {
			rec.Status = "approved"
		} else {
			rec.Status = "pending"
		}
	}
	rec.Approved = rec.Status == "approved"
	rec.Online = true
	rec.LastSeen = now
	if rec.Caps == nil {
		rec.Caps = []string{}
	}
	rec.Tags = nonNil(rec.Tags)
	// Optional extension: new nodes report their local tags in hello. Old
	// nodes omit the field (nil/empty), which must leave Hub-side tags alone.
	// Hub-side PATCH edits (tagsPinned) take priority over a reconnect hello.
	if cleaned := config.CleanTags(info.Tags); len(cleaned) > 0 && !h.tagsPinned[id] {
		if !sameStringList(rec.Tags, cleaned) {
			rec.Tags = append([]string{}, cleaned...)
			h.appendAuditLocked(AuditEntry{
				TS:           now,
				Host:         id,
				Action:       "node.tags.updated",
				ParamsDigest: strings.Join(cleaned, ","),
			})
		}
	}
	if paired {
		h.nodeTokens[id] = tokenHash(issued)
	}
	old := h.conns[id]
	h.conns[id] = c
	h.saveLocked()
	approved := rec.Approved
	h.mu.Unlock()
	return c, approved, old, issued, nil
}

func (h *Hub) detach(c *Conn) {
	c.close()
	h.mu.Lock()
	current := h.conns[c.nodeID] == c
	if current {
		delete(h.conns, c.nodeID)
		if rec := h.nodes[c.nodeID]; rec != nil {
			rec.Online = false
			rec.LastSeen = time.Now().Unix()
		}
	}
	var runs []*ExecRun
	if current {
		for _, run := range h.execs {
			if run.NodeID == c.nodeID {
				runs = append(runs, run)
			}
		}
	}
	h.mu.Unlock()

	for _, run := range runs {
		h.finishExec(run, -1, 0, "NODE_OFFLINE")
	}
}

func (h *Hub) touch(nodeID string) {
	h.mu.Lock()
	if rec := h.nodes[nodeID]; rec != nil {
		rec.LastSeen = time.Now().Unix()
	}
	h.mu.Unlock()
}
