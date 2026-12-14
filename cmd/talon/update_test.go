package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

func TestCompareUpdateVersions(t *testing.T) {
	cases := []struct {
		name string
		a    string
		b    string
		want int
		ok   bool
	}{
		{name: "same", a: "0.5.0", b: "0.5.0", want: 0, ok: true},
		{name: "newer", a: "0.6.0", b: "0.5.0", want: 1, ok: true},
		{name: "older", a: "0.4.9", b: "0.5.0", want: -1, ok: true},
		{name: "v prefix", a: "v1.2.3", b: "1.2.3", want: 0, ok: true},
		{name: "missing component", a: "1.2", b: "1.2.0", want: 0, ok: true},
		{name: "extra component", a: "1.2.3.1", b: "1.2.3", want: 1, ok: true},
		{name: "invalid empty", a: "", b: "1.0.0", ok: false},
		{name: "invalid text", a: "not-a-version", b: "1.0.0", ok: false},
		{name: "invalid negative", a: "1.-1.0", b: "1.0.0", ok: false},
		{name: "invalid current", a: "1.0.0", b: "banana", ok: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := compareUpdateVersions(tc.a, tc.b)
			if ok != tc.ok {
				t.Fatalf("compareUpdateVersions(%q, %q) ok=%v, want %v", tc.a, tc.b, ok, tc.ok)
			}
			if ok && got != tc.want {
				t.Fatalf("compareUpdateVersions(%q, %q)=%d, want %d", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

func TestRunUpdateCheckSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/talon-bin/version.json" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"version":"0.6.0","published_at":"2026-01-02","notes":"test release"}`)
	}))
	defer srv.Close()

	var out, errOut bytes.Buffer
	code := runUpdateWithOptions(context.Background(), updateOptions{
		DataDir:        t.TempDir(),
		Base:           srv.URL + "/talon-bin/",
		InstallExe:     filepath.Join(t.TempDir(), "talon.exe"),
		CurrentVersion: "0.5.0",
		Check:          true,
		Out:            &out,
		Err:            &errOut,
		HTTP:           srv.Client(),
	})
	if code != 0 {
		t.Fatalf("exit code=%d, stderr=%s", code, errOut.String())
	}
	for _, want := range []string{"当前版本：0.5.0", "最新版本：0.6.0", "是否有更新：有", "更新源"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output missing %q:\n%s", want, out.String())
		}
	}
}

func TestRunUpdateCheckNetworkErrorIsReadable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "offline", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	var out, errOut bytes.Buffer
	code := runUpdateWithOptions(context.Background(), updateOptions{
		DataDir:        t.TempDir(),
		Base:           srv.URL + "/talon-bin",
		InstallExe:     filepath.Join(t.TempDir(), "talon.exe"),
		CurrentVersion: "0.5.0",
		Check:          true,
		Out:            &out,
		Err:            &errOut,
		HTTP:           srv.Client(),
	})
	if code == 0 {
		t.Fatalf("exit code=0, want non-zero")
	}
	msg := errOut.String()
	if !strings.Contains(msg, "检查更新失败") || !strings.Contains(msg, "HTTP 503") {
		t.Fatalf("error is not readable: %q", msg)
	}
	if !strings.Contains(msg, "version.json") {
		t.Fatalf("error does not name the manifest URL: %q", msg)
	}
}

