package executor

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func resetIdleState() {
	SetIdlePauseMinutes(0)
	SetLastActivity(time.Now())
}

func TestIdlePauseRejectsNonSysInfoAndSysInfoWakes(t *testing.T) {
	t.Cleanup(resetIdleState)
	SetIdlePauseMinutes(1)
	SetLastActivity(time.Now().Add(-2 * time.Minute))

	var sinkChunks []Chunk
	sink := func(c Chunk) { sinkChunks = append(sinkChunks, c) }
	res, err := Run(context.Background(), "fs.list", json.RawMessage(`{"path":"."}`), sink)
	if !errors.Is(err, ErrIdlePaused) {
		t.Fatalf("idle call err = %v, want ErrIdlePaused", err)
	}
	if res.ExitCode == 0 {
		t.Fatalf("idle call exit code = %d, want non-zero", res.ExitCode)
	}
	if !strings.Contains(err.Error(), "idle paused, wake by any sys.info call") {
		t.Fatalf("error text = %q", err.Error())
	}
	if len(sinkChunks) == 0 || !strings.Contains(string(sinkChunks[0].Data), "idle paused, wake by any sys.info call") {
		t.Fatalf("error envelope missing from sink: %+v", sinkChunks)
	}

	// sys.info is always allowed, even while paused, and refreshes the clock.
	res, err = Run(context.Background(), "sys.info", nil, nil)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("sys.info while idle = %+v, %v", res, err)
	}
	// The immediately following non-sys call must now be accepted.
	res, err = Run(context.Background(), "fs.list", json.RawMessage(`{"path":"."}`), nil)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("call after sys.info wake = %+v, %v", res, err)
	}
}

func TestIdlePauseDisabledForZeroOrNegative(t *testing.T) {
	t.Cleanup(resetIdleState)
	SetLastActivity(time.Now().Add(-24 * time.Hour))
	for _, minutes := range []int{0, -5} {
		SetIdlePauseMinutes(minutes)
		if _, err := Run(context.Background(), "sys.info", nil, nil); err != nil {
			t.Fatalf("minutes=%d sys.info err = %v", minutes, err)
		}
		if _, err := Run(context.Background(), "fs.list", json.RawMessage(`{"path":"."}`), nil); err != nil {
			t.Fatalf("minutes=%d fs.list unexpectedly paused: %v", minutes, err)
		}
	}
}
