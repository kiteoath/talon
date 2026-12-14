package ui

import (
	"os"
	"testing"

	"talon/internal/config"
)

// TestLiveOverview is opt-in: it talks to the real loopback hub on 18790 using
// a real data directory. It is skipped in normal `go test ./...` runs.
func TestLiveOverview(t *testing.T) {
	if os.Getenv("TALON_LIVE_UI_TEST") == "" {
		t.Skip("set TALON_LIVE_UI_TEST=1 and TALON_LIVE_DATA_DIR to run")
	}
	dir := os.Getenv("TALON_LIVE_DATA_DIR")
	if dir == "" {
		t.Fatal("TALON_LIVE_DATA_DIR is required")
	}
	c := NewCore(dir)
	o := c.GetOverview()
	if o.State != "online" {
		t.Fatalf("state=%q detail=%q", o.State, o.StatusDetail)
	}
	if o.NodeID == "" || o.NodeName == "" {
		t.Fatalf("missing identity: %+v", o)
	}
	t.Logf("live overview: state=%s node=%s id=%s version=%s last_seen=%s",
		o.State, o.NodeName, o.NodeID, o.Version, o.LastSeen)

	logs := c.GetLogs()
	if len(logs.Lines) == 0 {
		t.Fatalf("no log lines: %+v", logs)
	}
	t.Logf("live logs: file=%s size=%d lines=%d last=%q",
		logs.File, logs.Size, len(logs.Lines), logs.Lines[len(logs.Lines)-1])
}

// TestLiveSaveConnection is opt-in and writes only to the directory named by
// TALON_LIVE_SAVE_DIR. It proves the same path the 连接 page uses.
func TestLiveSaveConnection(t *testing.T) {
	if os.Getenv("TALON_LIVE_UI_TEST") == "" {
		t.Skip("set TALON_LIVE_UI_TEST=1 and TALON_LIVE_SAVE_DIR to run")
	}
	dir := os.Getenv("TALON_LIVE_SAVE_DIR")
	if dir == "" {
		t.Fatal("TALON_LIVE_SAVE_DIR is required")
	}
	c := NewCore(dir)
	before := c.GetConnection()
	if before.Token == "" {
		t.Fatal("test config has no token")
	}
	res := c.SaveConnection("wss://changed.example/hub", before.Token, "ui-test-node")
	if !res.OK {
		t.Fatalf("save failed: %s", res.Message)
	}
	v, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if v.Hub != "wss://changed.example/hub" || v.Name != "ui-test-node" {
		t.Fatalf("config did not change: %+v", v)
	}
	if v.Token != before.Token {
		t.Fatal("token changed unexpectedly")
	}
	t.Logf("config.toml now has hub=%s name=%s", v.Hub, v.Name)
}
