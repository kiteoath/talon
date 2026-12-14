package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

func updateLogPath(dataDir string) string {
	return filepath.Join(dataDir, updateDirName, "last-update.log")
}

// resetUpdateLog starts a fresh log for one upgrade attempt. config.toml and
// logs/ live outside <data-dir>/update and are never touched.
func resetUpdateLog(dataDir string) error {
	if err := os.MkdirAll(filepath.Join(dataDir, updateDirName), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(updateLogPath(dataDir), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	return f.Close()
}

// appendUpdateLog appends one timestamped line. Logging failures are returned
// to the caller, but callers generally cannot recover from them; the important
// contract is that an upgrade failure is both logged and exits non-zero.
func appendUpdateLog(dataDir, level, format string, args ...any) error {
	if err := os.MkdirAll(filepath.Join(dataDir, updateDirName), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(updateLogPath(dataDir), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	line := fmt.Sprintf("%s [%s] %s\n", time.Now().Format("2006-01-02 15:04:05"), level, fmt.Sprintf(format, args...))
	_, err = io.WriteString(f, line)
	return err
}

// copyFile writes src to dst via a temporary file in dst's directory and
// renames it into place. That keeps a half-written executable from appearing
// under the final name.
func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".new"
	_ = os.Remove(tmp)
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	syncErr := out.Sync()
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return copyErr
	}
	if syncErr != nil {
		_ = os.Remove(tmp)
		return syncErr
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	if mode != 0 {
		_ = os.Chmod(tmp, mode)
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

type replacedFile struct {
	target string
	backup string
}

// replaceWithBackup renames the existing target to <target>.bak, then installs
// src. On failure the backup is restored immediately; the caller can use
// rollbackReplacement to undo a whole batch if a later file fails.
func replaceWithBackup(src, target string, mode os.FileMode) (replacedFile, error) {
	result := replacedFile{target: target}
	if _, err := os.Stat(target); err == nil {
		backup := target + ".bak"
		_ = os.Remove(backup)
		if err := os.Rename(target, backup); err != nil {
			return replacedFile{}, fmt.Errorf("备份 %s 失败：%v", target, err)
		}
		result.backup = backup
	} else if !os.IsNotExist(err) {
		return replacedFile{}, err
	}
	if err := copyFile(src, target, mode); err != nil {
		if result.backup != "" {
			_ = os.Remove(target)
			_ = os.Rename(result.backup, target)
		}
		return replacedFile{}, fmt.Errorf("替换 %s 失败：%v", target, err)
	}
	return result, nil
}

func rollbackReplacement(dataDir string, files []replacedFile) {
	for i := len(files) - 1; i >= 0; i-- {
		item := files[i]
		_ = os.Remove(item.target)
		if item.backup != "" {
			if err := os.Rename(item.backup, item.target); err != nil {
				_ = appendUpdateLog(dataDir, "error", "回滚 %s 失败：%v", item.target, err)
			}
		}
	}
}

func commitReplacement(files []replacedFile) {
	for _, item := range files {
		if item.backup != "" {
			_ = os.Remove(item.backup)
		}
		_ = os.Remove(item.target + ".new")
	}
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}
