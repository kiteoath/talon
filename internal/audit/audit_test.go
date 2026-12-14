package audit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAppendRecentAndDailyFiles(t *testing.T) {
	dir := t.TempDir()
	day1 := time.Date(2026, 2, 3, 10, 0, 0, 0, time.Local)
	day2 := time.Date(2026, 2, 4, 11, 30, 0, 0, time.Local)

	entries := []Entry{
		{Time: day1, Source: "local", Action: "sys.info", Duration: 5, Result: "ok"},
		{Time: day1.Add(time.Minute), Source: "hub:n_abc", Action: "shell.exec", Duration: 20, Result: "exit 1"},
		{Time: day2, Source: "local", Action: "fs.read", Duration: 3, Result: "ok"},
	}
	for _, e := range entries {
		if err := Append(dir, e); err != nil {
			t.Fatal(err)
		}
	}

	// One file per local day, each containing one JSONL line per entry.
	p1 := filepath.Join(dir, "audit", "audit-20260203.jsonl")
	p2 := filepath.Join(dir, "audit", "audit-20260204.jsonl")
	raw1, err := os.ReadFile(p1)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimRight(string(raw1), "\n"), "\n"); len(lines) != 2 {
		t.Fatalf("day1 lines = %d, want 2: %q", len(lines), raw1)
	}
	raw2, err := os.ReadFile(p2)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimRight(string(raw2), "\n"), "\n"); len(lines) != 1 {
		t.Fatalf("day2 lines = %d, want 1", len(lines))
	}
	// JSONL line round-trips with the documented keys.
	var decoded Entry
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw2))), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Action != "fs.read" || decoded.Duration != 3 || decoded.Result != "ok" {
		t.Fatalf("decoded = %+v", decoded)
	}

	// Appending again must not rewrite the file.
	if err := Append(dir, Entry{Time: day2.Add(time.Minute), Source: "local", Action: "notify", Duration: 1, Result: "ok"}); err != nil {
		t.Fatal(err)
	}
	raw2b, _ := os.ReadFile(p2)
	if !strings.HasPrefix(string(raw2b), string(raw2)) {
		t.Fatalf("append rewrote existing content: before=%q after=%q", raw2, raw2b)
	}

	got, err := Recent(dir, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("recent len = %d, want 3: %+v", len(got), got)
	}
	if got[0].Action != "notify" || got[1].Action != "fs.read" || got[2].Action != "shell.exec" {
		t.Fatalf("recent order = %+v", got)
	}
	got2, err := Recent(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got2) != 2 || got2[0].Action != "notify" || got2[1].Action != "fs.read" {
		t.Fatalf("recent limit = %+v", got2)
	}
	all, err := Recent(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 {
		t.Fatalf("recent all = %d, want 4", len(all))
	}
}

func TestRecentEmptyAndMalformed(t *testing.T) {
	dir := t.TempDir()
	got, err := Recent(dir, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("empty recent = %+v", got)
	}
	if err := os.MkdirAll(filepath.Join(dir, "audit"), 0o755); err != nil {
		t.Fatal(err)
	}
	content := `{"time":"2026-02-03T10:00:00Z","source":"local","action":"sys.info","duration_ms":1,"result":"ok"}` + "\n" +
		"not-json\n"
	if err := os.WriteFile(filepath.Join(dir, "audit", "audit-20260203.jsonl"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = Recent(dir, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Action != "sys.info" {
		t.Fatalf("malformed line handling = %+v", got)
	}
}

func TestPruneDeletesOldFiles(t *testing.T) {
	dir := t.TempDir()
	auditDir := filepath.Join(dir, "audit")
	if err := os.MkdirAll(auditDir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().In(time.Local)
	today := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, time.Local)
	old8 := today.AddDate(0, 0, -8).Format("20060102")
	old7 := today.AddDate(0, 0, -7).Format("20060102")
	recent := today.AddDate(0, 0, -2).Format("20060102")
	todayName := today.Format("20060102")
	for _, day := range []string{old8, old7, recent, todayName} {
		if err := os.WriteFile(filepath.Join(auditDir, "audit-"+day+".jsonl"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// An unrelated file in the same directory must survive.
	unrelated := filepath.Join(auditDir, "keep.txt")
	if err := os.WriteFile(unrelated, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Prune(dir, RetentionDays); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(auditDir, "audit-"+old8+".jsonl")); !os.IsNotExist(err) {
		t.Fatalf("8-day-old file was not pruned (err=%v)", err)
	}
	if _, err := os.Stat(filepath.Join(auditDir, "audit-"+old7+".jsonl")); !os.IsNotExist(err) {
		t.Fatalf("7-day-old file outside the 7-day window was not pruned (err=%v)", err)
	}
	for _, day := range []string{recent, todayName} {
		if _, err := os.Stat(filepath.Join(auditDir, "audit-"+day+".jsonl")); err != nil {
			t.Fatalf("recent file %s was pruned: %v", day, err)
		}
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatalf("unrelated file was removed: %v", err)
	}
}

func TestDeniedEntryLandsOnDiskWithoutParams(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	e := Entry{
		Time:     now,
		Source:   "hub:n_927ed73ea832",
		Action:   "shell.exec",
		Duration: 0,
		Result:   `denied: command "rm -rf /" is not in shell_allowlist`,
	}
	if err := Append(dir, e); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "audit", "audit-"+now.Format("20060102")+".jsonl")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, `"result":"denied: command`) {
		t.Fatalf("denied result not persisted: %s", text)
	}
	if strings.Contains(text, `"params"`) || strings.Contains(text, "password") {
		t.Fatalf("audit entry leaked parameter fields: %s", text)
	}
	got, err := Recent(dir, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Result != e.Result || got[0].Source != e.Source {
		t.Fatalf("denied entry read back = %+v", got)
	}
}
