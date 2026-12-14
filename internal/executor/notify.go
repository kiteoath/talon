package executor

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// notifyParams is the wire shape of the notify capability. Pointers are used
// for sound so an omitted field can default to true while an explicit false is
// preserved.
type notifyParams struct {
	Title    string `json:"title"`
	Body     string `json:"body"`
	Sound    *bool  `json:"sound"`
	Duration string `json:"duration"`
}

// notifyRequest is a validated, normalized notify invocation.
type notifyRequest struct {
	Title    string
	Body     string
	Sound    bool
	Duration string
}

type notifyResult struct {
	OK         bool   `json:"ok"`
	Method     string `json:"method"`
	DurationMS int64  `json:"duration_ms"`
}

const (
	notifyTitleMax = 64
	notifyBodyMax  = 256

	notifyDurationShort = "short"
	notifyDurationLong  = "long"
)

// notifyInvalidParams produces the contract's "invalid params" error text. It is
// separate from invalidParams in computer_windows.go so this file also builds on
// non-Windows targets, where notify still has to answer "unsupported platform"
// and validate nothing.
func notifyInvalidParams(format string, args ...any) error {
	if len(args) == 0 {
		return errors.New("invalid params: " + format)
	}
	return fmt.Errorf("invalid params: "+format, args...)
}

// parseNotifyParams validates and normalizes a notify parameter object.
//
// Truncation happens before the result is handed to a platform channel: the
// contract requires overlong title/body to succeed with content clipped, not to
// fail. The limits are counted in runes because the contract says "字符", not
// bytes; a UTF-8 byte limit would cut Chinese text at roughly one third of the
// documented length.
func parseNotifyParams(raw json.RawMessage) (notifyRequest, error) {
	var p notifyParams
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &p); err != nil {
			return notifyRequest{}, notifyInvalidParams("cannot decode params: %v", err)
		}
	}

	title := clipNotifyText(p.Title, notifyTitleMax)
	body := clipNotifyText(p.Body, notifyBodyMax)
	if strings.TrimSpace(title) == "" {
		return notifyRequest{}, notifyInvalidParams("title is required")
	}
	if strings.TrimSpace(body) == "" {
		return notifyRequest{}, notifyInvalidParams("body is required")
	}

	duration := strings.ToLower(strings.TrimSpace(p.Duration))
	switch duration {
	case "":
		duration = notifyDurationShort
	case notifyDurationShort, notifyDurationLong:
	default:
		return notifyRequest{}, notifyInvalidParams("duration must be short or long, got %q", p.Duration)
	}

	sound := true
	if p.Sound != nil {
		sound = *p.Sound
	}

	return notifyRequest{
		Title:    title,
		Body:     body,
		Sound:    sound,
		Duration: duration,
	}, nil
}

// clipNotifyText limits s to max runes and removes NULs, which would otherwise
// terminate a Win32 string early. It deliberately does not trim whitespace:
// the caller checks for an all-whitespace required field separately, while the
// visible text is kept as supplied.
func clipNotifyText(s string, max int) string {
	s = strings.ReplaceAll(s, "\x00", "")
	r := []rune(s)
	if len(r) > max {
		r = r[:max]
	}
	return string(r)
}

// notifyDisplayMS is how long the Windows channels keep the visual notification
// around. It has nothing to do with the executor call's own latency: the
// executor returns as soon as the notification has been handed to the shell.
func notifyDisplayMS(duration string) uint32 {
	if duration == notifyDurationLong {
		return 10_000
	}
	return 5_000
}
