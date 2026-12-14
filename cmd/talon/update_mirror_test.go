package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"talon/internal/config"
	"talon/internal/updatefeed"
)

// fakeReleaseServer mimics one platform: a release API returning tag_name and
// a tag-scoped download root holding version.json. It deliberately uses the
// same URL shape as GitHub/AtomGit so the tests exercise the real resolver.
type fakeReleaseServer struct {
	tag            string
	manifest       string
	manifestStatus int
	apiStatus      int
	pkg            []byte
	pkgStatus      int

	server       *httptest.Server
	apiHits      int32
	manifestHits int32
	pkgHits      int32
}

func newFakeReleaseServer(t *testing.T, tag, version string, manifestStatus int) *fakeReleaseServer {
	t.Helper()
	f := &fakeReleaseServer{
		tag:            tag,
		manifest:       fmt.Sprintf(`{"version":%q,"published_at":"2026-01-02","notes":"test"}`, version),
		manifestStatus: manifestStatus,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/latest", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&f.apiHits, 1)
		if f.apiStatus != 0 && f.apiStatus != http.StatusOK {
			w.WriteHeader(f.apiStatus)
			return
		}
		_, _ = fmt.Fprintf(w, `{"tag_name":%q}`, f.tag)
	})
	mux.HandleFunc("/download/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/version.json") {
			atomic.AddInt32(&f.manifestHits, 1)
			status := f.manifestStatus
			if status == 0 {
				status = http.StatusOK
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, f.manifest)
			return
		}
		atomic.AddInt32(&f.pkgHits, 1)
		status := f.pkgStatus
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = w.Write(f.pkg)
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeReleaseServer) source(name string) updatefeed.Source {
	return updatefeed.Source{
		Name:             name,
		BaseURL:          f.server.URL + "/download",
		LatestReleaseAPI: f.server.URL + "/api/latest",
	}
}

func fakeSources(github, atomgit *fakeReleaseServer) map[string]updatefeed.Source {
	return map[string]updatefeed.Source{
		updatefeed.GitHub:  github.source(updatefeed.GitHub),
		updatefeed.AtomGit: atomgit.source(updatefeed.AtomGit),
	}
}

func runMirrorCheck(t *testing.T, dataDir, base, mirror string, sources map[string]updatefeed.Source) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := runUpdateWithOptions(context.Background(), updateOptions{
		DataDir:        dataDir,
		Base:           base,
		Mirror:         mirror,
		Sources:        sources,
		CurrentVersion: "0.5.0",
		Check:          true,
		Out:            &out,
		Err:            &errOut,
		HTTP:           &http.Client{Timeout: 5 * time.Second},
	})
	return code, out.String(), errOut.String()
}

func TestUpdateMirrorConfigUsedAndFlagOverridesIt(t *testing.T) {
	dir := t.TempDir()
	if err := config.SaveUpdateMirror(dir, updatefeed.GitHub); err != nil {
		t.Fatal(err)
	}
	github := newFakeReleaseServer(t, "v9.9.9", "9.9.9", http.StatusOK)
	atomgit := newFakeReleaseServer(t, "v9.9.9", "9.9.9", http.StatusOK)
	sources := fakeSources(github, atomgit)

	code, out, errOut := runMirrorCheck(t, dir, "", "", sources)
	if code != 0 {
		t.Fatalf("config selected github: code=%d stderr=%s", code, errOut)
	}
	if atomic.LoadInt32(&github.manifestHits) == 0 {
		t.Fatal("config update_mirror=github did not query github")
	}
	if atomic.LoadInt32(&atomgit.manifestHits) != 0 {
		t.Fatalf("config update_mirror=github also queried atomgit (%d times)", atomgit.manifestHits)
	}
	if !strings.Contains(out, "更新源：  github（") {
		t.Fatalf("output does not name the selected source:\n%s", out)
	}

	// --mirror wins over the github value stored in config.toml.
	code, out, errOut = runMirrorCheck(t, dir, "", updatefeed.AtomGit, sources)
	if code != 0 {
		t.Fatalf("--mirror atomgit: code=%d stderr=%s", code, errOut)
	}
	if atomic.LoadInt32(&atomgit.manifestHits) == 0 {
		t.Fatal("--mirror atomgit did not query atomgit")
	}
	if !strings.Contains(out, "更新源：  atomgit（") {
		t.Fatalf("output does not show atomgit:\n%s", out)
	}
}

