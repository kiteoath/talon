package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"talon/internal/protocol"
)

var pairCodePattern = regexp.MustCompile(`^[0-9A-F]{4}-[0-9A-F]{4}$`)

func newPairTestHub(t *testing.T, dir, shared string) (*Hub, *httptest.Server) {
	t.Helper()
	h := New(Config{
		DataDir:       dir,
		NodeToken:     shared,
		FailThreshold: 100, // isolates these tests from the failed-attempt ban
	})
	srv := httptest.NewServer(h.routes())
	t.Cleanup(srv.Close)
	return h, srv
}

func issuePairViaAPI(t *testing.T, srv *httptest.Server, shared, name string) (code string, expiresAt int64) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"name": name})
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/pair/code", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+shared)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /pair/code = %d", resp.StatusCode)
	}
	var out struct {
		Code      string `json:"code"`
		ExpiresAt int64  `json:"expires_at"`
		Name      string `json:"name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if !pairCodePattern.MatchString(out.Code) {
		t.Fatalf("code = %q, want XXXX-XXXX uppercase hex", out.Code)
	}
	if out.Name != name {
		t.Fatalf("name = %q, want %q", out.Name, name)
	}
	return out.Code, out.ExpiresAt
}

func dialNode(t *testing.T, srv *httptest.Server, header http.Header, name string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/hub"
	ws, resp, err := websocket.DefaultDialer.Dial(url, header)
	if err != nil {
		return nil, resp, err
	}
	hello := protocol.Hello{
		Type: "hello",
		Node: protocol.NodeInfo{Name: name, OS: "test", Protocol: protocol.Protocol},
	}
	if err := ws.WriteJSON(hello); err != nil {
		t.Fatal(err)
	}
	return ws, resp, nil
}

func readWelcome(t *testing.T, ws *websocket.Conn) protocol.Welcome {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, payload, err := ws.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	var w protocol.Welcome
	if err := json.Unmarshal(payload, &w); err != nil {
		t.Fatal(err)
	}
	if w.Type != "welcome" {
		t.Fatalf("frame type = %q, want welcome (%s)", w.Type, payload)
	}
	return w
}

func TestPairCodeIssueFormatTTLAndCap(t *testing.T) {
	h, _ := newPairTestHub(t, t.TempDir(), "shared")

	now := time.Now()
	h.mu.Lock()
	pc, err := h.issuePairCodeLocked("note", now)
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if !pairCodePattern.MatchString(pc.code) {
		t.Fatalf("code = %q", pc.code)
	}
	if got := pc.expiresAt.Sub(now); got != pairCodeTTL {
		t.Fatalf("ttl = %s, want %s", got, pairCodeTTL)
	}

	var codes []string
	for i := 0; i < maxPairCodes+1; i++ {
		h.mu.Lock()
		extra, err := h.issuePairCodeLocked("", now.Add(time.Duration(i)*time.Millisecond))
		h.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		codes = append(codes, extra.code)
	}
	h.mu.RLock()
	active := len(h.pairCodes)
	h.mu.RUnlock()
	if active != maxPairCodes {
		t.Fatalf("active codes = %d, want %d", active, maxPairCodes)
	}
	if h.consumePairCode(pc.code) {
		t.Fatalf("oldest code %s should have been evicted", pc.code)
	}
	if h.consumePairCode(codes[0]) {
		t.Fatalf("second-oldest code %s should have been evicted", codes[0])
	}
	if !h.consumePairCode(codes[len(codes)-1]) {
		t.Fatalf("newest code %s should still be usable", codes[len(codes)-1])
	}
}

func TestPairCodeSingleUseAndExpiry(t *testing.T) {
	h, _ := newPairTestHub(t, t.TempDir(), "shared")

	now := time.Now()
	h.mu.Lock()
	pc, _ := h.issuePairCodeLocked("", now)
	h.mu.Unlock()
	if !h.consumePairCode(strings.ToLower(pc.code)) {
		t.Fatal("lowercase copy of a valid code should be accepted once")
	}
	if h.consumePairCode(pc.code) {
		t.Fatal("a consumed code was accepted twice")
	}

	h.mu.Lock()
	expired, _ := h.issuePairCodeLocked("", now.Add(-pairCodeTTL-time.Minute))
	h.mu.Unlock()
	if h.consumePairCode(expired.code) {
		t.Fatal("an expired code was accepted")
	}
	h.mu.RLock()
	_, still := h.pairCodes[expired.code]
	h.mu.RUnlock()
	if still {
		t.Fatal("expired code was not pruned on use")
	}
}

func TestPairHandshakeIssuesPersistentDedicatedToken(t *testing.T) {
	dir := t.TempDir()
	const shared = "tln_shared_for_test"
	h, srv := newPairTestHub(t, dir, shared)

	code, expiresAt := issuePairViaAPI(t, srv, shared, "老王的笔记本")
	delta := time.Until(time.Unix(expiresAt, 0))
	if delta < 9*time.Minute+50*time.Second || delta > 10*time.Minute+10*time.Second {
		t.Fatalf("expires_at is %s away, want about 10 minutes", delta)
	}

	header := http.Header{}
	header.Set("X-Talon-Pair", code)
	ws, resp, err := dialNode(t, srv, header, "pair-node")
	if err != nil {
		t.Fatalf("pair dial: %v (resp %v)", err, resp)
	}
	w := readWelcome(t, ws)
	_ = ws.Close()
	if !w.Approved {
		t.Fatal("paired node was not auto-approved")
	}
	if !strings.HasPrefix(w.NodeToken, "tln_p_") {
		t.Fatalf("welcome node_token = %q, want tln_p_ prefix", w.NodeToken)
	}

	h.mu.RLock()
	stored, ok := h.nodeTokens[w.NodeID]
	h.mu.RUnlock()
	if !ok || stored != tokenHash(w.NodeToken) {
		t.Fatalf("hub did not store the SHA-256 of the issued token")
	}

	// The code is one-time: the same value now fails with an opaque 401.
	header2 := http.Header{}
	header2.Set("X-Talon-Pair", code)
	_, resp2, err := dialNode(t, srv, header2, "pair-node")
	if err == nil {
		t.Fatal("a used pair code was accepted")
	}
	if resp2 == nil || resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("used code status = %v, want 401", resp2)
	}

	// The dedicated token reconnects as the same, already-approved node.
	header3 := http.Header{}
	header3.Set("Authorization", "Bearer "+w.NodeToken)
	ws3, _, err := dialNode(t, srv, header3, "pair-node")
	if err != nil {
		t.Fatalf("dedicated token dial: %v", err)
	}
	w3 := readWelcome(t, ws3)
	_ = ws3.Close()
	if !w3.Approved || w3.NodeToken != "" {
		t.Fatalf("reconnect welcome = %+v, want approved and no new token", w3)
	}

	// The dedicated token may not touch the management API.
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/nodes", nil)
	req.Header.Set("Authorization", "Bearer "+w.NodeToken)
	resp4, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp4.Body.Close()
	if resp4.StatusCode != http.StatusUnauthorized {
		t.Fatalf("dedicated token on /nodes = %d, want 401", resp4.StatusCode)
	}

	// hub.json contains only the hash, never the plaintext token.
	raw, err := os.ReadFile(filepath.Join(dir, "data", "hub.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(w.NodeToken)) {
		t.Fatal("hub.json contains the plaintext dedicated token")
	}
	if !bytes.Contains(raw, []byte("node_tokens")) || !bytes.Contains(raw, []byte(stored)) {
		t.Fatalf("hub.json does not contain the token hash: %s", raw)
	}

	// A restarted hub (same data-dir) still accepts the dedicated token.
	h2, srv2 := newPairTestHub(t, dir, shared)
	if h2.nodeTokens[w.NodeID] != stored {
		t.Fatal("dedicated token hash was not reloaded")
	}
	ws5, _, err := dialNode(t, srv2, header3, "pair-node")
	if err != nil {
		t.Fatalf("dial after restart: %v", err)
	}
	w5 := readWelcome(t, ws5)
	_ = ws5.Close()
	if !w5.Approved {
		t.Fatal("node lost approval after hub restart")
	}

	// The shared token path still works and does not mint another token.
	header6 := http.Header{}
	header6.Set("Authorization", "Bearer "+shared)
	ws6, _, err := dialNode(t, srv2, header6, "shared-node")
	if err != nil {
		t.Fatalf("shared token dial: %v", err)
	}
	w6 := readWelcome(t, ws6)
	_ = ws6.Close()
	if w6.NodeToken != "" {
		t.Fatal("shared-token handshake unexpectedly returned a dedicated token")
	}
}

func TestRepairOverwritesDedicatedToken(t *testing.T) {
	_, srv := newPairTestHub(t, t.TempDir(), "shared")

	first := issuePairCode(t, srv, "repair-node")
	second := issuePairCode(t, srv, "repair-node")
	if first == second {
		t.Fatal("two pair codes unexpectedly identical")
	}

	token1 := pairAndGetToken(t, srv, first, "repair-node")
	token2 := pairAndGetToken(t, srv, second, "repair-node")
	if token1 == token2 {
		t.Fatal("repair did not replace the dedicated token")
	}

	oldHeader := http.Header{}
	oldHeader.Set("Authorization", "Bearer "+token1)
	if _, resp, err := dialNode(t, srv, oldHeader, "repair-node"); err == nil {
		t.Fatal("the old dedicated token still works after re-pairing")
	} else if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old token status = %v, want 401", resp)
	}

	newHeader := http.Header{}
	newHeader.Set("Authorization", "Bearer "+token2)
	ws, _, err := dialNode(t, srv, newHeader, "repair-node")
	if err != nil {
		t.Fatalf("new dedicated token rejected: %v", err)
	}
	_ = ws.Close()
}

func TestPairCodeEndpointBodyIsOptional(t *testing.T) {
	_, srv := newPairTestHub(t, t.TempDir(), "shared")
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/pair/code", nil)
	req.Header.Set("Authorization", "Bearer shared")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty POST /pair/code = %d", resp.StatusCode)
	}
	var out struct {
		Code string `json:"code"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if !pairCodePattern.MatchString(out.Code) || out.Name != "" {
		t.Fatalf("response = %+v", out)
	}
}

