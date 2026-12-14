// Package protocol contains the wire types defined by PROTOCOL.md.
//
// Every frame is a single UTF-8 JSON object sent as one WebSocket message
// ("JSON Lines over WS"; with one object per message a trailing newline is
// unnecessary). Frames not defined by the contract are not invented here.
package protocol

import "encoding/json"

const (
	// Version is the Talon release version reported by hub and node.
	Version = "0.5.0"
	// Protocol is the only protocol version understood by this build.
	Protocol = 1
)

// NodeInfo is the node object carried inside a hello frame.
type NodeInfo struct {
	Name string `json:"name"`
	// NodeID is the node's persistent identity (PROTOCOL.md §12). It is
	// optional: nodes from before the field existed omit it and the hub falls
	// back to stableNodeID(name).
	NodeID   string   `json:"node_id,omitempty"`
	OS       string   `json:"os"`
	Arch     string   `json:"arch"`
	Version  string   `json:"version"`
	Protocol int      `json:"protocol"`
	Caps     []string `json:"caps"`
	// Tags is an optional additive extension (PROTOCOL.md §4): at most 8
	// node-local tags, each at most 24 characters. Old nodes omit the field;
	// old hubs ignore unknown JSON fields. Protocol version stays 1.
	Tags []string `json:"tags,omitempty"`
}

// Envelope is used for a first-pass decode so the concrete frame type can be
// selected without ambiguity (code is a number in exec.exit and a string in
// error frames).
type Envelope struct {
	Type string `json:"type"`
}

// ---- node -> hub -----------------------------------------------------------

type Hello struct {
	Type string   `json:"type"`
	Node NodeInfo `json:"node"`
}

type ExecData struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	Stream string `json:"stream"`
	Data   string `json:"data"` // base64
}

type ExecExit struct {
	Type       string `json:"type"`
	ID         string `json:"id"`
	Code       int    `json:"code"`
	DurationMS int64  `json:"duration_ms"`
}

type Pong struct {
	Type string `json:"type"`
	TS   int64  `json:"ts"`
}

type ErrorFrame struct {
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

// ---- hub -> node -----------------------------------------------------------

type Welcome struct {
	Type       string `json:"type"`
	NodeID     string `json:"node_id"`
	Approved   bool   `json:"approved"`
	HubVersion string `json:"hub_version"`
	// NodeToken is present only on the welcome that completes a pair-code
	// handshake. It is the node's dedicated long-term token; shared-token
	// connections never receive it.
	NodeToken string `json:"node_token,omitempty"`
}

type Pending struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type ExecStart struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	Action  string          `json:"action"`
	Session string          `json:"session"`
	Params  json.RawMessage `json:"params"`
}

type ExecInput struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Data string `json:"data"` // base64
}

// ExecResize carries a requested terminal size for an interactive PTY. It is
// an additive frame: peers that do not know it ignore it, and the PTY keeps its
// 80x24 default. Dimensions are columns x rows.
type ExecResize struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

type ExecSignal struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	Signal string `json:"signal"`
}

type Ping struct {
	Type string `json:"type"`
	TS   int64  `json:"ts"`
}
