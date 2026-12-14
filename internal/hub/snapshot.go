package hub

// Snapshot reports how many known nodes are online and how many are known in
// total. It is safe to call from the tray polling goroutine and never mutates
// state. The built-in local node is counted like any other record.
func (h *Hub) Snapshot() (online, total int) {
	if h == nil {
		return 0, 0
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, rec := range h.nodes {
		if rec == nil {
			continue
		}
		total++
		if rec.Online {
			online++
		}
	}
	return online, total
}
