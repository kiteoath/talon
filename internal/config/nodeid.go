package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
)

// NodeIDHexLen is the number of lowercase hex characters after the "n_"
// prefix. PROTOCOL.md §12 fixes the format as n_ + 12 hex (6 random bytes).
const NodeIDHexLen = 12

// GenerateNodeID returns a new persistent node identity: "n_" followed by 12
// lowercase hex characters sourced from crypto/rand.
func GenerateNodeID() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "n_" + hex.EncodeToString(b[:]), nil
}

// ValidNodeID reports whether id has the documented shape n_[0-9a-f]{12}.
// Anything else is treated as absent so old or hand-edited configs fall back to
// the derived identity.
func ValidNodeID(id string) bool {
	if len(id) != len("n_")+NodeIDHexLen || !strings.HasPrefix(id, "n_") {
		return false
	}
	for i := len("n_"); i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// EnsureNodeID returns the node's persistent identity. When config.toml has no
// node_id, one is generated and written back immediately. A generated identity
// that cannot be persisted is returned as "" with an error: the caller must
// keep running on the derived identity rather than using an id that would
// change on the next start.
func EnsureNodeID(dataDir string) (string, error) {
	v, err := Load(dataDir)
	if err != nil {
		return "", err
	}
	if id := strings.TrimSpace(v.NodeID); id != "" {
		return id, nil
	}
	id, err := GenerateNodeID()
	if err != nil {
		return "", err
	}
	v.NodeID = id
	if err := SaveNode(dataDir, v); err != nil {
		return "", fmt.Errorf("persist node_id: %w", err)
	}
	return id, nil
}
