package tray

import (
	"strings"
	"testing"
)

func TestNodeStateMapping(t *testing.T) {
	base := View{
		Kind:         Node,
		Name:         "box-1",
		HubURL:       "ws://hub.example:18790/hub",
		Capabilities: 9,
	}
	cases := []struct {
		name    string
		state   State
		icon    Icon
		tooltip string
		status  string
	}{
		{
			name:    "connected",
			state:   Connected,
			icon:    IconConnected,
			tooltip: "Talon 节点 · box-1 · 已连接 ws://hub.example:18790/hub",
			status:  "状态：已连接 · 9 项能力",
		},
		{
			name:    "connecting",
			state:   Connecting,
			icon:    IconConnecting,
			tooltip: "Talon 节点 · box-1 · 重连中…",
			status:  "状态：重连中…",
		},
		{
			name:    "auth rejected",
			state:   Failed,
			icon:    IconError,
			tooltip: "Talon 节点 · box-1 · 令牌被拒",
			status:  "状态：令牌被拒",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := base
			v.State = tc.state
			if got := v.Icon(); got != tc.icon {
				t.Fatalf("Icon() = %v, want %v", got, tc.icon)
			}
			if got := v.Tooltip(); got != tc.tooltip {
				t.Fatalf("Tooltip() = %q, want %q", got, tc.tooltip)
			}
			if got := v.Status(); got != tc.status {
				t.Fatalf("Status() = %q, want %q", got, tc.status)
			}
			if got := v.Title(); got != "Talon 节点 · box-1" {
				t.Fatalf("Title() = %q", got)
			}
		})
	}
}

func TestHubStateMapping(t *testing.T) {
	base := View{Kind: Hub, Addr: ":18790", Online: 3, Total: 4}
	cases := []struct {
		name    string
		state   State
		detail  string
		icon    Icon
		tooltip string
		status  string
	}{
		{
			name:    "listening",
			state:   Connected,
			icon:    IconConnected,
			tooltip: "Talon Hub · :18790 · 3 台在线",
			status:  "在线 3 / 共 4 台节点",
		},
		{
			name:    "starting",
			state:   Connecting,
			icon:    IconConnecting,
			tooltip: "Talon Hub · 启动中…",
			status:  "启动中…",
		},
		{
			name:    "port busy",
			state:   Failed,
			detail:  "bind: address already in use",
			icon:    IconError,
			tooltip: "Talon Hub · 启动失败：bind: address already in use",
			status:  "启动失败：bind: address already in use",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := base
			v.State = tc.state
			v.Detail = tc.detail
			if got := v.Icon(); got != tc.icon {
				t.Fatalf("Icon() = %v, want %v", got, tc.icon)
			}
			if got := v.Tooltip(); got != tc.tooltip {
				t.Fatalf("Tooltip() = %q, want %q", got, tc.tooltip)
			}
			if got := v.Status(); got != tc.status {
				t.Fatalf("Status() = %q, want %q", got, tc.status)
			}
			if got := v.Title(); got != "Talon Hub · :18790" {
				t.Fatalf("Title() = %q", got)
			}
		})
	}
}

func TestDashboardVisibleRequiresConfiguredHTTPSURL(t *testing.T) {
	v := View{Kind: Hub}
	if v.DashboardVisible() {
		t.Fatal("empty dashboard URL must hide the menu item")
	}
	for _, raw := range []string{"ws://hub.example/hub", "file:///tmp/x", "/dashboard", "://bad"} {
		v.DashboardURL = raw
		if v.DashboardVisible() {
			t.Fatalf("DashboardVisible(%q) = true", raw)
		}
	}
	for _, raw := range []string{"https://dashboard.example/", "http://127.0.0.1:8080/ui"} {
		v.DashboardURL = raw
		if !v.DashboardVisible() {
			t.Fatalf("DashboardVisible(%q) = false", raw)
		}
	}
	v.Kind = Node
	v.DashboardURL = "https://dashboard.example/"
	if v.DashboardVisible() {
		t.Fatal("node view must never show the hub dashboard item")
	}
}

func TestReasonIsSingleLineAndBounded(t *testing.T) {
	if got := Reason("  \n\t "); got != "未知原因" {
		t.Fatalf("empty Reason() = %q", got)
	}
	if got := Reason("bind:\r\naddress in use"); got != "bind: address in use" {
		t.Fatalf("Reason() = %q", got)
	}
	long := strings.Repeat("故", 80)
	got := Reason(long)
	if len([]rune(got)) != 49 || !strings.HasSuffix(got, "…") {
		t.Fatalf("long Reason() has %d runes: %q", len([]rune(got)), got)
	}
}

func TestStoreConcurrentSnapshot(t *testing.T) {
	store := NewStore(View{Kind: Node, Name: "n", State: Connecting})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			store.Update(func(v *View) {
				if v.State == Connected {
					v.State = Connecting
				} else {
					v.State = Connected
				}
			})
		}
	}()
	for i := 0; i < 1000; i++ {
		if got := store.Snapshot(); got.Kind != Node || got.Name != "n" {
			t.Fatalf("snapshot = %+v", got)
		}
	}
	<-done
}