func TestUpdateBaseOverridesMirror(t *testing.T) {
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/direct/version.json" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"version":"9.9.9"}`)
	}))
	defer direct.Close()

	github := newFakeReleaseServer(t, "v9.9.9", "9.9.9", http.StatusOK)
	atomgit := newFakeReleaseServer(t, "v9.9.9", "9.9.9", http.StatusOK)
	code, out, errOut := runMirrorCheck(t, t.TempDir(), direct.URL+"/direct", updatefeed.AtomGit,
		fakeSources(github, atomgit))
	if code != 0 {
		t.Fatalf("explicit --base failed: code=%d stderr=%s", code, errOut)
	}
	if atomic.LoadInt32(&github.manifestHits) != 0 || atomic.LoadInt32(&atomgit.manifestHits) != 0 {
		t.Fatal("--base did not suppress mirror selection")
	}
	if !strings.Contains(out, direct.URL+"/direct") {
		t.Fatalf("output does not show the explicit base:\n%s", out)
	}
	if strings.Contains(out, "atomgit（") {
		t.Fatalf("--base output leaked the mirror source:\n%s", out)
	}
}

func TestUpdateFallsBackWhenPrimaryManifestIs404(t *testing.T) {
	github := newFakeReleaseServer(t, "v9.9.9", "9.9.9", http.StatusNotFound)
	atomgit := newFakeReleaseServer(t, "v9.9.9", "9.9.9", http.StatusOK)

	code, out, errOut := runMirrorCheck(t, t.TempDir(), "", updatefeed.GitHub,
		fakeSources(github, atomgit))
	if code != 0 {
		t.Fatalf("fallback failed: code=%d stdout=%s stderr=%s", code, out, errOut)
	}
	if atomic.LoadInt32(&github.manifestHits) == 0 {
		t.Fatal("primary github was not attempted")
	}
	if atomic.LoadInt32(&atomgit.manifestHits) == 0 {
		t.Fatal("secondary atomgit was not attempted")
	}
	if !strings.Contains(out, "github 失败") || !strings.Contains(out, "改用 atomgit") {
		t.Fatalf("fallback is not explained in output:\n%s", out)
	}
	if !strings.Contains(out, "更新源：  atomgit（") {
		t.Fatalf("successful secondary source is not shown:\n%s", out)
	}
}

func TestUpdateBothSourcesFailNamesBoth(t *testing.T) {
	github := newFakeReleaseServer(t, "v9.9.9", "9.9.9", http.StatusNotFound)
	atomgit := newFakeReleaseServer(t, "v9.9.9", "9.9.9", http.StatusNotFound)

	code, out, errOut := runMirrorCheck(t, t.TempDir(), "", updatefeed.GitHub,
		fakeSources(github, atomgit))
	if code == 0 {
		t.Fatalf("both sources failed but exit code is 0; stdout=%s", out)
	}
	if !strings.Contains(errOut, "github") || !strings.Contains(errOut, "atomgit") {
		t.Fatalf("final error does not name both sources: %q", errOut)
	}
	if !strings.Contains(errOut, "检查更新失败") || !strings.Contains(errOut, "HTTP 404") {
		t.Fatalf("final error is not readable: %q", errOut)
	}
	if atomic.LoadInt32(&github.manifestHits) == 0 || atomic.LoadInt32(&atomgit.manifestHits) == 0 {
		t.Fatal("both sources must be attempted before failing")
	}
}

