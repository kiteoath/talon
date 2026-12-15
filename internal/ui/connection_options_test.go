package ui

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"

	"talon/internal/config"
)

func TestGetConnectionTagsAndSaveNodeTags(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, config.Values{
		Hub: "ws://h/hub", Token: "tln_x", Name: "box",
		Tags: []string{"生产", "华东"},
	})
	c := NewCore(dir)
	conn := c.GetConnection()
	if len(conn.Tags) != 2 || conn.Tags[0] != "生产" || conn.Tags[1] != "华东" {
		t.Fatalf("GetConnection tags = %v", conn.Tags)
	}
	if conn.TLSMode != config.TLSModeStrict || !conn.AutoReconnect || conn.HubProxy != "" {
		t.Fatalf("GetConnection defaults = %+v", conn)
	}

	// Empty / duplicate entries are cleaned and persisted.
	res := c.SaveNodeTags([]string{" 生产 ", "华东", "生产", ""})
	if !res.OK {
		t.Fatalf("SaveNodeTags failed: %s", res.Message)
	}
	values, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(values.Tags) != 2 || values.Tags[1] != "华东" {
		t.Fatalf("saved tags = %v", values.Tags)
	}

	// Over-limit input is rejected without touching config.toml.
	bad := c.SaveNodeTags([]string{"1", "2", "3", "4", "5", "6", "7", "8", "9"})
	if bad.OK {
		t.Fatal("SaveNodeTags accepted 9 tags")
	}
	if !strings.Contains(bad.Message, "最多 8") {
		t.Fatalf("over-limit message = %q", bad.Message)
	}
	values, _ = config.Load(dir)
	if len(values.Tags) != 2 {
		t.Fatalf("rejected save changed tags: %v", values.Tags)
	}

	// Saving the connection form must preserve tags.
	if r := c.SaveConnection("ws://new/hub", "tln_new", "new-name"); !r.OK {
		t.Fatalf("SaveConnection: %s", r.Message)
	}
	values, _ = config.Load(dir)
	if len(values.Tags) != 2 {
		t.Fatalf("SaveConnection dropped tags: %v", values.Tags)
	}

	if res := c.SaveNodeTags(nil); !res.OK {
		t.Fatalf("clear tags: %s", res.Message)
	}
	if got := c.GetConnection().Tags; len(got) != 0 {
		t.Fatalf("tags after clear = %v", got)
	}
}

func TestSaveConnectionOptionsAndGetConnection(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, config.Values{Hub: "ws://h/hub", Token: "tln_x", Name: "box"})
	c := NewCore(dir)

	// pin mode without fingerprint is rejected and leaves config untouched.
	before, _ := config.Load(dir)
	bad := c.SaveConnectionOptions("", config.TLSModePin, "", true)
	if bad.OK {
		t.Fatal("SaveConnectionOptions accepted pin mode without fingerprint")
	}
	if !strings.Contains(bad.Message, "tls_pin") {
		t.Fatalf("pin error message = %q", bad.Message)
	}
	after, _ := config.Load(dir)
	if after.TLSMode != before.TLSMode || after.TLSPin != before.TLSPin {
		t.Fatalf("rejected options save changed config: %+v", after)
	}

	// A valid update is persisted immediately and read back normalized.
	res := c.SaveConnectionOptions("http://127.0.0.1:7897", config.TLSModeInsecure, "", false)
	if !res.OK {
		t.Fatalf("SaveConnectionOptions failed: %s", res.Message)
	}
	if !strings.Contains(res.Message, "重启节点后生效") {
		t.Fatalf("message should mention reconnect/restart timing: %q", res.Message)
	}
	conn := c.GetConnection()
	if conn.HubProxy != "http://127.0.0.1:7897" || conn.TLSMode != config.TLSModeInsecure || conn.AutoReconnect {
		t.Fatalf("GetConnection options = %+v", conn)
	}

	pin := "sha256:" + strings.Repeat("ab:", 31) + "cd"
	res = c.SaveConnectionOptions("socks5://127.0.0.1:1080", config.TLSModePin, strings.ToLower(pin), true)
	if !res.OK {
		t.Fatalf("SaveConnectionOptions pin failed: %s", res.Message)
	}
	conn = c.GetConnection()
	if conn.HubProxy != "socks5://127.0.0.1:1080" || conn.TLSMode != config.TLSModePin || conn.TLSPin == "" || !conn.AutoReconnect {
		t.Fatalf("GetConnection pin options = %+v", conn)
	}
	if !strings.HasPrefix(conn.TLSPin, "sha256:AB:") {
		t.Fatalf("pin not canonicalized: %q", conn.TLSPin)
	}
}

func TestTestConnectionUsesSavedTLSAndProxyOptions(t *testing.T) {
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	wsURL := "wss" + strings.TrimPrefix(srv.URL, "https")
	sum := sha256.Sum256(srv.Certificate().Raw)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	goodPin := "sha256:" + strings.Join(parts, ":")

	dir := t.TempDir()
	writeConfig(t, dir, config.Values{Hub: wsURL, Token: "good", Name: "box"})
	c := NewCore(dir)
	if r := c.SaveConnectionOptions("", config.TLSModePin, goodPin, true); !r.OK {
		t.Fatalf("save pin: %s", r.Message)
	}
	if r := c.TestConnection(wsURL, "good"); !r.OK {
		t.Fatalf("TestConnection with correct pin failed: %+v", r)
	}
	if r := c.SaveConnectionOptions("", config.TLSModePin, "sha256:"+strings.Repeat("00", 32), true); !r.OK {
		t.Fatalf("save wrong pin: %s", r.Message)
	}
	if r := c.TestConnection(wsURL, "good"); r.OK || !strings.Contains(r.Message, "指纹") {
		t.Fatalf("TestConnection with wrong pin = %+v", r)
	}
}