func TestRunUpdateChecksumMismatchDoesNotReplaceBinary(t *testing.T) {
	const latest = "0.6.0"
	installDir := t.TempDir()
	dataDir := t.TempDir()
	exeName := "talon.exe"
	if runtime.GOOS != "windows" {
		exeName = "talon"
	}
	installed := filepath.Join(installDir, exeName)
	oldContent := []byte("old installed binary")
	if err := os.WriteFile(installed, oldContent, 0o755); err != nil {
		t.Fatal(err)
	}

	files := map[string][]byte{exeName: []byte("new binary")}
	if runtime.GOOS == "windows" {
		files["talond.exe"] = []byte("new daemon")
	}
	pkg := buildTestPackage(t, latest, files, true)

	mux := http.NewServeMux()
	mux.HandleFunc("/talon-bin/version.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, fmt.Sprintf(`{"version":%q}`, latest))
	})
	mux.HandleFunc("/talon-bin/"+updatePackageName(latest), func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(pkg)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	var out, errOut bytes.Buffer
	started := false
	code := runUpdateWithOptions(context.Background(), updateOptions{
		DataDir:        dataDir,
		Base:           srv.URL + "/talon-bin",
		InstallExe:     installed,
		CurrentVersion: "0.5.0",
		Out:            &out,
		Err:            &errOut,
		HTTP:           srv.Client(),
		StartHelper: func(exe string, args []string, dir string, env []string) (int, error) {
			started = true
			return 12345, nil
		},
	})
	if code == 0 {
		t.Fatalf("exit code=0 on checksum mismatch; stdout=%s stderr=%s", out.String(), errOut.String())
	}
	if started {
		t.Fatal("updater was started even though package verification failed")
	}
	got, err := os.ReadFile(installed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, oldContent) {
		t.Fatalf("installed binary was replaced: got %q, want %q", got, oldContent)
	}
	if !strings.Contains(errOut.String(), "校验/解压失败") {
		t.Fatalf("stderr does not explain verification failure: %q", errOut.String())
	}
	logData, err := os.ReadFile(updateLogPath(dataDir))
	if err != nil {
		t.Fatalf("failure left no last-update.log: %v", err)
	}
	if !strings.Contains(string(logData), "sha256 不匹配") {
		t.Fatalf("log does not record the checksum failure:\n%s", logData)
	}
}

