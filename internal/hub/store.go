package hub

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"talon/internal/executor"
)

// NodeStats is the per-node counter block returned by /nodes.
type NodeStats struct {
	Invocations  int64 `json:"invocations"`
	Succeeded    int64 `json:"succeeded"`
	Failed       int64 `json:"failed"`
	LastExitCode *int  `json:"last_exit_code,omitempty"`
}

// NodeRecord is everything the hub remembers about a node. It is persisted as
// JSON in <data-dir>/data/hub.json (SQLite is explicitly out of phase one).
type NodeRecord struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Platform     string    `json:"platform"`
	Online       bool      `json:"online"`
	Status       string    `json:"status"` // pending | approved | rejected
	Approved     bool      `json:"approved"`
	LastSeen     int64     `json:"last_seen"`
	Caps         []string  `json:"caps"`
	DisabledCaps []string  `json:"disabled_caps"`
	Tags         []string  `json:"tags"`
	Stats        NodeStats `json:"stats"`
	Builtin      bool      `json:"builtin,omitempty"`
}

type BanRecord struct {
	Until int64 `json:"until"` // unix seconds
}

type storeFile struct {
	Nodes    []*NodeRecord        `json:"nodes"`
	Bans     map[string]BanRecord `json:"bans,omitempty"`
	Failures map[string][]int64   `json:"failures,omitempty"`
	// NodeTokens maps node_id -> SHA-256 (hex) of the node's dedicated token.
	// It is kept outside NodeRecord so the hash can never leak through /nodes.
	NodeTokens map[string]string `json:"node_tokens,omitempty"`
	// TagsPinned records node ids whose tags were edited through the Hub UI
	// (PATCH /nodes/{id}). Hub edits win over a later node hello so a
	// reconnect does not silently discard the operator's change.
	TagsPinned map[string]bool `json:"tags_pinned,omitempty"`
}

func (h *Hub) storePath() string {
	return filepath.Join(h.DataDir, "data", "hub.json")
}

func (h *Hub) loadStoreLocked() {
	path := h.storePath()
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var sf storeFile
	if err := json.Unmarshal(data, &sf); err != nil {
		log.Printf("talon hub: ignoring unreadable node store: %v", err)
		return
	}
	for _, rec := range sf.Nodes {
		if rec == nil || rec.ID == "" || rec.ID == "local" {
			continue
		}
		rec.Online = false
		if rec.Status == "" {
			if rec.Approved {
				rec.Status = "approved"
			} else {
				rec.Status = "pending"
			}
		}
		rec.Approved = rec.Status == "approved"
		rec.Caps = nonNil(rec.Caps)
		rec.DisabledCaps = nonNil(rec.DisabledCaps)
		rec.Tags = nonNil(rec.Tags)
		h.nodes[rec.ID] = rec
	}
	// A token is only meaningful while its node record exists. Dropping orphan
	// hashes also makes DELETE /nodes/{id} revoke the dedicated token.
	for id, hash := range sf.NodeTokens {
		if _, ok := h.nodes[id]; !ok || !validTokenHash(hash) {
			continue
		}
		h.nodeTokens[id] = hash
	}
	for id, pinned := range sf.TagsPinned {
		if _, ok := h.nodes[id]; ok && pinned {
			h.tagsPinned[id] = true
		}
	}

	now := time.Now().Unix()
	cutoff := now - int64(h.FailWindow/time.Second)
	for ip, ban := range sf.Bans {
		if ban.Until > now {
			h.bans[ip] = ban.Until
		}
	}
	for ip, list := range sf.Failures {
		var kept []int64
		for _, ts := range list {
			if ts > cutoff {
				kept = append(kept, ts)
			}
		}
		if len(kept) > 0 {
			h.failures[ip] = kept
		}
	}
}

// saveLocked writes the node table atomically. Caller must hold h.mu.
func (h *Hub) saveLocked() {
	nodes := make([]*NodeRecord, 0, len(h.nodes))
	for _, rec := range h.nodes {
		if rec.ID == "local" {
			continue // recreated on every start, never persisted
		}
		cp := *rec
		cp.Caps = append([]string{}, rec.Caps...)
		cp.DisabledCaps = append([]string{}, rec.DisabledCaps...)
		cp.Tags = append([]string{}, rec.Tags...)
		nodes = append(nodes, &cp)
	}
	bans := make(map[string]BanRecord, len(h.bans))
	for ip, until := range h.bans {
		bans[ip] = BanRecord{Until: until}
	}
	failures := make(map[string][]int64, len(h.failures))
	for ip, list := range h.failures {
		failures[ip] = append([]int64{}, list...)
	}
	nodeTokens := make(map[string]string, len(h.nodeTokens))
	for id, hash := range h.nodeTokens {
		if _, ok := h.nodes[id]; ok {
			nodeTokens[id] = hash
		}
	}
	tagsPinned := make(map[string]bool, len(h.tagsPinned))
	for id, pinned := range h.tagsPinned {
		if _, ok := h.nodes[id]; ok && pinned {
			tagsPinned[id] = true
		}
	}
	data, err := json.MarshalIndent(storeFile{
		Nodes: nodes, Bans: bans, Failures: failures, NodeTokens: nodeTokens, TagsPinned: tagsPinned,
	}, "", "  ")
	if err != nil {
		log.Printf("talon hub: cannot encode node store: %v", err)
		return
	}
	path := h.storePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		log.Printf("talon hub: cannot create data dir: %v", err)
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		log.Printf("talon hub: cannot write node store: %v", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		log.Printf("talon hub: cannot replace node store: %v", err)
	}
}

func newLocalRecord() *NodeRecord {
	return &NodeRecord{
		ID:           "local",
		Name:         "local",
		Platform:     runtime.GOOS,
		Online:       true,
		Status:       "approved",
		Approved:     true,
		LastSeen:     time.Now().Unix(),
		Caps:         executor.Caps(),
		DisabledCaps: []string{},
		Tags:         []string{"builtin"},
		Builtin:      true,
	}
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func sameStringList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// snapshot returns a deep-enough copy safe to marshal outside the lock.
func snapshot(rec *NodeRecord) NodeRecord {
	cp := *rec
	cp.Caps = append([]string{}, rec.Caps...)
	cp.DisabledCaps = append([]string{}, rec.DisabledCaps...)
	cp.Tags = append([]string{}, rec.Tags...)
	if cp.Stats.LastExitCode != nil {
		v := *cp.Stats.LastExitCode
		cp.Stats.LastExitCode = &v
	}
	return cp
}
