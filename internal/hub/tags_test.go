package hub

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"talon/internal/protocol"
)

func attachTagsForTest(t *testing.T, h *Hub, info protocol.NodeInfo) *Conn {
	t.Helper()
	c, _, _, _, err := h.attachNode(info, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAttachNodeStoresHelloTagsAndAudits(t *testing.T) {
	h := testHub(t)
	const id = "n_aa11bb22cc33"
	attachTagsForTest(t, h, protocol.NodeInfo{
		Name:     "box",
		NodeID:   id,
		OS:       "windows",
		Protocol: protocol.Protocol,
		Tags:     []string{" 生产 ", "华东", "生产", "", "   "},
	})

	h.mu.RLock()
	rec := h.nodes[id]
	if rec == nil {
		h.mu.RUnlock()
		t.Fatal("node record missing")
	}
	if len(rec.Tags) != 2 || rec.Tags[0] != "生产" || rec.Tags[1] != "华东" {
		h.mu.RUnlock()
		t.Fatalf("rec.Tags = %v, want [生产 华东]", rec.Tags)
	}
	found := false
	for _, e := range h.audits {
		if e.Action == "node.tags.updated" && e.Host == id && strings.Contains(e.ParamsDigest, "生产") {
			found = true
		}
	}
	h.mu.RUnlock()
	if !found {
		t.Fatal("missing node.tags.updated audit entry")
	}
}

func TestLegacyHelloWithoutTagsPreservesHubTags(t *testing.T) {
	h := testHub(t)
	const id = "n_aa11bb22cc33"
	attachTagsForTest(t, h, protocol.NodeInfo{
		Name: "box", NodeID: id, OS: "windows", Protocol: protocol.Protocol,
		Tags: []string{"生产"},
	})
	// Simulate an operator editing tags in the Hub UI.
	req := httptest.NewRequest(http.MethodPatch, "/nodes/"+id, strings.NewReader(`{"tags":["manual"]}`))
	rec := httptest.NewRecorder()
	h.patchNode(rec, req, id)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status = %d, body=%s", rec.Code, rec.Body.String())
	}

	// An old node reconnect sent no tags: Hub tags must stay.
	attachTagsForTest(t, h, protocol.NodeInfo{
		Name: "box", NodeID: id, OS: "windows", Protocol: protocol.Protocol,
	})
	h.mu.RLock()
	got := append([]string{}, h.nodes[id].Tags...)
	h.mu.RUnlock()
	if len(got) != 1 || got[0] != "manual" {
		t.Fatalf("legacy hello overwrote tags: %v", got)
	}

	// A new node reconnect reporting local tags also must not override a
	// manual Hub edit (Hub edits have higher priority).
	attachTagsForTest(t, h, protocol.NodeInfo{
		Name: "box", NodeID: id, OS: "windows", Protocol: protocol.Protocol,
		Tags: []string{"node-local"},
	})
	h.mu.RLock()
	got = append([]string{}, h.nodes[id].Tags...)
	h.mu.RUnlock()
	if len(got) != 1 || got[0] != "manual" {
		t.Fatalf("node hello overwrote Hub-edited tags: %v", got)
	}
}

func TestNodeHelloCanUpdateItsOwnPreviousTags(t *testing.T) {
	h := testHub(t)
	const id = "n_aa11bb22cc44"
	attachTagsForTest(t, h, protocol.NodeInfo{
		Name: "box", NodeID: id, OS: "windows", Protocol: protocol.Protocol,
		Tags: []string{"old"},
	})
	// Nobody edited tags on the Hub, so a reconnect with new local tags should
	// update the Hub record and return to reporting.
	attachTagsForTest(t, h, protocol.NodeInfo{
		Name: "box", NodeID: id, OS: "windows", Protocol: protocol.Protocol,
		Tags: []string{"new-a", "new-b"},
	})
	h.mu.RLock()
	got := append([]string{}, h.nodes[id].Tags...)
	h.mu.RUnlock()
	if len(got) != 2 || got[0] != "new-a" || got[1] != "new-b" {
		t.Fatalf("rec.Tags after reconnect = %v", got)
	}
}

func TestLegacyHelloWithoutTagsLeavesEmptyTagsEmpty(t *testing.T) {
	h := testHub(t)
	const id = "n_aa11bb22cc55"
	attachTagsForTest(t, h, protocol.NodeInfo{
		Name: "old", NodeID: id, OS: "linux", Protocol: protocol.Protocol,
	})
	h.mu.RLock()
	rec := h.nodes[id]
	h.mu.RUnlock()
	if rec == nil {
		t.Fatal("record missing")
	}
	if len(rec.Tags) != 0 {
		t.Fatalf("old node tags = %v, want empty", rec.Tags)
	}
}