func TestRunUpdateStagesAndStartsDetachedHelper(t *testing.T) {
	const latest = "0.6.0"
	installDir := t.TempDir()
	dataDir := t.TempDir()
	exeName := "talon.exe"
	if runtime.GOOS != "windows" {
		exeName = "talon"
	}
	installed := filepath.Join(installDir, exeName)
	if err := os.WriteFile(installed, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{exeName: []byte("new binary")}
	if runtime.GOOS == "windows" {
		files["talond.exe"] = []byte("new daemon")
	}
	pkg := buildTestPackage(t, latest, files, false)

	mux := http.NewServeMux()
	mux.HandleFunc("/talon-bin/version.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, fmt.Sprintf(`{"version":%q}`, latest))
	})
	mux.HandleFunc("/talon-bin/"+updatePackageName(latest), func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(pkg)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	var out, errOut bytes.Buffer
	var gotExe string
	var gotArgs []string
	code := runUpdateWithOptions(context.Background(), updateOptions{
		DataDir:        dataDir,
		Base:           srv.URL + "/talon-bin",
		InstallExe:     installed,
		CurrentVersion: "0.5.0",
		Out:            &out,
		Err:            &errOut,
		HTTP:           srv.Client(),
		StartHelper: func(exe string, args []string, dir string, env []string) (int, error) {
			gotExe = exe
			gotArgs = append([]string(nil), args...)
			return 4242, nil
		},
	})
	if code != 0 {
		t.Fatalf("exit code=%d stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	if gotExe == "" {
		t.Fatal("detached updater was not started")
	}
	if !fileExists(gotExe) {
		t.Fatalf("updater binary missing: %s", gotExe)
	}
	joined := strings.Join(gotArgs, " ")
	for _, want := range []string{"--apply", "--staging", "--data-dir", "--install-dir", "--parent-pid", "--version", latest} {
		if !strings.Contains(joined, want) {
			t.Fatalf("updater args missing %q: %s", want, joined)
		}
	}
	staged, err := os.ReadFile(filepath.Join(dataDir, updateDirName, "staging", exeName))
	if err != nil {
		t.Fatalf("staged package missing: %v", err)
	}
	if string(staged) != "new binary" {
		t.Fatalf("staged binary = %q", staged)
	}
	if !strings.Contains(out.String(), "升级器已启动") {
		t.Fatalf("output does not report the updater: %s", out.String())
	}
}

func TestStageTarGzPackageWithHardlink(t *testing.T) {
	const version = "0.6.0"
	top := "talon-" + version + "-linux-amd64/"
	binary := []byte("linux binary")
	sum := sha256.Sum256(binary)
	readme := []byte("readme")
	readmeSum := sha256.Sum256(readme)
	sums := fmt.Sprintf("%s  talon-linux-amd64\n%s  talon\n%s  README.md\n",
		hex.EncodeToString(sum[:]), hex.EncodeToString(sum[:]), hex.EncodeToString(readmeSum[:]))

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	write := func(hdr *tar.Header, data []byte) {
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.WriteHeader(&tar.Header{Name: top, Mode: 0o755, Typeflag: tar.TypeDir}); err != nil {
		t.Fatal(err)
	}
	write(&tar.Header{Name: top + "talon-linux-amd64", Mode: 0o755, Size: int64(len(binary)), Typeflag: tar.TypeReg}, binary)
	write(&tar.Header{Name: top + "README.md", Mode: 0o644, Size: int64(len(readme)), Typeflag: tar.TypeReg}, readme)
	write(&tar.Header{Name: top + "SHA256SUMS", Mode: 0o644, Size: int64(len(sums)), Typeflag: tar.TypeReg}, []byte(sums))
	if err := tw.WriteHeader(&tar.Header{
		Name:     top + "talon",
		Mode:     0o755,
		Typeflag: tar.TypeLink,
		Linkname: top + "talon-linux-amd64",
	}); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	pkg := filepath.Join(t.TempDir(), "talon-0.6.0-linux-amd64.tar.gz")
	if err := os.WriteFile(pkg, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	staging := t.TempDir()
	if err := extractTarGzPackage(pkg, staging); err != nil {
		t.Fatalf("extractTarGzPackage: %v", err)
	}
	if err := verifyStagedChecksums(staging, false); err != nil {
		t.Fatalf("verifyStagedChecksums: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(staging, "talon"))
	if err != nil {
		t.Fatalf("hardlink alias missing: %v", err)
	}
	if string(got) != "linux binary" {
		t.Fatalf("talon content = %q", got)
	}
	if _, err := os.Stat(filepath.Join(staging, top)); !os.IsNotExist(err) {
		t.Fatalf("top-level directory was not stripped: %v", err)
	}
}

// buildTestPackage creates a valid zip (Windows) or tar.gz (other platforms).
// When corrupt is true, the main binary's SHA256SUMS entry is wrong.
func buildTestPackage(t *testing.T, version string, files map[string][]byte, corrupt bool) []byte {
	t.Helper()
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	sums := &strings.Builder{}
	for _, name := range names {
		sum := sha256.Sum256(files[name])
		digest := hex.EncodeToString(sum[:])
		if corrupt && (name == "talon.exe" || name == "talon") {
			digest = strings.Repeat("0", 64)
		}
		fmt.Fprintf(sums, "%s  %s\n", digest, name)
	}

	if runtime.GOOS == "windows" {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for _, name := range names {
			w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(files[name]); err != nil {
				t.Fatal(err)
			}
		}
		w, err := zw.Create("SHA256SUMS")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, sums.String()); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	top := fmt.Sprintf("talon-%s-linux-%s/", version, runtime.GOARCH)
	writeTar := func(name string, data []byte) {
		hdr := &tar.Header{Name: name, Mode: 0o755, Size: int64(len(data)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range names {
		writeTar(top+name, files[name])
	}
	writeTar(top+"SHA256SUMS", []byte(sums.String()))
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
