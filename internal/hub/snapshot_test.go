package hub

import "testing"

func TestSnapshotCountsOnlineAndTotal(t *testing.T) {
	h := New(Config{DataDir: t.TempDir(), NodeToken: "tln_test"})
	h.mu.Lock()
	h.nodes["online-a"] = &NodeRecord{ID: "online-a", Online: true}
	h.nodes["offline-b"] = &NodeRecord{ID: "offline-b", Online: false}
	h.nodes["online-c"] = &NodeRecord{ID: "online-c", Online: true}
	h.mu.Unlock()

	online, total := h.Snapshot()
	// The built-in local record is online in its initial state, so it adds one
	// to both counters.
	if online != 3 || total != 4 {
		t.Fatalf("Snapshot() = (%d, %d), want (3, 4)", online, total)
	}
}

func TestSnapshotNilHub(t *testing.T) {
	var h *Hub
	if online, total := h.Snapshot(); online != 0 || total != 0 {
		t.Fatalf("nil Snapshot() = (%d, %d)", online, total)
	}
}