func issuePairCode(t *testing.T, srv *httptest.Server, name string) string {
	t.Helper()
	code, _ := issuePairViaAPI(t, srv, "shared", name)
	return code
}

func pairAndGetToken(t *testing.T, srv *httptest.Server, code, name string) string {
	t.Helper()
	header := http.Header{}
	header.Set("X-Talon-Pair", code)
	ws, _, err := dialNode(t, srv, header, name)
	if err != nil {
		t.Fatalf("pair dial: %v", err)
	}
	defer ws.Close()
	w := readWelcome(t, ws)
	if !w.Approved || !strings.HasPrefix(w.NodeToken, "tln_p_") {
		t.Fatalf("pair welcome = %+v", w)
	}
	return w.NodeToken
}

func TestPairExpiredCodeGetsOpaque401(t *testing.T) {
	h, srv := newPairTestHub(t, t.TempDir(), "shared")
	code := "A1B2-C3D4"
	h.mu.Lock()
	h.pairCodes[code] = pairCode{
		code:      code,
		issuedAt:  time.Now().Add(-pairCodeTTL - time.Minute),
		expiresAt: time.Now().Add(-time.Minute),
	}
	h.mu.Unlock()

	header := http.Header{}
	header.Set("X-Talon-Pair", code)
	_, resp, err := dialNode(t, srv, header, "expired-node")
	if err == nil {
		t.Fatal("an expired pair code was accepted")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired code status = %v, want 401", resp)
	}

	h.mu.RLock()
	_, still := h.pairCodes[code]
	h.mu.RUnlock()
	if still {
		t.Fatal("expired code was not removed")
	}
}

func TestPairBadCodeGetsOpaque401(t *testing.T) {
	_, srv := newPairTestHub(t, t.TempDir(), "shared")
	for _, code := range []string{"not-a-code", "0000-0000", "ZZZZ-ZZZZ"} {
		header := http.Header{}
		header.Set("X-Talon-Pair", code)
		_, resp, err := dialNode(t, srv, header, fmt.Sprintf("bad-%s", code))
		if err == nil {
			t.Fatalf("bad code %q was accepted", code)
		}
		if resp == nil || resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("bad code %q status = %v, want 401", code, resp)
		}
	}
}
