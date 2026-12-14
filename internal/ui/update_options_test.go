package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"talon/internal/config"
)

func TestUpdateOptionsRoundTripAndValidation(t *testing.T) {
	dir := t.TempDir()
	c := NewCore(dir)

	defaults := c.GetUpdateOptions()
	if !defaults.AutoCheckUpdate || defaults.Channel != config.UpdateChannelStable || !defaults.Valid {
		t.Fatalf("default update options = %+v", defaults)
	}
	if len(defaults.Channels) != 2 {
		t.Fatalf("channels = %+v", defaults.Channels)
	}

	saved := c.SaveUpdateOptions(false, config.UpdateChannelBeta)
	if !saved.OK || saved.AutoCheckUpdate || saved.Channel != config.UpdateChannelBeta {
		t.Fatalf("save beta = %+v", saved)
	}
	values, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if values.AutoCheckUpdate || values.UpdateChannel != config.UpdateChannelBeta {
		t.Fatalf("config after save = %+v", values)
	}
	reloaded := NewCore(dir).GetUpdateOptions()
	if reloaded.AutoCheckUpdate || reloaded.Channel != config.UpdateChannelBeta || !reloaded.Valid {
		t.Fatalf("reloaded options = %+v", reloaded)
	}

	rejected := c.SaveUpdateOptions(true, "nightly")
	if rejected.OK || !strings.Contains(rejected.Message, "未保存") {
		t.Fatalf("invalid channel accepted: %+v", rejected)
	}
	values, _ = config.Load(dir)
	if values.UpdateChannel != config.UpdateChannelBeta || values.AutoCheckUpdate {
		t.Fatalf("rejected save modified config: %+v", values)
	}

	back := c.SaveUpdateOptions(true, config.UpdateChannelStable)
	if !back.OK || !back.AutoCheckUpdate || back.Channel != config.UpdateChannelStable {
		t.Fatalf("save stable = %+v", back)
	}
}

func TestCheckUpdateBetaWithoutManifestDoesNotFallBack(t *testing.T) {
	dir := t.TempDir()
	var stableHits int32
	mux := http.NewServeMux()
	mux.HandleFunc("/talon-bin/version.json", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&stableHits, 1)
		_ = json.NewEncoder(w).Encode(map[string]any{"version": "9.9.9"})
	})
	mux.HandleFunc("/talon-bin/version-beta.json", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.HandleFunc("/talon-bin/version.txt", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.HandleFunc("/talon-bin/talon-win-amd64.exe", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := NewCore(dir)
	c.UpdateBase = srv.URL + "/talon-bin/"
	if r := c.SaveUpdateOptions(true, config.UpdateChannelBeta); !r.OK {
		t.Fatalf("save beta failed: %+v", r)
	}
	info := c.CheckUpdate()
	if info.Available || info.Latest != "" {
		t.Fatalf("missing beta manifest should not be available: %+v", info)
	}
	if !strings.Contains(info.Message, "当前发布源没有测试版清单") {
		t.Fatalf("message = %q, want beta manifest hint", info.Message)
	}
	if info.Channel != config.UpdateChannelBeta {
		t.Fatalf("channel = %q", info.Channel)
	}
	if atomic.LoadInt32(&stableHits) != 0 {
		t.Fatalf("beta check silently requested version.json (%d hits)", stableHits)
	}
}
