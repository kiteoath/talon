package hub

import (
	"strings"
	"testing"

	"talon/internal/protocol"
)

func testHub(t *testing.T) *Hub {
	t.Helper()
	return New(Config{DataDir: t.TempDir(), NodeToken: "shared", FailThreshold: 100})
}

// attachForTest registers a hello without a real WebSocket. attachNode does not
// touch ws on this path (the caller handles welcome/ping afterwards), so nil is
// safe; tests never close these conns.
func attachForTest(t *testing.T, h *Hub, name, nodeID string, paired bool) *Conn {
	t.Helper()
	c, _, _, _, err := h.attachNode(protocol.NodeInfo{
		Name: name, NodeID: nodeID, OS: "test", Protocol: protocol.Protocol,
	}, nil, paired)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAttachNodeUsesPersistentNodeID(t *testing.T) {
	h := testHub(t)
	const id = "n_001122334455"
	c := attachForTest(t, h, "box", id, false)
	if c.nodeID != id {
		t.Fatalf("conn node id = %q, want %q", c.nodeID, id)
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	rec := h.nodes[id]
	if rec == nil {
		t.Fatalf("no record under %q; records=%v", id, len(h.nodes))
	}
	if rec.Name != "box" || rec.Status != "pending" {
		t.Fatalf("record = %+v", rec)
	}
	if h.nodes[stableNodeID("box")] != nil {
		t.Fatal("derived-id record was created for a node that supplied node_id")
	}
}

func TestAttachNodeMigratesDerivedRecord(t *testing.T) {
	h := testHub(t)
	const name = "legacy-box"
	derived := stableNodeID(name)
	token := "tln_p_legacy"
	h.mu.Lock()
	h.nodes[derived] = &NodeRecord{
		ID:           derived,
		Name:         name,
		Status:       "approved",
		Approved:     true,
		Tags:         []string{"prod"},
		DisabledCaps: []string{"fs.write"},
		Caps:         []string{"shell.exec"},
		Online:       false,
	}
	h.nodeTokens[derived] = tokenHash(token)
	h.mu.Unlock()

	const newID = "n_aaaabbbbcccc"
	c := attachForTest(t, h, name, newID, false)
	if c.nodeID != newID {
		t.Fatalf("conn node id = %q, want %q", c.nodeID, newID)
	}

	h.mu.RLock()
	rec := h.nodes[newID]
	if rec == nil {
		h.mu.RUnlock()
		t.Fatal("record was not re-keyed to the new id")
	}
	if h.nodes[derived] != nil {
		h.mu.RUnlock()
		t.Fatal("old derived-id record still present")
	}
	if rec.Status != "approved" || !rec.Approved {
		h.mu.RUnlock()
		t.Fatalf("status lost in migration: %+v", rec)
	}
	if len(rec.Tags) != 1 || rec.Tags[0] != "prod" {
		h.mu.RUnlock()
		t.Fatalf("tags lost in migration: %v", rec.Tags)
	}
	if len(rec.DisabledCaps) != 1 || rec.DisabledCaps[0] != "fs.write" {
		h.mu.RUnlock()
		t.Fatalf("disabled caps lost in migration: %v", rec.DisabledCaps)
	}
	if got := h.nodeTokens[newID]; got != tokenHash(token) {
		h.mu.RUnlock()
		t.Fatalf("token hash was not moved: %q", got)
	}
	if _, ok := h.nodeTokens[derived]; ok {
		h.mu.RUnlock()
		t.Fatal("old token hash key still present")
	}
	h.mu.RUnlock()

	found := false
	h.mu.RLock()
	for _, e := range h.audits {
		if e.Action == "migrated" && strings.Contains(e.ParamsDigest, derived) && strings.Contains(e.ParamsDigest, newID) {
			found = true
		}
	}
	h.mu.RUnlock()
	if !found {
		t.Fatal("no migrated audit entry")
	}

	// Idempotence: reconnecting with the same id must not migrate again or
	// resurrect the old record.
	auditsBefore := len(h.audits)
	attachForTest(t, h, name, newID, false)
	h.mu.RLock()
	defer h.mu.RUnlock()
	if len(h.audits) != auditsBefore {
		t.Fatalf("second attach wrote %d audit rows, want 0", len(h.audits)-auditsBefore)
	}
	if h.nodes[derived] != nil {
		t.Fatal("reconnect resurrected the old derived record")
	}
	if got := len(h.audits); got == 0 {
		t.Fatal("audit history unexpectedly empty")
	}
}

func TestAttachNodeMigrationPreservesRejectedStatus(t *testing.T) {
	h := testHub(t)
	const name = "rejected-box"
	derived := stableNodeID(name)
	h.mu.Lock()
	h.nodes[derived] = &NodeRecord{
		ID: derived, Name: name, Status: "rejected", Approved: false,
		DisabledCaps: []string{}, Tags: []string{},
	}
	h.mu.Unlock()

	const newID = "n_999999999999"
	attachForTest(t, h, name, newID, false)
	h.mu.RLock()
	defer h.mu.RUnlock()
	rec := h.nodes[newID]
	if rec == nil {
		t.Fatal("record not migrated")
	}
	if rec.Status != "rejected" {
		t.Fatalf("status = %q, want rejected", rec.Status)
	}
	if rec.Approved {
		t.Fatal("rejected record became approved")
	}
}

func TestAttachNodeSameNameDifferentIDsAreIndependent(t *testing.T) {
	h := testHub(t)
	const name = "same-hostname"
	attachForTest(t, h, name, "n_000000000001", false)
	attachForTest(t, h, name, "n_000000000002", false)

	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.nodes["n_000000000001"] == nil || h.nodes["n_000000000002"] == nil {
		t.Fatalf("expected two independent records, got %d", len(h.nodes))
	}
	if h.nodes["n_000000000001"].Name != name || h.nodes["n_000000000002"].Name != name {
		t.Fatal("record names incorrect")
	}
}

func TestAttachNodeDoesNotReclaimOfflineSameNameRecord(t *testing.T) {
	h := testHub(t)
	const name = "roaming-box"
	oldID := "n_111111111111"
	h.mu.Lock()
	h.nodes[oldID] = &NodeRecord{
		ID: oldID, Name: name, Status: "approved", Approved: true,
		DisabledCaps: []string{}, Tags: []string{},
	}
	h.mu.Unlock()

	// A different machine that happens to share the hostname is offline too:
	// PROTOCOL.md §12 requires two independent records, and the newcomer must
	// not inherit the old record's approval.
	const newID = "n_222222222222"
	attachForTest(t, h, name, newID, false)
	h.mu.RLock()
	defer h.mu.RUnlock()
	if rec := h.nodes[oldID]; rec == nil || rec.Status != "approved" {
		t.Fatalf("offline same-name record was touched: %+v", rec)
	}
	if rec := h.nodes[newID]; rec == nil || rec.Status != "pending" || rec.Approved {
		t.Fatalf("new record = %+v, want independent pending", h.nodes[newID])
	}
}

func TestAttachNodeDoesNotStealOnlineSameNameRecord(t *testing.T) {
	h := testHub(t)
	const name = "shared-name"
	attachForTest(t, h, name, "n_333333333333", false)

	// Second machine with the same hostname: first record is online, and it
	// must stay a separate record.
	attachForTest(t, h, name, "n_444444444444", false)
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.nodes["n_333333333333"] == nil || h.nodes["n_444444444444"] == nil {
		t.Fatal("online same-name record was overwritten")
	}
}

func TestAttachNodeInvalidNodeIDFallsBackWithWarnAudit(t *testing.T) {
	h := testHub(t)
	const name = "bad-id-box"
	c := attachForTest(t, h, name, "NOPE", false)
	if want := stableNodeID(name); c.nodeID != want {
		t.Fatalf("conn node id = %q, want derived %q", c.nodeID, want)
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.nodes[c.nodeID] == nil {
		t.Fatal("derived record missing")
	}
	found := false
	for _, e := range h.audits {
		if e.Action == "warn" && strings.Contains(e.ParamsDigest, "NOPE") {
			found = true
		}
	}
	if !found {
		t.Fatal("no warn audit for malformed node_id")
	}
}
