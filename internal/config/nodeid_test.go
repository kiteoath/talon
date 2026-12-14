package config

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

var nodeIDPattern = regexp.MustCompile(`^n_[0-9a-f]{12}$`)

func TestEnsureNodeIDGeneratesAndIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	id, err := EnsureNodeID(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !nodeIDPattern.MatchString(id) {
		t.Fatalf("node_id = %q, want n_ + 12 lowercase hex", id)
	}
	if !ValidNodeID(id) {
		t.Fatalf("ValidNodeID(%q) = false", id)
	}
	v, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if v.NodeID != id {
		t.Fatalf("persisted node_id = %q, want %q", v.NodeID, id)
	}
	again, err := EnsureNodeID(dir)
	if err != nil {
		t.Fatal(err)
	}
	if again != id {
		t.Fatalf("second EnsureNodeID = %q, want %q", again, id)
	}
}

func TestEnsureNodeIDKeepsHandEditedID(t *testing.T) {
	dir := t.TempDir()
	const edited = "n_0123456789ab"
	if err := SaveNode(dir, Values{Hub: "ws://h/hub", Token: "tln_x", Name: "n", NodeID: edited}); err != nil {
		t.Fatal(err)
	}
	id, err := EnsureNodeID(dir)
	if err != nil {
		t.Fatal(err)
	}
	if id != edited {
		t.Fatalf("node_id = %q, want %q", id, edited)
	}
}

func TestEnsureNodeIDPersistFailureReturnsEmpty(t *testing.T) {
	base := t.TempDir()
	blocker := filepath.Join(base, "blocked")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, err := EnsureNodeID(filepath.Join(blocker, "node"))
	if err == nil {
		t.Fatal("EnsureNodeID succeeded under an unwritable path")
	}
	if id != "" {
		t.Fatalf("node_id = %q, want empty on persist failure", id)
	}
}

func TestSaveNodePreservesExistingNodeID(t *testing.T) {
	dir := t.TempDir()
	const id = "n_aaaabbbbcccc"
	if err := SaveNode(dir, Values{Hub: "ws://h/hub", Token: "tln_x", Name: "n", NodeID: id}); err != nil {
		t.Fatal(err)
	}
	// UI settings pages and SaveNodeToken build Values without NodeID.
	if err := SaveNode(dir, Values{Hub: "ws://h2/hub", Token: "tln_y", Name: "n2"}); err != nil {
		t.Fatal(err)
	}
	v, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if v.NodeID != id {
		t.Fatalf("node_id after plain SaveNode = %q, want %q", v.NodeID, id)
	}
	if err := SaveNodeToken(dir, "tln_p_new"); err != nil {
		t.Fatal(err)
	}
	v, _ = Load(dir)
	if v.NodeID != id {
		t.Fatalf("node_id after SaveNodeToken = %q, want %q", v.NodeID, id)
	}
	if err := SaveHub(dir, "tln_hub"); err != nil {
		t.Fatal(err)
	}
	v, _ = Load(dir)
	if v.NodeID != id {
		t.Fatalf("node_id after SaveHub = %q, want %q", v.NodeID, id)
	}
}

func TestValidNodeID(t *testing.T) {
	valid := []string{"n_0123456789ab", "n_ffffffffffff", "n_000000000000"}
	for _, id := range valid {
		if !ValidNodeID(id) {
			t.Errorf("ValidNodeID(%q) = false", id)
		}
	}
	invalid := []string{
		"", "n_", "n_0123456789a", "n_0123456789abc", "n_0123456789AB",
		"n_0123456789ag", "x_0123456789ab", "0123456789ab", " n_0123456789ab",
		"n_0123456789ab ", "n_0123456789a\x00",
	}
	for _, id := range invalid {
		if ValidNodeID(id) {
			t.Errorf("ValidNodeID(%q) = true", id)
		}
	}
}
