package executor

import (
	"errors"
	"sync/atomic"
	"time"
)

// ErrIdlePaused is returned for non-sys.info calls after the node has been idle
// for longer than idle_pause_minutes. sys.info is always accepted and refreshes
// the idle timestamp, waking the node for subsequent calls.
var ErrIdlePaused = errors.New("idle paused, wake by any sys.info call")

// idlePauseWindowNanos is the configured inactivity threshold; 0 disables the
// idle pause. lastActivityUnixNanos records the last invocation (any action)
// that entered Run.
var (
	idlePauseWindowNanos  atomic.Int64
	lastActivityUnixNanos atomic.Int64
)

// SetIdlePauseMinutes installs the process-wide idle threshold. Zero or
// negative values disable the idle pause.
func SetIdlePauseMinutes(minutes int) {
	if minutes <= 0 {
		idlePauseWindowNanos.Store(0)
		return
	}
	idlePauseWindowNanos.Store(int64(time.Duration(minutes) * time.Minute))
	if lastActivityUnixNanos.Load() == 0 {
		lastActivityUnixNanos.Store(time.Now().UnixNano())
	}
}

// SetLastActivity sets the recorded last-invocation timestamp. It exists for
// tests and embedders that need to simulate an idle period deterministically.
func SetLastActivity(t time.Time) {
	if t.IsZero() {
		lastActivityUnixNanos.Store(0)
		return
	}
	lastActivityUnixNanos.Store(t.UnixNano())
}

// MarkActivity refreshes the idle timestamp to now. Normal invocations update
// it automatically when they enter Run.
func MarkActivity() {
	lastActivityUnixNanos.Store(time.Now().UnixNano())
}

func idlePauseActive(now time.Time) bool {
	window := idlePauseWindowNanos.Load()
	if window <= 0 {
		return false
	}
	last := lastActivityUnixNanos.Load()
	if last == 0 {
		// No invocation has happened yet: treat startup as activity instead of
		// rejecting the very first call after the process starts.
		return false
	}
	return now.Sub(time.Unix(0, last)) > time.Duration(window)
}