func TestUpdateVersionComparisonFailureIsDistinctFromNetworkFailure(t *testing.T) {
	github := newFakeReleaseServer(t, "v9.9.9", "banana", http.StatusOK)
	atomgit := newFakeReleaseServer(t, "v9.9.9", "banana", http.StatusOK)

	code, _, errOut := runMirrorCheck(t, t.TempDir(), "", updatefeed.GitHub,
		fakeSources(github, atomgit))
	if code == 0 {
		t.Fatal("invalid remote version should fail")
	}
	if !strings.Contains(errOut, "版本号比对失败") {
		t.Fatalf("version comparison failure is not identified: %q", errOut)
	}
	if strings.Contains(errOut, "网络错误") {
		t.Fatalf("version failure should not be reported as a network error: %q", errOut)
	}
}

func TestUpdateFallsBackWhenPrimaryChecksumFails(t *testing.T) {
	exeName := "talon.exe"
	if runtime.GOOS != "windows" {
		exeName = "talon"
	}
	files := map[string][]byte{exeName: []byte("new binary")}
	if runtime.GOOS == "windows" {
		files["talond.exe"] = []byte("new daemon")
	}
	corrupt := buildTestPackage(t, "9.9.9", files, true)
	valid := buildTestPackage(t, "9.9.9", files, false)

	github := newFakeReleaseServer(t, "v9.9.9", "9.9.9", http.StatusOK)
	github.pkg = corrupt
	atomgit := newFakeReleaseServer(t, "v9.9.9", "9.9.9", http.StatusOK)
	atomgit.pkg = valid

	dir := t.TempDir()
	var out, errOut bytes.Buffer
	started := 0
	code := runUpdateWithOptions(context.Background(), updateOptions{
		DataDir:        dir,
		Mirror:         updatefeed.GitHub,
		Sources:        fakeSources(github, atomgit),
		InstallExe:     filepath.Join(t.TempDir(), exeName),
		CurrentVersion: "0.5.0",
		Out:            &out,
		Err:            &errOut,
		HTTP:           &http.Client{Timeout: 5 * time.Second},
		StartHelper: func(exe string, args []string, dir string, env []string) (int, error) {
			started++
			return 4242, nil
		},
	})
	if code != 0 {
		t.Fatalf("checksum fallback failed: code=%d stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	if started != 1 {
		t.Fatalf("updater started %d times, want 1", started)
	}
	if !strings.Contains(out.String(), "github 失败") || !strings.Contains(out.String(), "改用 atomgit") {
		t.Fatalf("checksum fallback is not explained:\n%s", out.String())
	}
	if atomic.LoadInt32(&github.pkgHits) == 0 || atomic.LoadInt32(&atomgit.pkgHits) == 0 {
		t.Fatal("both packages should have been downloaded")
	}
	staged, err := os.ReadFile(filepath.Join(dir, updateDirName, "staging", exeName))
	if err != nil {
		t.Fatalf("secondary staging is missing: %v", err)
	}
	if string(staged) != "new binary" {
		t.Fatalf("staged binary = %q", staged)
	}
}

func TestUpdateMirrorResolutionFailureFallsBack(t *testing.T) {
	// The primary's release API is down; the fallback source is healthy.
	github := newFakeReleaseServer(t, "v9.9.9", "9.9.9", http.StatusOK)
	github.apiStatus = http.StatusServiceUnavailable
	atomgit := newFakeReleaseServer(t, "v9.9.9", "9.9.9", http.StatusOK)

	code, out, errOut := runMirrorCheck(t, t.TempDir(), "", updatefeed.GitHub,
		fakeSources(github, atomgit))
	if code != 0 {
		t.Fatalf("fallback after release API failure: code=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, "github 失败") || !strings.Contains(out, "HTTP 503") ||
		!strings.Contains(out, "改用 atomgit") {
		t.Fatalf("resolution fallback is not explained:\n%s", out)
	}
}
