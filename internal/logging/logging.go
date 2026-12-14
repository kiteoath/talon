// Package logging sends Talon's diagnostic output to
// <data-dir>/logs/talon-YYYYMMDD.log, leaving stdout free for the single
// startup line.
package logging

import (
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type dailyWriter struct {
	dir    string
	prefix string

	mu  sync.Mutex
	day string
	f   *os.File
}

func (w *dailyWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	day := time.Now().Format("20060102")
	if w.f == nil || day != w.day {
		if w.f != nil {
			_ = w.f.Close()
		}
		name := filepath.Join(w.dir, w.prefix+day+".log")
		f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return 0, err
		}
		w.f = f
		w.day = day
	}
	return w.f.Write(p)
}

func (w *dailyWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

// Setup creates <data-dir>/logs and redirects the standard logger there. It
// returns a closer; the log file rotates at local midnight.
func Setup(dataDir string) (func(), error) {
	return SetupPrefix(dataDir, "talon-")
}

// SetupPrefix is Setup with a configurable file-name prefix. The MCP server
// uses "talon-mcp-" so its diagnostics do not mix with the hub/node log while
// still sharing the daily-rotation behavior. Existing callers keep the
// historical "talon-" prefix through Setup.
func SetupPrefix(dataDir, prefix string) (func(), error) {
	dir := filepath.Join(dataDir, "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	w := &dailyWriter{dir: dir, prefix: prefix}
	log.SetOutput(w)
	log.SetFlags(log.LstdFlags)
	log.SetPrefix("")
	return func() { _ = w.Close() }, nil
}
