//go:build linux

// Package tray picks the right Linux notification-area backend.
//
// Two protocols cover the common desktops:
//
//   - StatusNotifierItem (SNI) — KDE Plasma, GNOME with the AppIndicator
//     extension (Ubuntu ships and enables it), Cinnamon, MATE, LXQt, and Xfce
//     4.20+ (its statustray plugin is a native SNI host).
//   - XEmbed System Tray Protocol — older Xfce panels and other panels that
//     only draw legacy tray icons.
//
// Both backends are pure Go: no cgo, no extra runtime libraries.
package tray

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	trayassets "talon/assets/tray"
)

// Run dispatches to the backend matching the current desktop and blocks until
// Stop is called. It never panics and never exits the process: when no icon can
// be created the business loop simply runs without one.
func Run(opts Options) {
	// The tray runs on the business goroutine's caller: a panic here would take
	// the whole node down, so every failure path must stay contained.
	defer func() {
		if r := recover(); r != nil {
			log.Printf("talon tray: recovered from panic: %v", r)
		}
	}()
	if opts.Snapshot == nil {
		return
	}
	if Disabled() {
		log.Printf("talon tray: TALON_NO_TRAY is set; continuing without a tray icon")
		return
	}
	if usesXEmbed() {
		runXEmbed(opts)
		return
	}
	runSNI(opts)
}

// Stop asks whichever backend is running to exit. Safe from any goroutine and
// more than once.
func Stop() {
	stopXEmbed()
	stopSNI()
}

// usesXEmbed reports whether the current desktop needs the legacy XEmbed tray.
// TALON_TRAY=sni|xembed overrides detection. Xfce 4.20 merged the statustray
// (SNI) host into libsystray.so; 4.18 and older only speak XEmbed.
func usesXEmbed() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TALON_TRAY"))) {
	case "sni":
		return false
	case "xembed":
		return true
	}
	d := strings.ToLower(strings.TrimSpace(os.Getenv("XDG_CURRENT_DESKTOP")))
	if d == "" {
		d = strings.ToLower(strings.TrimSpace(os.Getenv("DESKTOP_SESSION")))
	}
	if !strings.Contains(d, "xfce") {
		return false
	}
	return !libsystrayHasSNI()
}

// libsystrayHasSNI inspects the panel's systray plugin for the SNI backend. It
// reads a slice of the shared object instead of spawning `xfce4-panel
// --version`: subprocesses in the tray startup path have proven to disturb the
// node's WebSocket reconnect loop.
func libsystrayHasSNI() bool {
	for _, p := range []string{
		"/usr/lib/x86_64-linux-gnu/xfce4/panel/plugins/libsystray.so",
		"/usr/lib/aarch64-linux-gnu/xfce4/panel/plugins/libsystray.so",
		"/usr/lib64/xfce4/panel/plugins/libsystray.so",
	} {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		buf := make([]byte, 1<<17)
		n, _ := f.Read(buf)
		f.Close()
		if bytes.Contains(buf[:n], []byte("sn_plugin")) || bytes.Contains(buf[:n], []byte("dbusmenu")) {
			log.Printf("talon tray: %s carries the SNI backend (xfce 4.20+)", p)
			return true
		}
		log.Printf("talon tray: %s has no SNI symbols; using XEmbed", p)
		return false
	}
	return false
}

func iconPNG(i Icon) []byte {
	switch i {
	case IconConnected:
		return trayassets.ConnectedPNG
	case IconError:
		return trayassets.ErrorPNG
	default:
		return trayassets.ConnectingPNG
	}
}

// sessionBusAddress resolves the D-Bus session bus. Scheduled starts (nohup,
// systemd units, login hooks) often inherit no DBUS_SESSION_BUS_ADDRESS, so the
// conventional sockets are probed before giving up.
func sessionBusAddress() string {
	if a := strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS")); a != "" {
		return a
	}
	candidates := make([]string, 0, 2)
	if rt := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); rt != "" {
		candidates = append(candidates, filepath.Join(rt, "bus"))
	}
	candidates = append(candidates, fmt.Sprintf("/run/user/%d/bus", os.Getuid()))
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return "unix:path=" + p
		}
	}
	return ""
}
