package hub

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

const (
	pairCodeTTL  = 10 * time.Minute
	maxPairCodes = 8
)

// pairCode is one outstanding one-time pairing credential. It lives only in
// memory; surviving a hub restart is not part of the contract, and keeping it
// out of hub.json means an unused code can never be recovered from disk.
type pairCode struct {
	code      string
	name      string
	issuedAt  time.Time
	expiresAt time.Time
}

// newPairCode returns a code in the contract's XXXX-XXXX uppercase-hex form.
func newPairCode() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	s := strings.ToUpper(hex.EncodeToString(b[:]))
	return s[:4] + "-" + s[4:], nil
}

// normalizePairCode accepts the canonical uppercase form and, for operator
// convenience, the same value typed in lowercase. Anything else is rejected
// without trying to guess what the caller meant.
func normalizePairCode(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if len(s) != 9 || s[4] != '-' {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if i == 4 {
			continue
		}
		c := s[i]
		if (c < '0' || c > '9') && (c < 'A' || c > 'F') {
			return ""
		}
	}
	return s
}

// issuePairCodeLocked creates a code and enforces the eight-outstanding-code
// cap by evicting the oldest. Expired codes are pruned first. Caller holds
// h.mu.
func (h *Hub) issuePairCodeLocked(name string, now time.Time) (pairCode, error) {
	for code, pc := range h.pairCodes {
		if !pc.expiresAt.After(now) {
			delete(h.pairCodes, code)
		}
	}

	var code string
	for attempt := 0; attempt < 10; attempt++ {
		candidate, err := newPairCode()
		if err != nil {
			return pairCode{}, err
		}
		if _, exists := h.pairCodes[candidate]; !exists {
			code = candidate
			break
		}
	}
	if code == "" {
		return pairCode{}, errors.New("could not allocate a unique pair code")
	}

	if len(h.pairCodes) >= maxPairCodes {
		oldest := ""
		var oldestAt time.Time
		for candidate, pc := range h.pairCodes {
			if oldest == "" || pc.issuedAt.Before(oldestAt) {
				oldest = candidate
				oldestAt = pc.issuedAt
			}
		}
		if oldest != "" {
			delete(h.pairCodes, oldest)
		}
	}

	pc := pairCode{
		code:      code,
		name:      name,
		issuedAt:  now,
		expiresAt: now.Add(pairCodeTTL),
	}
	h.pairCodes[code] = pc
	return pc, nil
}

// consumePairCode atomically validates and redeems a code. A missing, expired
// or already-used code all return false; callers must collapse those cases into
// one opaque 401.
func (h *Hub) consumePairCode(raw string) bool {
	code := normalizePairCode(raw)
	if code == "" {
		return false
	}
	now := time.Now()

	h.mu.Lock()
	defer h.mu.Unlock()
	pc, ok := h.pairCodes[code]
	if !ok {
		return false
	}
	if !pc.expiresAt.After(now) {
		delete(h.pairCodes, code)
		return false
	}
	delete(h.pairCodes, code)
	return true
}

// handlePairCode implements POST /pair/code. It is reached only after the
// ordinary admin authorization check in handleAPI, so a dedicated node token
// cannot mint codes.
func (h *Hub) handlePairCode(w http.ResponseWriter, r *http.Request) {
	if !allowMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	// The body is optional; an empty request is equivalent to {"name":""}.
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeAPIError(w, apiError("INTERNAL", "invalid JSON body: "+err.Error(), 400))
		return
	}
	name := strings.TrimSpace(body.Name)

	h.mu.Lock()
	pc, err := h.issuePairCodeLocked(name, time.Now())
	h.mu.Unlock()
	if err != nil {
		writeAPIError(w, apiError("INTERNAL", "cannot generate pair code: "+err.Error(), 500))
		return
	}

	// Log the action, never the code.
	log.Printf("talon hub: pair/code issued (expires unix %d)", pc.expiresAt.Unix())
	writeJSON(w, http.StatusOK, map[string]any{
		"code":       pc.code,
		"expires_at": pc.expiresAt.Unix(),
		"name":       pc.name,
	})
}

// tokenHash is the persisted representation of a dedicated node token.
func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func validTokenHash(hash string) bool {
	if len(hash) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(hash)
	return err == nil
}
