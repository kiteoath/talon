package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExecValueHelpers(t *testing.T) {
	obj := map[string]any{
		"exec_id":     "e_1",
		"output":      "hello",
		"exit_code":   float64(3),
		"duration_ms": json.Number("1250"),
	}
	if got := execStringValue(obj, "exec_id"); got != "e_1" {
		t.Fatalf("execStringValue(exec_id) = %q", got)
	}
	if got := execStringValue(obj, "output"); got != "hello" {
		t.Fatalf("execStringValue(output) = %q", got)
	}
	if got := execIntValue(obj, "exit_code"); got != 3 {
		t.Fatalf("execIntValue(exit_code) = %d", got)
	}
	if got := execInt64Value(obj, "duration_ms"); got != 1250 {
		t.Fatalf("execInt64Value(duration_ms) = %d", got)
	}

	// Missing keys and unexpected types must fall back to zero rather than
	// panic; the hub is the source of these values.
	if got := execIntValue(obj, "missing"); got != 0 {
		t.Fatalf("execIntValue(missing) = %d", got)
	}
	if got := execIntValue(map[string]any{"exit_code": "3"}, "exit_code"); got != 0 {
		t.Fatalf("execIntValue(string) = %d", got)
	}
	if got := execStringValue(map[string]any{"output": 1}, "output"); got != "" {
		t.Fatalf("execStringValue(number) = %q", got)
	}
}

func TestExecResultJSONShape(t *testing.T) {
	payload, err := json.Marshal(execResult{
		ExecID:     "e_1",
		OK:         false,
		ExitCode:   3,
		DurationMS: 12,
		Output:     "a\nb",
	})
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"exec_id", "ok", "exit_code", "duration_ms", "output"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("--json object is missing %q: %s", key, payload)
		}
	}
	if decoded["output"] != "a\nb" {
		t.Fatalf("output did not round-trip: %q", decoded["output"])
	}
}

func TestReadSSEParsesFrames(t *testing.T) {
	const sample = "event: start\n" +
		"data: {\"exec_id\":\"e_123\"}\n" +
		"\n" +
		"event: data\n" +
		"data: {\"stream\":\"stdout\",\"chunk\":\"aGVsbG8=\"}\n" +
		"\n" +
		"event: exit\n" +
		"data: {\"code\":0,\"duration_ms\":42}\n" +
		"\n"

	type frame struct {
		event string
		data  string
	}
	var got []frame
	err := readSSE(strings.NewReader(sample), func(event string, data []byte) error {
		got = append(got, frame{event: event, data: string(data)})
		return nil
	})
	if err != nil {
		t.Fatalf("readSSE returned error: %v", err)
	}

	want := []frame{
		{"start", `{"exec_id":"e_123"}`},
		{"data", `{"stream":"stdout","chunk":"aGVsbG8="}`},
		{"exit", `{"code":0,"duration_ms":42}`},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d frames, want %d: %#v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("frame %d = %#v, want %#v", i, got[i], want[i])
		}
	}
}

func TestReadSSEHandlesCRLFAndComments(t *testing.T) {
	const sample = ": keep-alive\r\n" +
		"event: data\r\n" +
		"data: {\"stream\":\"stderr\",\"chunk\":\"eA==\"}\r\n" +
		"\r\n"

	var events []string
	var payloads []string
	err := readSSE(strings.NewReader(sample), func(event string, data []byte) error {
		events = append(events, event)
		payloads = append(payloads, string(data))
		return nil
	})
	if err != nil {
		t.Fatalf("readSSE returned error: %v", err)
	}
	if len(events) != 1 || events[0] != "data" {
		t.Fatalf("events = %#v, want one data frame", events)
	}
	if payloads[0] != `{"stream":"stderr","chunk":"eA=="}` {
		t.Fatalf("payload = %q", payloads[0])
	}
}

func TestReadSSEJoinsMultiLineData(t *testing.T) {
	const sample = "event: data\n" +
		"data: line one\n" +
		"data: line two\n" +
		"\n"

	var got string
	err := readSSE(strings.NewReader(sample), func(event string, data []byte) error {
		if event != "data" {
			t.Fatalf("event = %q", event)
		}
		got = string(data)
		return nil
	})
	if err != nil {
		t.Fatalf("readSSE returned error: %v", err)
	}
	if got != "line one\nline two" {
		t.Fatalf("joined data = %q, want %q", got, "line one\nline two")
	}
}

func TestReadSSEIgnoresUnknownEvents(t *testing.T) {
	const sample = "event: future.thing\n" +
		"data: ignored\n" +
		"\n" +
		"event: data\n" +
		"data: kept\n" +
		"\n"

	var events []string
	var payloads []string
	err := readSSE(strings.NewReader(sample), func(event string, data []byte) error {
		events = append(events, event)
		payloads = append(payloads, string(data))
		return nil
	})
	if err != nil {
		t.Fatalf("readSSE returned error: %v", err)
	}
	if len(events) != 1 || events[0] != "data" || payloads[0] != "kept" {
		t.Fatalf("events = %#v payloads = %#v", events, payloads)
	}
}

func TestExecStreamRejectsJSON(t *testing.T) {
	code := runExec([]string{
		"--stream", "--json",
		"--hub", "http://127.0.0.1:1",
		"--command", "echo hi",
	})
	if code != 2 {
		t.Fatalf("--stream --json exit code = %d, want 2", code)
	}
}
