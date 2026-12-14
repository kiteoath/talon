package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTestLog(t *testing.T, dir, name, content string) string {
	t.Helper()
	logs := filepath.Join(dir, "logs")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(logs, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExportLogsCopiesNewestFile(t *testing.T) {
	dir := t.TempDir()
	old := writeTestLog(t, dir, "talon-20260101.log", "old\n")
	newest := writeTestLog(t, dir, "talon-20260102.log", "new-1\nnew-2\n")
	now := time.Now()
	_ = os.Chtimes(old, now.Add(-time.Hour), now.Add(-time.Hour))
	_ = os.Chtimes(newest, now, now)

	c := NewCore(dir)
	res := c.ExportLogs()
	if !res.OK {
		t.Fatalf("export failed: %s", res.Message)
	}
	if !filepath.IsAbs(res.Path) {
		t.Fatalf("export path is not absolute: %q", res.Path)
	}
	if filepath.Dir(res.Path) != filepath.Join(dir, "exports") {
		t.Fatalf("export path = %q, want under %q", res.Path, filepath.Join(dir, "exports"))
	}
	if !strings.HasPrefix(filepath.Base(res.Path), "talon-logs-") || !strings.HasSuffix(res.Path, ".log") {
		t.Fatalf("export name = %q", filepath.Base(res.Path))
	}
	data, err := os.ReadFile(res.Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "new-1\nnew-2\n" {
		t.Fatalf("exported content = %q", data)
	}
	if !strings.Contains(res.Message, res.Path) {
		t.Fatalf("message does not name the export path: %q", res.Message)
	}
}

func TestExportLogsRejectsEmptyDirectory(t *testing.T) {
	c := NewCore(t.TempDir())
	res := c.ExportLogs()
	if res.OK || res.Message == "" {
		t.Fatalf("export without logs = %+v, want failure", res)
	}
}

func TestClearLogsBacksUpAndKeepsFile(t *testing.T) {
	dir := t.TempDir()
	const content = "line one\nline two\n"
	src := writeTestLog(t, dir, "talon-20260102.log", content)

	c := NewCore(dir)
	res := c.ClearLogs()
	if !res.OK {
		t.Fatalf("clear failed: %s", res.Message)
	}

	// The original file still exists but its content is empty.
	st, err := os.Stat(src)
	if err != nil {
		t.Fatalf("original log was deleted: %v", err)
	}
	if st.Size() != 0 {
		t.Fatalf("original log size = %d, want 0", st.Size())
	}

	// The backup is under exports/ and contains the original bytes.
	exports := filepath.Join(dir, "exports")
	entries, err := os.ReadDir(exports)
	if err != nil {
		t.Fatal(err)
	}
	var backup string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "talon-logs-cleared-") && strings.HasSuffix(e.Name(), ".log") {
			backup = filepath.Join(exports, e.Name())
		}
	}
	if backup == "" {
		t.Fatalf("no cleared backup in %s: %v", exports, entries)
	}
	data, err := os.ReadFile(backup)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != content {
		t.Fatalf("backup content = %q, want %q", data, content)
	}
	if !strings.Contains(res.Message, backup) {
		t.Fatalf("message does not name the backup: %q", res.Message)
	}
}

func TestClearLogsRejectsEmptyDirectory(t *testing.T) {
	c := NewCore(t.TempDir())
	res := c.ClearLogs()
	if res.OK || res.Message == "" {
		t.Fatalf("clear without logs = %+v, want failure", res)
	}
}

func TestUniqueFilePathAvoidsCollisions(t *testing.T) {
	dir := t.TempDir()
	base := "talon-logs-20260102-030405"
	first := uniqueFilePath(dir, base, ".log")
	if filepath.Base(first) != base+".log" {
		t.Fatalf("first = %q", first)
	}
	if err := os.WriteFile(first, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	second := uniqueFilePath(dir, base, ".log")
	if filepath.Base(second) != base+"-2.log" {
		t.Fatalf("second = %q", second)
	}
}
