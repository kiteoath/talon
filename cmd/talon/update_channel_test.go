package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"talon/internal/config"
	"talon/internal/updatefeed"
)

func TestUpdateCheckBetaMissingManifestDoesNotFallBackToStable(t *testing.T) {
	dir := t.TempDir()
	if err := config.SaveUpdateOptions(dir, true, config.UpdateChannelBeta); err != nil {
		t.Fatal(err)
	}
	var stableHits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/direct/version.json":
			atomic.AddInt32(&stableHits, 1)
			_, _ = w.Write([]byte(`{"version":"9.9.9"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var out, errOut bytes.Buffer
	code := runUpdateWithOptions(context.Background(), updateOptions{
		DataDir:        dir,
		Base:           srv.URL + "/direct",
		CurrentVersion: "0.5.0",
		Check:          true,
		Out:            &out,
		Err:            &errOut,
		HTTP:           srv.Client(),
	})
	if code == 0 {
		t.Fatalf("missing beta manifest exited 0; stdout=%s", out.String())
	}
	if !strings.Contains(errOut.String(), "version-beta.json") || !strings.Contains(errOut.String(), "当前发布源没有测试版清单") {
		t.Fatalf("beta manifest hint missing; stdout=%s stderr=%s", out.String(), errOut.String())
	}
	if atomic.LoadInt32(&stableHits) != 0 {
		t.Fatalf("beta check fell back to version.json (%d hits)", stableHits)
	}
}

func TestUpdateCheckBetaReadsBetaManifest(t *testing.T) {
	dir := t.TempDir()
	if err := config.SaveUpdateOptions(dir, true, config.UpdateChannelBeta); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/direct/version-beta.json" {
			_, _ = w.Write([]byte(`{"version":"0.6.0-beta1"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	var out, errOut bytes.Buffer
	code := runUpdateWithOptions(context.Background(), updateOptions{
		DataDir:        dir,
		Base:           srv.URL + "/direct",
		CurrentVersion: "0.5.0",
		Check:          true,
		Channel:        updatefeed.ChannelBeta,
		Out:            &out,
		Err:            &errOut,
		HTTP:           srv.Client(),
	})
	if code != 0 {
		t.Fatalf("beta check failed: code=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "是否有更新：有") || !strings.Contains(out.String(), "0.6.0-beta1") {
		t.Fatalf("beta result missing:\n%s", out.String())
	}
}
