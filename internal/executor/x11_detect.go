package executor

import (
	"fmt"
	"strconv"
	"strings"
)

// chooseX11Display implements the platform-detection order without touching
// the filesystem: DISPLAY wins; otherwise the lowest-numbered X socket is
// selected (X0 -> ":0"). An empty result means "no X11 endpoint".
//
// It lives in a platform-neutral file so the degradation rule can be unit
// tested on a Windows development host as well.
func chooseX11Display(display string, socketNames []string) string {
	if d := strings.TrimSpace(display); d != "" {
		return d
	}
	best := -1
	for _, name := range socketNames {
		if !strings.HasPrefix(name, "X") || len(name) == 1 {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(name, "X"))
		if err != nil || n < 0 {
			continue
		}
		if best < 0 || n < best {
			best = n
		}
	}
	if best < 0 {
		return ""
	}
	return fmt.Sprintf(":%d", best)
}

// chooseXAuthority implements $XAUTHORITY -> $HOME/.Xauthority ->
// /tmp/.Xauthority, accepting only paths for which exists reports true.
func chooseXAuthority(env, home, tmp string, exists func(string) bool) string {
	if p := strings.TrimSpace(env); p != "" && exists(p) {
		return p
	}
	if h := strings.TrimSpace(home); h != "" {
		p := strings.TrimSuffix(h, "/") + "/.Xauthority"
		if exists(p) {
			return p
		}
	}
	if p := strings.TrimSpace(tmp); p != "" && exists(p) {
		return p
	}
	return ""
}

// chooseSessionBusAddresses implements the documented D-Bus address order:
// DBUS_SESSION_BUS_ADDRESS (used verbatim), /run/user/<uid>/bus, then
// /tmp/dbus-* candidates in the order supplied (newest first). Paths are
// converted to "unix:path=" addresses and only kept when they exist.
func chooseSessionBusAddresses(env, runUserBus string, dbusPaths []string, exists func(string) bool) []string {
	var out []string
	seen := make(map[string]bool)
	add := func(addr string) {
		addr = strings.TrimSpace(addr)
		if addr == "" || seen[addr] {
			return
		}
		seen[addr] = true
		out = append(out, addr)
	}
	add(env)
	add(dbusPathAddressWith(runUserBus, exists))
	for _, p := range dbusPaths {
		add(dbusPathAddressWith(p, exists))
	}
	return out
}

func dbusPathAddressWith(path string, exists func(string) bool) string {
	path = strings.TrimSpace(path)
	if path == "" || !exists(path) {
		return ""
	}
	return "unix:path=" + path
}
