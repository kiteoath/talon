package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"talon/internal/config"
)

func TestPairWithCodeValidation(t *testing.T) {
	c := NewCore(t.TempDir())
	c.NodeExe = filepath.Join(t.TempDir(), "talon.exe")
	cases := []struct {
		hub, code, name string
		want            string
	}{
		{"http://example/hub", "ABCD-1234", "box", "ws://"},
		{"ws://example/hub", "ABCD1234", "box", "XXXX-XXXX"},
		{"ws://example/hub", "ABCD-12G4", "box", "XXXX-XXXX"},
		{"ws://example/hub", "", "box", "XXXX-XXXX"},
	}
	for _, tc := range cases {
		res := c.PairWithCode(tc.hub, tc.code, tc.name)
		if res.OK {
			t.Fatalf("PairWithCode(%q,%q) unexpectedly succeeded", tc.hub, tc.code)
		}
		if !strings.Contains(res.Message, tc.want) {
			t.Fatalf("message for (%q,%q) = %q, want substring %q", tc.hub, tc.code, res.Message, tc.want)
		}
		if res.TokenTip != "" {
			t.Fatalf("validation failure leaked a token tip: %q", res.TokenTip)
		}
	}
}

func TestPairWithCodeMissingBinaryPreservesConfig(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, config.Values{Hub: "ws://old/hub", Token: "tln_old", Name: "old"})
	c := NewCore(dir)
	c.NodeExe = filepath.Join(dir, "missing", "talon.exe")

	res := c.PairWithCode("ws://new/hub", "ABCD-1234", "new")
	if res.OK {
		t.Fatal("pairing without a node binary succeeded")
	}
	if !strings.Contains(res.Message, "talon.exe") {
		t.Fatalf("message = %q", res.Message)
	}
	v, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if v.Hub != "ws://old/hub" || v.Token != "tln_old" || v.Name != "old" {
		t.Fatalf("config changed before restart could be attempted: %+v", v)
	}
	if v.PairCode != "" {
		t.Fatalf("pair_code left behind: %q", v.PairCode)
	}
}

func TestGetConnectionMasksDedicatedToken(t *testing.T) {
	dir := t.TempDir()
	full := "tln_p_abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"
	writeConfig(t, dir, config.Values{Hub: "ws://h/hub", Token: full, Name: "n"})
	c := NewCore(dir)
	conn := c.GetConnection()
	if !conn.Dedicated || !conn.HasToken {
		t.Fatalf("dedicated flags = %+v", conn)
	}
	if conn.Token == full || strings.Contains(conn.Token, full[len(full)-8:]) {
		t.Fatalf("GetConnection returned the full dedicated token: %q", conn.Token)
	}
	if conn.Token != maskToken(full) {
		t.Fatalf("token = %q, want %q", conn.Token, maskToken(full))
	}

	writeConfig(t, dir, config.Values{Hub: "ws://h/hub", Token: "tln_shared", Name: "n"})
	conn = c.GetConnection()
	if conn.Dedicated || conn.Token != "tln_shared" {
		t.Fatalf("shared token behavior changed: %+v", conn)
	}
}

func TestMaskToken(t *testing.T) {
	full := "tln_p_abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"
	tip := maskToken(full)
	if tip != "tln_p_abcd…" {
		t.Fatalf("tip = %q", tip)
	}
	if strings.Contains(tip, full[len(full)-8:]) {
		t.Fatalf("tip exposes the token tail: %q", tip)
	}
	if got := maskToken("short"); got != "short" {
		t.Fatalf("short mask = %q", got)
	}
}

func pairLiveEnv(t *testing.T) (hub, code, dir, exe string) {
	t.Helper()
	if os.Getenv("TALON_LIVE_UI_PAIR") == "" {
		t.Skip("set TALON_LIVE_UI_PAIR=1 to run the live pairing test")
	}
	hub = os.Getenv("TALON_LIVE_PAIR_HUB")
	code = os.Getenv("TALON_LIVE_PAIR_CODE")
	dir = os.Getenv("TALON_LIVE_PAIR_DIR")
	exe = os.Getenv("TALON_LIVE_PAIR_NODE_EXE")
	if hub == "" || code == "" || dir == "" || exe == "" {
		t.Fatal("TALON_LIVE_PAIR_HUB, TALON_LIVE_PAIR_CODE, TALON_LIVE_PAIR_DIR and TALON_LIVE_PAIR_NODE_EXE are required")
	}
	return hub, code, dir, exe
}

