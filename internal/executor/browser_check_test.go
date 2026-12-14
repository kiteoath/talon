package executor

// browser check contract: compare the installed runtime with a fake
// last-known-good-versions.json served by httptest. The check must never
// download anything, and its exit code is 0 for "up to date" and "not
// installed", 1 for "update available".

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// installFakeChromium lays out <tmp>/browsers/chromium with a dummy binary and
// the .version sidecar ensure writes, so ChromiumStatus sees an installed
// runtime without touching the network.
func installFakeChromium(t *testing.T, version string) string {
	t.Helper()
	dataDir := t.TempDir()
	dir := chromiumRuntimeDir(dataDir)
	if dir == "" {
		t.Fatal("chromiumRuntimeDir returned an empty path")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create runtime dir: %v", err)
	}
	binary := filepath.Join(dir, chromeExecutableNames()[0])
	if err := os.WriteFile(binary, []byte("fake-chrome"), 0o755); err != nil {
		t.Fatalf("write fake chrome: %v", err)
	}
	if version != "" {
		if err := os.WriteFile(filepath.Join(dir, ".version"), []byte(version+"\n"), 0o644); err != nil {
			t.Fatalf("write .version: %v", err)
		}
	}
	return dataDir
}

func newBrowserVersionServer(t *testing.T, version string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"channels":{"Stable":{"version":%q}}}`, version)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// installFakePlaywright puts a chromium-<revision> layout under Talon's own
// browsers/playwright directory so the local revision is deterministic.
func installFakePlaywright(t *testing.T, revision string) string {
	t.Helper()
	dataDir := t.TempDir()
	dir := filepath.Join(playwrightRuntimeDir(dataDir), "chromium-"+revision)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create playwright dir: %v", err)
	}
	binary := filepath.Join(dir, chromeExecutableNames()[0])
	if err := os.WriteFile(binary, []byte("fake-playwright-chrome"), 0o755); err != nil {
		t.Fatalf("write fake playwright chrome: %v", err)
	}
	return dataDir
}

func newPlaywrightVersionServer(t *testing.T, revision, browserVersion string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"browsers":[{"name":"chromium","revision":%q,"browserVersion":%q}]}`,
			revision, browserVersion)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestBrowserCheckPlaywrightRevision(t *testing.T) {
	dataDir := installFakePlaywright(t, "1259")
	srv := newPlaywrightVersionServer(t, "1300", "160.0.8195.19")

	res, err := checkBrowserRuntimeAt(context.Background(), "playwright", srv.URL, dataDir, "")
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !res.Installed || res.InstalledVersion != "1259" || res.LatestVersion != "1300" {
		t.Fatalf("unexpected playwright result: %+v", res)
	}
	if !res.UpdateAvailable || BrowserCheckExitCode(res) != 1 {
		t.Fatalf("outdated playwright revision was not flagged: %+v", res)
	}
	if !strings.Contains(res.Message, "Chromium 160.0.8195.19") {
		t.Fatalf("message = %q, want the remote chromium version", res.Message)
	}
}

func TestBrowserCheckSameVersionExitZero(t *testing.T) {
	const version = "131.0.6778.85"
	dataDir := installFakeChromium(t, version)
	srv := newBrowserVersionServer(t, version)

	res, err := checkBrowserRuntimeAt(context.Background(), "chromium", srv.URL, dataDir, "")
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !res.Installed {
		t.Fatal("installed runtime was not detected")
	}
	if res.InstalledVersion != version || res.LatestVersion != version {
		t.Fatalf("versions = installed %q / latest %q, want both %q",
			res.InstalledVersion, res.LatestVersion, version)
	}
	if res.UpdateAvailable {
		t.Fatalf("same version reported an update: %+v", res)
	}
	if code := BrowserCheckExitCode(res); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
}

func TestBrowserCheckNewerRemoteExitOne(t *testing.T) {
	const local, latest = "131.0.6778.85", "132.0.6917.65"
	dataDir := installFakeChromium(t, local)
	srv := newBrowserVersionServer(t, latest)

	res, err := checkBrowserRuntimeAt(context.Background(), "chromium", srv.URL, dataDir, "")
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if res.InstalledVersion != local || res.LatestVersion != latest {
		t.Fatalf("versions = installed %q / latest %q", res.InstalledVersion, res.LatestVersion)
	}
	if !res.UpdateAvailable {
		t.Fatalf("newer remote version was not flagged: %+v", res)
	}
	if code := BrowserCheckExitCode(res); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(res.Message, "需要升级") {
		t.Fatalf("message = %q, want 需要升级", res.Message)
	}
}

func TestBrowserCheckNotInstalledExitZero(t *testing.T) {
	srv := newBrowserVersionServer(t, "132.0.6917.65")

	res, err := checkBrowserRuntimeAt(context.Background(), "chromium", srv.URL, t.TempDir(), "")
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if res.Installed || res.Path != "" || res.InstalledVersion != "" {
		t.Fatalf("not-installed runtime reported as installed: %+v", res)
	}
	if res.UpdateAvailable {
		t.Fatalf("not-installed runtime reported an update: %+v", res)
	}
	if code := BrowserCheckExitCode(res); code != 0 {
		t.Fatalf("exit code = %d, want 0 (not installed is not an error)", code)
	}
	if res.LatestVersion != "132.0.6917.65" {
		t.Fatalf("latest version = %q", res.LatestVersion)
	}
}

func TestBrowserCheckRemoteUnreachableReadableError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"channels":{"Stable":{"version":"132.0.6917.65"}}}`)
	}))
	url := srv.URL
	srv.Close()

	res, err := checkBrowserRuntimeAt(context.Background(), "chromium", url, t.TempDir(), "")
	if err == nil {
		t.Fatalf("unreachable version service returned no error: %+v", res)
	}
	msg := err.Error()
	if !strings.Contains(msg, "GET") || !strings.Contains(msg, url) {
		t.Fatalf("error %q does not identify the failed URL", msg)
	}
	if strings.TrimSpace(msg) == "" {
		t.Fatal("error message is empty")
	}
}

func TestBrowserCheckRejectsUnknownRuntime(t *testing.T) {
	_, err := checkBrowserRuntimeAt(context.Background(), "firefox", "http://127.0.0.1:1/versions.json", t.TempDir(), "")
	if err == nil || !strings.Contains(err.Error(), "invalid runtime") {
		t.Fatalf("error = %v, want invalid runtime", err)
	}
}
