package hub

// migrationSourceLocked returns the record to re-key to id: only the legacy
// hostname-derived record is ever migrated (PROTOCOL.md §12). Anything else —
// including a same-name offline record left by another machine — must be
// registered as its own identity.
//
// Do not fall back to matching by name: two machines with the same hostname are
// a legitimate scenario, so guessing by name would merge them into one record
// and could hand the newcomer the offline machine's approval.
//
// Caller must hold h.mu and must already have checked h.nodes[id] == nil.
func (h *Hub) migrationSourceLocked(derived, id string) *NodeRecord {
	if id == derived {
		return nil
	}
	return h.nodes[derived]
}

// rekeyNodeLocked moves one record and its dedicated token hash to newID. The
// caller has verified that newID is free. Status/Approved/Tags/DisabledCaps/
// Stats are carried over untouched so migration never re-approves or rejects a
// node.
func (h *Hub) rekeyNodeLocked(oldID, newID string) {
	rec := h.nodes[oldID]
	if rec == nil {
		return
	}
	delete(h.nodes, oldID)
	rec.ID = newID
	h.nodes[newID] = rec
	if hash, ok := h.nodeTokens[oldID]; ok {
		h.nodeTokens[newID] = hash
		delete(h.nodeTokens, oldID)
	}
	if h.tagsPinned[oldID] {
		h.tagsPinned[newID] = true
		delete(h.tagsPinned, oldID)
	}
}

// appendAuditLocked appends one audit row and keeps the history bounded exactly
// like the execution audit path. Caller must hold h.mu.
func (h *Hub) appendAuditLocked(entry AuditEntry) {
	h.audits = append(h.audits, entry)
	if len(h.audits) > 1000 {
		h.audits = append([]AuditEntry(nil), h.audits[len(h.audits)-1000:]...)
	}
}
