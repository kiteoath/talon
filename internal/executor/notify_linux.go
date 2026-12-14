//go:build linux

package executor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

var errNotifyUnavailable = errors.New("NOTIFY_UNAVAILABLE")

// notify implements the Linux channel over the freedesktop notification
// service. It returns as soon as the bus accepts Notify; the daemon's bubble
// lifetime is not waited for (same contract as the Windows channels).
func notify(raw json.RawMessage) (any, error) {
	req, err := parseNotifyParams(raw)
	if err != nil {
		return nil, err
	}
	start := time.Now()

	conn, err := connectSessionBus()
	if err != nil {
		return nil, errNotifyUnavailable
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	obj := conn.Object(
		"org.freedesktop.Notifications",
		dbus.ObjectPath("/org/freedesktop/Notifications"),
	)
	call := obj.CallWithContext(ctx, "org.freedesktop.Notifications.Notify", 0,
		"Talon",                   // app_name
		uint32(0),                 // replaces_id
		"",                        // app_icon
		req.Title,                 // summary
		req.Body,                  // body
		[]string{},                // actions
		map[string]dbus.Variant{}, // hints
		int32(notifyDisplayMS(req.Duration)),
	)
	if call.Err != nil {
		return nil, errNotifyUnavailable
	}
	var id uint32
	if err := call.Store(&id); err != nil {
		return nil, errNotifyUnavailable
	}
	return notifyResult{
		OK:         true,
		Method:     "dbus-notify",
		DurationMS: time.Since(start).Milliseconds(),
	}, nil
}

// linuxNotifyAvailable is the Caps probe: a reachable D-Bus session bus is the
// only prerequisite the task requires for advertising notify. Whether a
// notification daemon owns org.freedesktop.Notifications is checked by the
// call itself and reported as NOTIFY_UNAVAILABLE.
func linuxNotifyAvailable() bool {
	conn, err := connectSessionBus()
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// connectSessionBus tries the documented address order and returns the first
// connection that completes the D-Bus handshake:
//
//  1. DBUS_SESSION_BUS_ADDRESS;
//  2. /run/user/<uid>/bus;
//  3. the newest /tmp/dbus-* entry.
func connectSessionBus() (*dbus.Conn, error) {
	var lastErr error
	for _, address := range sessionBusAddresses() {
		conn, err := dbus.Connect(address)
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("no session bus address")
	}
	return nil, lastErr
}

func sessionBusAddresses() []string {
	runUserBus := filepath.Join("/run/user", strconv.Itoa(os.Getuid()), "bus")
	return chooseSessionBusAddresses(
		os.Getenv("DBUS_SESSION_BUS_ADDRESS"),
		runUserBus,
		newestDBusSockets("/tmp", 8),
		fileExists,
	)
}

// newestDBusSockets returns /tmp/dbus-* paths ordered newest first. Multiple
// stale sockets are common on long-lived machines; trying the newest first
// matches the task's selection rule without giving up on older live buses.
func newestDBusSockets(dir string, limit int) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type candidate struct {
		path string
		mod  time.Time
	}
	var items []candidate
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "dbus-") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		items = append(items, candidate{
			path: filepath.Join(dir, e.Name()),
			mod:  info.ModTime(),
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mod.After(items[j].mod) })
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.path)
	}
	return out
}
