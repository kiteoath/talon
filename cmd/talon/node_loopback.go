package main

import (
	"net/url"
	"strings"
)

// localHubRefusal is the exact stderr line required by PROTOCOL.md §12 when a
// node is pointed at a hub on the same machine without --allow-local-hub.
const localHubRefusal = "talon node: hub 自带 local 节点，本机不需要再跑 node；测试请加 --allow-local-hub"

// isLoopbackHub reports whether raw's literal host part is a loopback name.
// It deliberately does not resolve DNS: "localhost" is accepted by spelling,
// while an arbitrary hostname that happens to resolve to 127.0.0.1 is not.
func isLoopbackHub(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	if strings.EqualFold(strings.Trim(raw, "[]"), "::1") {
		return true
	}
	if !strings.Contains(raw, "://") {
		raw = "ws://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "127.0.0.1", "localhost", "::1":
		return true
	default:
		return false
	}
}
