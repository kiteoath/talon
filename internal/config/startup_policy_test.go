package config

import (
	"os"
	"strings"
	"testing"
)

func TestStartupPolicyRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := Values{
		Hub:                 "ws://h/hub",
		Token:               "tln_x",
		Name:                "n",
		CrashRestart:        true,
		StartMinimized:      true,
		IdlePauseMinutes:    7,
		StartupDelaySeconds: 42,
	}
	if err := SaveNode(dir, want); err != nil {
		t.Fatal(err)
	}
	if err := SaveStartupPolicy(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !got.CrashRestart || !got.StartMinimized || got.IdlePauseMinutes != 7 || got.StartupDelaySeconds != 42 {
		t.Fatalf("startup policy = %+v", got)
	}
	if got.Hub != "ws://h/hub" || got.Token != "tln_x" || got.Name != "n" {
		t.Fatalf("other keys lost: %+v", got)
	}

	// Clearing/updating through the line-oriented writer must preserve unknown
	// keys and comments.
	raw, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	text := "# keep comment\ncustom_key = \"keep-me\"\n" + string(raw)
	if err := os.WriteFile(Path(dir), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	next := Values{
		CrashRestart:        false,
		StartMinimized:      false,
		IdlePauseMinutes:    0,
		StartupDelaySeconds: 0,
	}
	if err := SaveStartupPolicy(dir, next); err != nil {
		t.Fatal(err)
	}
	got, _ = Load(dir)
	if got.CrashRestart || got.StartMinimized || got.IdlePauseMinutes != 0 || got.StartupDelaySeconds != 0 {
		t.Fatalf("startup policy not cleared: %+v", got)
	}
	raw, _ = os.ReadFile(Path(dir))
	if !strings.Contains(string(raw), "# keep comment") || !strings.Contains(string(raw), `custom_key = "keep-me"`) {
		t.Fatalf("SaveStartupPolicy lost unrelated lines:\n%s", raw)
	}
	if strings.Contains(string(raw), "idle_pause_minutes =") || strings.Contains(string(raw), "startup_delay_seconds =") || strings.Contains(string(raw), "start_minimized =") {
		t.Fatalf("zero startup keys were not removed:\n%s", raw)
	}
}

func TestStartupPolicyValidation(t *testing.T) {
	dir := t.TempDir()
	if err := SaveStartupPolicy(dir, Values{CrashRestart: true, IdlePauseMinutes: 5, StartupDelaySeconds: 10}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	for _, delay := range []int{-1, 301, 400} {
		err := SaveStartupPolicy(dir, Values{StartupDelaySeconds: delay})
		if err == nil {
			t.Fatalf("startup_delay_seconds=%d accepted", delay)
		}
		if !strings.Contains(err.Error(), "300") {
			t.Fatalf("delay error is not explanatory: %v", err)
		}
		after, _ := os.ReadFile(Path(dir))
		if string(after) != string(before) {
			t.Fatalf("rejected delay %d modified config.toml:\n%s", delay, after)
		}
	}
	// Negative idle pause is normalized to 0 rather than rejected.
	if err := SaveStartupPolicy(dir, Values{IdlePauseMinutes: -15, StartupDelaySeconds: 0}); err != nil {
		t.Fatalf("negative idle rejected: %v", err)
	}
	got, _ := Load(dir)
	if got.IdlePauseMinutes != 0 {
		t.Fatalf("idle_pause_minutes = %d, want 0", got.IdlePauseMinutes)
	}
	// Hand-written negative value also loads as 0.
	if err := os.WriteFile(Path(dir), []byte("idle_pause_minutes = -9\nstartup_delay_seconds = 400\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, _ = Load(dir)
	if got.IdlePauseMinutes != 0 {
		t.Fatalf("loaded negative idle = %d, want 0", got.IdlePauseMinutes)
	}
	if got.StartupDelaySeconds != MaxStartupDelaySeconds {
		t.Fatalf("loaded out-of-range delay = %d, want %d", got.StartupDelaySeconds, MaxStartupDelaySeconds)
	}
}

func TestUpdateOptionsRoundTripAndValidation(t *testing.T) {
	dir := t.TempDir()
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !got.AutoCheckUpdate || got.UpdateChannel != UpdateChannelStable {
		t.Fatalf("defaults = %+v", got)
	}
	if err := SaveUpdateOptions(dir, false, UpdateChannelBeta); err != nil {
		t.Fatal(err)
	}
	got, _ = Load(dir)
	if got.AutoCheckUpdate || got.UpdateChannel != UpdateChannelBeta {
		t.Fatalf("saved update options = %+v", got)
	}
	if err := SaveUpdateOptions(dir, true, UpdateChannelStable); err != nil {
		t.Fatal(err)
	}
	got, _ = Load(dir)
	if !got.AutoCheckUpdate || got.UpdateChannel != UpdateChannelStable {
		t.Fatalf("saved stable options = %+v", got)
	}

	raw, _ := os.ReadFile(Path(dir))
	before := string(raw)
	if err := SaveUpdateOptions(dir, true, "nightly"); err == nil {
		t.Fatal("unknown update_channel accepted")
	}
	after, _ := os.ReadFile(Path(dir))
	if string(after) != before {
		t.Fatalf("rejected channel modified config.toml:\n%s", after)
	}
}

func TestSaveNodeAndHubPreserveStartupAndUpdateOptions(t *testing.T) {
	dir := t.TempDir()
	if err := SaveStartupPolicy(dir, Values{
		CrashRestart: true, StartMinimized: true, IdlePauseMinutes: 3, StartupDelaySeconds: 15,
	}); err != nil {
		t.Fatal(err)
	}
	if err := SaveUpdateOptions(dir, false, UpdateChannelBeta); err != nil {
		t.Fatal(err)
	}
	if err := SaveNode(dir, Values{Hub: "ws://h/hub", Token: "tln_x", Name: "n"}); err != nil {
		t.Fatal(err)
	}
	got, _ := Load(dir)
	// SaveNode keeps its historical StartMinimized semantics (omitted/false
	// clears it), but must preserve the other startup and update options.
	if !got.CrashRestart || got.StartMinimized || got.IdlePauseMinutes != 3 || got.StartupDelaySeconds != 15 ||
		got.AutoCheckUpdate || got.UpdateChannel != UpdateChannelBeta {
		t.Fatalf("SaveNode dropped startup/update options: %+v", got)
	}
	if err := SaveStartupPolicy(dir, Values{
		CrashRestart: true, StartMinimized: true, IdlePauseMinutes: 3, StartupDelaySeconds: 15,
	}); err != nil {
		t.Fatal(err)
	}
	if err := SaveHub(dir, "tln_hub"); err != nil {
		t.Fatal(err)
	}
	got, _ = Load(dir)
	if !got.CrashRestart || !got.StartMinimized || got.IdlePauseMinutes != 3 || got.StartupDelaySeconds != 15 ||
		got.AutoCheckUpdate || got.UpdateChannel != UpdateChannelBeta {
		t.Fatalf("SaveHub dropped startup/update options: %+v", got)
	}
}
