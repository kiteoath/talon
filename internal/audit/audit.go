// Package audit stores the node's local capability audit trail as daily JSONL
// files under <data-dir>/audit/. Entries never contain invocation parameters:
// only time, caller source, action, duration and a short result label.
package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// RetentionDays is the default number of calendar days kept on disk.
const RetentionDays = 7

// DirName is the directory under data-dir that holds audit-YYYYMMDD.jsonl.
const DirName = "audit"

// Entry is one audited capability invocation.
type Entry struct {
	Time     time.Time `json:"time"`
	Source   string    `json:"source"`      // e.g. "hub:n_927ed73ea832" or "local"
	Action   string    `json:"action"`      // e.g. "shell.exec"
	Duration int64     `json:"duration_ms"` // wall-clock duration in milliseconds
	Result   string    `json:"result"`      // "ok" / "exit 1" / "denied: 中文原因"
}

// Dir returns <data-dir>/audit.
func Dir(dataDir string) string {
	return filepath.Join(dataDir, DirName)
}

func fileNameForDay(day time.Time) string {
	return "audit-" + day.In(time.Local).Format("20060102") + ".jsonl"
}

var appendMu sync.Mutex

// Append writes one JSONL line to <data-dir>/audit/audit-YYYYMMDD.jsonl. It
// opens the file with O_APPEND so existing lines are never rewritten.
func Append(dataDir string, e Entry) error {
	if strings.TrimSpace(dataDir) == "" {
		return errors.New("audit: dataDir is empty")
	}
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	line, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("audit: encode entry: %w", err)
	}
	line = append(line, '\n')

	dir := Dir(dataDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("audit: create dir: %w", err)
	}
	path := filepath.Join(dir, fileNameForDay(e.Time))

	appendMu.Lock()
	defer appendMu.Unlock()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("audit: open %s: %w", path, err)
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return fmt.Errorf("audit: append %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("audit: close %s: %w", path, err)
	}
	return nil
}

type auditFile struct {
	name string
	path string
	day  time.Time
}

func parseAuditFileName(name string) (time.Time, bool) {
	if !strings.HasPrefix(name, "audit-") || !strings.HasSuffix(name, ".jsonl") {
		return time.Time{}, false
	}
	middle := strings.TrimSuffix(strings.TrimPrefix(name, "audit-"), ".jsonl")
	if len(middle) != 8 {
		return time.Time{}, false
	}
	day, err := time.ParseInLocation("20060102", middle, time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return day, true
}

func listAuditFiles(dataDir string) ([]auditFile, error) {
	dir := Dir(dataDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	files := make([]auditFile, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		day, ok := parseAuditFileName(entry.Name())
		if !ok {
			continue
		}
		files = append(files, auditFile{
			name: entry.Name(),
			path: filepath.Join(dir, entry.Name()),
			day:  day,
		})
	}
	// Newest day first; the filename tie-breaker keeps ordering deterministic.
	sort.Slice(files, func(i, j int) bool {
		if !files[i].day.Equal(files[j].day) {
			return files[i].day.After(files[j].day)
		}
		return files[i].name > files[j].name
	})
	return files, nil
}

// Recent reads up to limit entries across all daily files, newest first. A
// limit <= 0 returns every retained entry. Malformed lines are skipped so one
// partial write cannot hide the rest of the audit trail.
func Recent(dataDir string, limit int) ([]Entry, error) {
	files, err := listAuditFiles(dataDir)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0)
	for _, file := range files {
		if limit > 0 && len(out) >= limit {
			break
		}
		data, err := os.ReadFile(file.path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
		// Files are append-only chronological, so scan backwards for newest.
		for i := len(lines) - 1; i >= 0; i-- {
			text := strings.TrimSpace(lines[i])
			if text == "" {
				continue
			}
			var entry Entry
			if err := json.Unmarshal([]byte(text), &entry); err != nil {
				continue
			}
			out = append(out, entry)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Time.After(out[j].Time)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Prune removes audit files whose date is outside the keepDays calendar-day
// window (today plus keepDays-1 previous days). keepDays <= 0 removes every
// existing audit file.
func Prune(dataDir string, keepDays int) error {
	files, err := listAuditFiles(dataDir)
	if err != nil {
		return err
	}
	now := time.Now().In(time.Local)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	cutoff := today.AddDate(0, 0, -(keepDays - 1))
	if keepDays <= 0 {
		cutoff = today.AddDate(0, 0, 1)
	}
	for _, file := range files {
		if file.day.Before(cutoff) {
			if err := os.Remove(file.path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

// StartPruner runs Prune once immediately and then every 24 hours until ctx is
// cancelled. Nodes call it at startup so retention needs no external cron.
func StartPruner(ctx context.Context, dataDir string, keepDays int) {
	if keepDays <= 0 {
		keepDays = RetentionDays
	}
	_ = Prune(dataDir, keepDays)
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = Prune(dataDir, keepDays)
			}
		}
	}()
}
