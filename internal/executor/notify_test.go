package executor

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseNotifyParamsDefaults(t *testing.T) {
	req, err := parseNotifyParams(json.RawMessage(`{"title":"构建完成","body":"talon 0.4.0 已部署"}`))
	if err != nil {
		t.Fatalf("parseNotifyParams: %v", err)
	}
	if req.Title != "构建完成" || req.Body != "talon 0.4.0 已部署" {
		t.Fatalf("unexpected text: %+v", req)
	}
	if !req.Sound {
		t.Fatal("sound should default to true")
	}
	if req.Duration != notifyDurationShort {
		t.Fatalf("duration = %q, want short", req.Duration)
	}
}

func TestParseNotifyParamsExplicitValues(t *testing.T) {
	req, err := parseNotifyParams(json.RawMessage(`{"title":"t","body":"b","sound":false,"duration":"LONG"}`))
	if err != nil {
		t.Fatalf("parseNotifyParams: %v", err)
	}
	if req.Sound {
		t.Fatal("sound should be false")
	}
	if req.Duration != notifyDurationLong {
		t.Fatalf("duration = %q, want long", req.Duration)
	}
}

func TestParseNotifyParamsTruncatesByRune(t *testing.T) {
	title := strings.Repeat("中", notifyTitleMax+20)
	body := strings.Repeat("文", notifyBodyMax+20)
	req, err := parseNotifyParams(json.RawMessage(`{"title":` + quoteJSON(title) + `,"body":` + quoteJSON(body) + `}`))
	if err != nil {
		t.Fatalf("parseNotifyParams: %v", err)
	}
	if n := len([]rune(req.Title)); n != notifyTitleMax {
		t.Fatalf("title runes = %d, want %d", n, notifyTitleMax)
	}
	if n := len([]rune(req.Body)); n != notifyBodyMax {
		t.Fatalf("body runes = %d, want %d", n, notifyBodyMax)
	}
}

func TestParseNotifyParamsStripsNUL(t *testing.T) {
	req, err := parseNotifyParams(json.RawMessage(`{"title":"a\u0000b","body":"c\u0000d"}`))
	if err != nil {
		t.Fatalf("parseNotifyParams: %v", err)
	}
	if req.Title != "ab" || req.Body != "cd" {
		t.Fatalf("NUL not stripped: %+v", req)
	}
}

func TestParseNotifyParamsRejectsInvalid(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"missing title", `{"body":"x"}`, "title is required"},
		{"blank title", `{"title":"   ","body":"x"}`, "title is required"},
		{"missing body", `{"title":"x"}`, "body is required"},
		{"bad duration", `{"title":"x","body":"y","duration":"medium"}`, "duration must be short or long"},
		{"bad json", `{"title":`, "cannot decode params"},
		{"bad sound type", `{"title":"x","body":"y","sound":"yes"}`, "cannot decode params"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseNotifyParams(json.RawMessage(tc.raw))
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), "invalid params") {
				t.Fatalf("error = %q, want invalid params", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want substring %q", err, tc.want)
			}
		})
	}
}

func TestNotifyDisplayMS(t *testing.T) {
	if got := notifyDisplayMS(notifyDurationShort); got != 5_000 {
		t.Fatalf("short display = %d", got)
	}
	if got := notifyDisplayMS(notifyDurationLong); got != 10_000 {
		t.Fatalf("long display = %d", got)
	}
}

func quoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
