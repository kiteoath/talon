// Package tray renders the optional Windows notification-area icon for the
// node and hub processes. Everything in this file is platform-neutral: it only
// turns a View into the exact labels the tray shows, so the text and the
// state -> icon mapping can be unit tested without a desktop session.
//
// The Windows implementation lives in tray_windows.go. On every other platform
// tray_other.go is an empty implementation: the business process keeps running
// and no cgo is required.
package tray

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
)

// Kind selects the node or hub menu.
type Kind int

const (
	// Node is `talon node`.
	Node Kind = iota
	// Hub is `talon hub`.
	Hub
)

// State is the small state machine behind the icon and tooltip.
type State int

const (
	// Connecting is startup or reconnect: yellow icon.
	Connecting State = iota
	// Connected is a live WebSocket / a listening hub: green icon.
	Connected
	// Failed is a rejected token or an unrecoverable listener error: red icon.
	Failed
	// Unconfigured is a node that has no hub/token yet. It keeps running so the
	// operator can fill them in through the settings window: yellow icon.
	Unconfigured
)

// Disabled reports whether TALON_NO_TRAY asks this process to skip the desktop
// tray. Tests, CI and headless deployments set it to 1 so no icon or message
// loop is created; the node keeps running in either case.
func Disabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TALON_NO_TRAY"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// Icon is the icon asset selected for a View.
type Icon int

const (
	// IconConnecting is assets/tray/connecting.ico.
	IconConnecting Icon = iota
	// IconConnected is assets/tray/connected.ico.
	IconConnected
	// IconError is assets/tray/error.ico.
	IconError
)

// View is one immutable snapshot of what the tray should display.
type View struct {
	Kind Kind

	// Node fields.
	Name   string // node name
	HubURL string // ws://... the node dials
	// Capabilities is len(executor.Caps()) at process start.
	Capabilities int
	// CanOpenConfig is false when talon-ui.exe cannot be found. The menu item
	// is then disabled instead of silently doing nothing.
	CanOpenConfig bool

	// Hub fields.
	Addr string // ":18790"
	// DashboardURL is the explicitly configured dashboard address. An empty or
	// non-HTTP(S) value hides the menu item rather than inventing a URL.
	DashboardURL string

	// Shared dynamic fields.
	State  State
	Detail string // failure reason, already human-readable
	Online int    // hub: connected nodes
	Total  int    // hub: known nodes
	// UpdateNotice is set when the startup auto-check found a newer version.
	// It is informational only and never triggers an automatic install.
	UpdateNotice string
}

// Title is the first, disabled menu row.
func (v View) Title() string {
	switch v.Kind {
	case Hub:
		if addr := strings.TrimSpace(v.Addr); addr != "" {
			return "Talon Hub · " + addr
		}
		return "Talon Hub"
	default:
		name := strings.TrimSpace(v.Name)
		if name == "" {
			name = "未命名"
		}
		return "Talon 节点 · " + name
	}
}

// Tooltip is the hover text for the notification-area icon.
func (v View) Tooltip() string {
	if v.Kind == Hub {
		addr := strings.TrimSpace(v.Addr)
		switch v.State {
		case Connected:
			if addr == "" {
				return fmt.Sprintf("Talon Hub · 在线 %d 台", v.Online)
			}
			return fmt.Sprintf("Talon Hub · %s · %d 台在线", addr, v.Online)
		case Failed:
			return "Talon Hub · 启动失败：" + Reason(v.Detail)
		default:
			return "Talon Hub · 启动中…"
		}
	}

	name := strings.TrimSpace(v.Name)
	if name == "" {
		name = "未命名"
	}
	notice := strings.TrimSpace(v.UpdateNotice)
	switch v.State {
	case Connected:
		hub := strings.TrimSpace(v.HubURL)
		tip := "Talon 节点 · " + name + " · 已连接"
		if hub != "" {
			tip += " " + hub
		}
		if notice != "" {
			tip += " · " + notice
		}
		return tip
	case Failed:
		return "Talon 节点 · " + name + " · 令牌被拒"
	case Unconfigured:
		return "Talon 节点 · " + name + " · 未配置 Hub"
	default:
		if notice != "" {
			return "Talon 节点 · " + name + " · 重连中… · " + notice
		}
		return "Talon 节点 · " + name + " · 重连中…"
	}
}

// Status is the second, disabled menu row and is refreshed on every poll.
func (v View) Status() string {
	if v.Kind == Hub {
		switch v.State {
		case Connected:
			return fmt.Sprintf("在线 %d / 共 %d 台节点", v.Online, v.Total)
		case Failed:
			return "启动失败：" + Reason(v.Detail)
		default:
			return "启动中…"
		}
	}

	notice := strings.TrimSpace(v.UpdateNotice)
	switch v.State {
	case Connected:
		status := fmt.Sprintf("状态：已连接 · %d 项能力", v.Capabilities)
		if notice != "" {
			status += " · " + notice
		}
		return status
	case Failed:
		return "状态：令牌被拒"
	case Unconfigured:
		return "状态：未配置 Hub"
	default:
		status := "状态：重连中…"
		if notice != "" {
			status += " · " + notice
		}
		return status
	}
}

// OpenConfigLabel is the menu row that launches the settings window. An
// unconfigured node points at the node settings explicitly; the label follows
// the state so the UI never has to string-match on the state itself.
func (v View) OpenConfigLabel() string {
	if v.Kind == Hub {
		return "打开管理界面"
	}
	if v.State == Unconfigured {
		return "打开节点设置"
	}
	return "打开配置窗口"
}

// Icon maps the state to the embedded icon asset.
func (v View) Icon() Icon {
	switch v.State {
	case Connected:
		return IconConnected
	case Failed:
		return IconError
	default:
		return IconConnecting
	}
}

// DashboardVisible reports whether the hub menu should contain the dashboard
// row. A configured URL must be a real HTTP(S) address with a host.
func (v View) DashboardVisible() bool {
	if v.Kind != Hub {
		return false
	}
	raw := strings.TrimSpace(v.DashboardURL)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

// Reason sanitizes a failure reason for a single-line Windows tooltip/menu.
func Reason(detail string) string {
	s := strings.Join(strings.Fields(detail), " ")
	if s == "" {
		return "未知原因"
	}
	runes := []rune(s)
	if len(runes) > 48 {
		s = string(runes[:48]) + "…"
	}
	return s
}

// Store is the concurrency-safe View holder shared by the business goroutine
// (status callbacks) and the tray event loop (polling).
type Store struct {
	mu sync.RWMutex
	v  View
}

// NewStore returns a Store initialized with v.
func NewStore(v View) *Store {
	return &Store{v: v}
}

// Update mutates the current View under the store lock.
func (s *Store) Update(fn func(*View)) {
	if s == nil || fn == nil {
		return
	}
	s.mu.Lock()
	fn(&s.v)
	s.mu.Unlock()
}

// Set replaces the current View.
func (s *Store) Set(v View) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.v = v
	s.mu.Unlock()
}

// Snapshot returns a copy of the current View.
func (s *Store) Snapshot() View {
	if s == nil {
		return View{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.v
}

// Actions are the menu callbacks supplied by cmd/talon. They run on the tray
// event-loop goroutine and must return quickly. Returning an error is logged and
// leaves the process untouched; the tray never exits the process itself.
type Actions struct {
	OnOpenConfig func() error
	OnRestart    func() error
	OnLogs       func() error
	OnDashboard  func() error
	OnExit       func()
}

// Options configures Run. Snapshot is polled on a timer (2s node, 5s hub).
type Options struct {
	Snapshot func() View
	Actions  Actions
}