// TestLivePairWithCodeSuccess is opt-in. It expects a temporary hub (random
// port), a freshly issued code, and a temporary data directory prepared by the
// caller; it never touches 18790 or an installed data directory.
func TestLivePairWithCodeSuccess(t *testing.T) {
	hub, code, dir, exe := pairLiveEnv(t)
	c := NewCore(dir)
	c.NodeExe = exe
	defer func() { _ = platformStopNodeProcesses(exe) }()

	res := c.PairWithCode(hub, code, "ui-pair-test")
	if !res.OK {
		t.Fatalf("PairWithCode failed: %s", res.Message)
	}
	v, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(v.Token, "tln_p_") {
		t.Fatalf("token = %q, want tln_p_ prefix", v.Token)
	}
	if v.PairCode != "" {
		t.Fatalf("pair_code was not cleared: %q", v.PairCode)
	}
	if res.TokenTip == "" || res.TokenTip == v.Token || strings.Contains(res.TokenTip, v.Token) {
		t.Fatalf("TokenTip must be a mask, got %q", res.TokenTip)
	}
	conn := c.GetConnection()
	if !conn.Dedicated || conn.Token == v.Token {
		t.Fatalf("GetConnection exposed the full dedicated token: %+v", conn)
	}
	if api, shared := os.Getenv("TALON_LIVE_PAIR_HUB_API"), os.Getenv("TALON_LIVE_PAIR_SHARED_TOKEN"); api != "" && shared != "" {
		c.HubAPI = api
		deadline := time.Now().Add(8 * time.Second)
		var online bool
		for time.Now().Before(deadline) {
			nodes, err := c.fetchNodes(shared)
			if err == nil {
				for _, n := range nodes {
					if n.Name == "ui-pair-test" && n.Online && n.Status == "approved" {
						online = true
						break
					}
				}
			}
			if online {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if !online {
			t.Fatalf("paired node is not online and approved on the hub")
		}
	}
	t.Logf("paired: nodeID=%q tokenTip=%q message=%q", res.NodeID, res.TokenTip, res.Message)
}

// TestLivePairWithCodeWrongCode is opt-in and takes up to 20 seconds: a wrong
// code is rejected by the hub, so the backend waits for the dedicated token
// until its deadline and reports an opaque failure.
func TestLivePairWithCodeWrongCode(t *testing.T) {
	hub, _, dir, exe := pairLiveEnv(t)
	bad := os.Getenv("TALON_LIVE_PAIR_BAD_CODE")
	if bad == "" {
		t.Fatal("TALON_LIVE_PAIR_BAD_CODE is required")
	}
	writeConfig(t, dir, config.Values{Hub: hub, Token: "tln_shared_keep", Name: "ui-pair-test"})
	c := NewCore(dir)
	c.NodeExe = exe
	defer func() { _ = platformStopNodeProcesses(exe) }()

	res := c.PairWithCode(hub, bad, "ui-pair-test")
	if res.OK {
		t.Fatal("pairing with a wrong code succeeded")
	}
	if !strings.Contains(res.Message, "配对") {
		t.Fatalf("message = %q", res.Message)
	}
	for _, leaked := range []string{"401", "rejected", "pair/code", "x-talon-pair"} {
		if strings.Contains(strings.ToLower(res.Message), leaked) {
			t.Fatalf("message leaks hub internals (%q): %q", leaked, res.Message)
		}
	}
	v, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if v.Token != "tln_shared_keep" {
		t.Fatalf("old token changed on failure: %q", v.Token)
	}
	if v.PairCode != "" {
		t.Fatalf("pair_code left behind: %q", v.PairCode)
	}
	t.Logf("wrong code rejected: %s", res.Message)
}
