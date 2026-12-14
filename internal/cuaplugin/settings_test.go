package cuaplugin

import (
	"context"
	"strings"
	"testing"
)

func TestCUAEnabledDefaultsTrueAndPersists(t *testing.T) {
	dir := t.TempDir()
	if !LoadCUAEnabled(dir) {
		t.Fatal("missing settings.json must default to enabled")
	}
	if err := SaveCUAEnabled(dir, false); err != nil {
		t.Fatalf("SaveCUAEnabled: %v", err)
	}
	if LoadCUAEnabled(dir) {
		t.Fatal("saved false was not read back")
	}
	if err := SaveCUAEnabled(dir, true); err != nil {
		t.Fatalf("SaveCUAEnabled(true): %v", err)
	}
	if !LoadCUAEnabled(dir) {
		t.Fatal("saved true was not read back")
	}
}

func TestCUADisabledReturnsUnavailableBeforeProbe(t *testing.T) {
	dir := t.TempDir()
	if err := SaveCUAEnabled(dir, false); err != nil {
		t.Fatal(err)
	}
	m := NewManager(Options{DataDir: dir})
	_, err := m.Tree(context.Background(), TreeRequest{Window: "whatever"})
	if err == nil {
		t.Fatal("Tree succeeded with cua.enabled=false")
	}
	ce, ok := err.(*Error)
	if !ok {
		t.Fatalf("error type = %T, want *Error", err)
	}
	if ce.Code != CodeUnavailable {
		t.Fatalf("code = %q, want %q", ce.Code, CodeUnavailable)
	}
	if !strings.Contains(strings.ToLower(ce.Detail), "disabled") {
		t.Fatalf("detail = %q", ce.Detail)
	}
}
