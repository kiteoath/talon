package hub

import (
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"
)

// replaceStaleNodesLocked removes offline records that represent the same node
// before a freshly registered record is created. A node reinstall that lost
// config.toml generates a new random node_id, so without this cleanup every
// reinstall leaves a ghost entry behind.
//
// A record is replaced only when all of the following hold:
//   - it is not the record being registered now (newID),
//   - it is offline and has no live connection,
//   - its name matches after trimming surrounding whitespace,
//   - its platform matches (case-insensitive, surrounding whitespace ignored),
//   - it is not a built-in record (local is never removable).
//
// An online same-name record is deliberately left alone: it may be another
// machine with the same hostname, or the old and new processes are running at
// the same time. The old record's dedicated token hash is dropped as well, so a
// deleted identity cannot reconnect with a credential the hub still knows.
//
// The audit row is written before each deletion. Cleanup is best-effort: a
// failure is only logged and never fails the registration that triggered it.
//
// Caller must hold h.mu.
func (h *Hub) replaceStaleNodesLocked(name, platform, newID string) (replaced int) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("talon hub: stale node cleanup failed (registration continues): %v", r)
		}
	}()

	name = strings.TrimSpace(name)
	platform = strings.TrimSpace(platform)

	var stale []*NodeRecord
	for id, rec := range h.nodes {
		if rec == nil || id == newID || id == "local" || rec.Builtin {
			continue
		}
		// Online is the primary signal, but a live connection always wins:
		// deleting a record that still has a conn would orphan the connection.
		if rec.Online || h.conns[id] != nil {
			continue
		}
		if strings.TrimSpace(rec.Name) != name {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(rec.Platform), platform) {
			continue
		}
		stale = append(stale, rec)
	}
	// Deterministic order keeps audit rows and logs stable when there are
	// several leftovers (map iteration order is random).
	sort.Slice(stale, func(i, j int) bool {
		if stale[i].LastSeen != stale[j].LastSeen {
			return stale[i].LastSeen < stale[j].LastSeen
		}
		return stale[i].ID < stale[j].ID
	})

	now := time.Now().Unix()
	for _, old := range stale {
		h.appendAuditLocked(AuditEntry{
			TS:     now,
			Host:   newID,
			Action: "node.replaced",
			ParamsDigest: fmt.Sprintf(
				"old_id=%s new_id=%s name=%s platform=%s last_seen=%s",
				old.ID, newID, name, platform, strconv.FormatInt(old.LastSeen, 10),
			),
		})
		delete(h.nodes, old.ID)
		delete(h.nodeTokens, old.ID)
		delete(h.tagsPinned, old.ID)
		log.Printf("talon hub: replaced stale offline node %s (%s, %s, last_seen=%d) with %s",
			old.ID, name, platform, old.LastSeen, newID)
		replaced++
	}
	return replaced
}
