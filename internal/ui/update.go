package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"talon/internal/config"
	"talon/internal/protocol"
)

// UpdateInfo is the result of checking the binary directory.
type UpdateInfo struct {
	Current     string `json:"current"`
	Latest      string `json:"latest"`
	Available   bool   `json:"available"`
	PublishedAt string `json:"publishedAt"`
	Notes       string `json:"notes"`
	DownloadURL string `json:"downloadUrl"`
	Source      string `json:"source"`
	Channel     string `json:"channel"`
	Message     string `json:"message"`
	CheckedAt   string `json:"checkedAt"`
}

type remoteManifest struct {
	Version     string `json:"version"`
	Notes       string `json:"notes"`
	PublishedAt string `json:"published_at"`
	URL         string `json:"url"`
}

func (c *Core) updateClient() *http.Client {
	if c.HTTP != nil {
		// Reuse the transport but allow a large binary download.
		return &http.Client{Transport: c.HTTP.Transport, Timeout: 6 * time.Minute}
	}
	return &http.Client{Timeout: 6 * time.Minute}
}

func (c *Core) updateBase() string {
	base := strings.TrimSpace(c.UpdateBase)
	if base == "" {
		base = DefaultUpdateBase
	}
	return strings.TrimRight(base, "/") + "/"
}

// CheckUpdate fetches a small version manifest from the binary directory. The
// release layout is:
//
//	<base>/version.json   {"version":"0.3.0","notes":"...","published_at":"...","url":"..."}
//	<base>/talon-win-amd64.exe
//
// If the manifest is absent, the check stays honest: it confirms the installer
// exists but refuses to guess a version from the binary.
func (c *Core) CheckUpdate() UpdateInfo {
	values, _ := config.Load(c.DataDir)
	channel, known := config.ParseUpdateChannel(values.UpdateChannel)
	info := UpdateInfo{
		Current:   protocol.Version,
		Channel:   channel,
		CheckedAt: time.Now().Format("2006-01-02 15:04:05"),
	}
	if !known {
		info.Message = fmt.Sprintf("update_channel 的值 %q 不认识，已按 stable 处理。", strings.TrimSpace(values.UpdateChannel))
	}
	manifest, source, note, err := c.lookupManifest(channel)
	if err != nil {
		info.Message = "检查更新失败：" + err.Error()
		return info
	}
	info.Source = source
	info.DownloadURL = manifest.URL
	info.PublishedAt = manifest.PublishedAt
	info.Notes = manifest.Notes
	if manifest.Version == "" {
		info.Message = note
		return info
	}
	info.Latest = manifest.Version
	cmp, ok := compareVersions(manifest.Version, protocol.Version)
	if !ok {
		info.Message = fmt.Sprintf("发布目录的版本号 %q 无法解析。", manifest.Version)
		return info
	}
	if cmp > 0 {
		info.Available = true
		info.Message = fmt.Sprintf("发现新版本 v%s（当前 v%s）。", manifest.Version, protocol.Version)
		return info
	}
	info.Message = fmt.Sprintf("已是最新版本（v%s）。", protocol.Version)
	return info
}

func (c *Core) lookupManifest(channel string) (remoteManifest, string, string, error) {
	base := c.updateBase()
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	if channel == config.UpdateChannelBeta {
		// Beta reads version-beta.json only. A missing beta manifest is
		// reported honestly; it never falls back to the stable manifest.
		const name = "version-beta.json"
		m, ok, err := c.fetchJSONManifest(client, base+name)
		if err != nil {
			return remoteManifest{}, "", "", err
		}
		if !ok {
			return remoteManifest{}, name, "当前发布源没有测试版清单（" + name + "）。", nil
		}
		if m.URL == "" {
			m.URL = base + "talon-win-amd64.exe"
		}
		return m, name, "", nil
	}

	// 1. version.json
	if m, ok, err := c.fetchJSONManifest(client, base+"version.json"); err != nil {
		return remoteManifest{}, "", "", err
	} else if ok {
		if m.URL == "" {
			m.URL = base + "talon-win-amd64.exe"
		}
		return m, "version.json", "", nil
	}

	// 2. version.txt / latest.txt (plain text)
	for _, name := range []string{"version.txt", "latest.txt"} {
		m, ok, err := c.fetchTextManifest(client, base+name)
		if err != nil {
			return remoteManifest{}, "", "", err
		}
		if ok {
			m.URL = base + "talon-win-amd64.exe"
			return m, name, "", nil
		}
	}

	// 3. No manifest. Confirm the artifact exists and explain rather than
	// inventing a version from the file name or timestamp.
	exeURL := base + "talon-win-amd64.exe"
	req, err := http.NewRequest(http.MethodHead, exeURL, nil)
	if err != nil {
		return remoteManifest{}, "", "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return remoteManifest{}, "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return remoteManifest{}, "", "", fmt.Errorf("发布目录返回 HTTP %d", resp.StatusCode)
	}
	size := resp.ContentLength
	note := "发布目录没有 version.json，无法比对版本号。"
	if size > 0 {
		note += fmt.Sprintf("安装包存在（%s", FormatBytes(size))
		if lm := resp.Header.Get("Last-Modified"); lm != "" {
			note += "，构建于 " + lm
		}
		note += "）。"
	}
	note += "请发布流程同时提供 version.json。"
	return remoteManifest{URL: exeURL}, "none", note, nil
}

func (c *Core) fetchJSONManifest(client *http.Client, url string) (remoteManifest, bool, error) {
	var m remoteManifest
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return m, false, err
	}
	req.Header.Set("Cache-Control", "no-store")
	resp, err := client.Do(req)
	if err != nil {
		return m, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return m, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return m, false, fmt.Errorf("%s 返回 HTTP %d", url, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return m, false, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, false, fmt.Errorf("%s 不是合法 JSON：%v", url, err)
	}
	m.Version = strings.TrimSpace(m.Version)
	if m.Version == "" {
		return m, false, fmt.Errorf("%s 缺少 version 字段", url)
	}
	return m, true, nil
}

func (c *Core) fetchTextManifest(client *http.Client, url string) (remoteManifest, bool, error) {
	var m remoteManifest
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return m, false, err
	}
	req.Header.Set("Cache-Control", "no-store")
	resp, err := client.Do(req)
	if err != nil {
		return m, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return m, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return m, false, fmt.Errorf("%s 返回 HTTP %d", url, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return m, false, err
	}
	line := strings.TrimSpace(strings.SplitN(string(data), "\n", 2)[0])
	if _, ok := parseVersion(line); !ok {
		return m, false, fmt.Errorf("%s 里的版本号 %q 无法解析", url, line)
	}
	m.Version = line
	return m, true, nil
}

// UpdateResult is returned by ApplyUpdate.
type UpdateResult struct {
	OK            bool   `json:"ok"`
	Message       string `json:"message"`
	Previous      string `json:"previous"`
	Updated       string `json:"updated"`
	NodeRestarted bool   `json:"nodeRestarted"`
}

// ApplyUpdate implements the update.ps1 sequence: check, download to
// talon.exe.new, stop this installation's talon.exe processes, swap the exe,
// then restart the TalonNode scheduled task or the node directly. confirm must
// be true; the frontend sets it only after its confirmation dialog.
func (c *Core) ApplyUpdate(confirm bool) UpdateResult {
	c.mu.Lock()
	defer c.mu.Unlock()

	res := UpdateResult{Previous: protocol.Version}
	if !confirm {
		res.Message = "需要先确认更新。"
		return res
	}
	info := c.CheckUpdate()
	if !info.Available || info.DownloadURL == "" {
		res.Message = info.Message
		return res
	}
	exe, err := c.nodeExecutable()
	if err != nil {
		res.Message = err.Error()
		return res
	}
	if _, err := os.Stat(exe); err != nil {
		res.Message = "找不到要替换的 talon.exe：" + err.Error()
		return res
	}

	newPath := exe + ".new"
	_ = os.Remove(newPath)
	if err := downloadFile(c.updateClient(), info.DownloadURL, newPath); err != nil {
		_ = os.Remove(newPath)
		res.Message = "下载失败：" + err.Error()
		return res
	}
	if err := verifyExecutable(newPath); err != nil {
		_ = os.Remove(newPath)
		res.Message = "下载的文件不可用：" + err.Error()
		return res
	}

	if err := platformStopNode(exe); err != nil {
		_ = os.Remove(newPath)
		res.Message = "停止节点失败：" + err.Error()
		return res
	}
	if err := replaceExecutable(exe, newPath); err != nil {
		_ = os.Remove(newPath)
		res.Message = "替换 talon.exe 失败（可能仍有进程占用）：" + err.Error()
		return res
	}

	role := strings.TrimSpace(c.Role)
	if role == "" {
		role = "node"
	}
	restarted, restartErr := platformRestartRole(exe, c.DataDir, role)
	res.OK = true
	res.Updated = info.Latest
	res.NodeRestarted = restarted
	res.Message = fmt.Sprintf("已更新到 v%s。", info.Latest)
	if restarted {
		if role == "hub" {
			res.Message += "Hub 已重新启动。"
		} else {
			res.Message += "节点已重新启动。"
		}
	} else {
		target := "节点"
		if role == "hub" {
			target = "Hub"
		}
		res.Message += "文件已替换，但" + target + "未能自动启动"
		if restartErr != nil {
			res.Message += "：" + restartErr.Error()
		} else {
			res.Message += "。"
		}
	}
	return res
}

func downloadFile(client *http.Client, url, dest string) error {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Cache-Control", "no-store")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	const max = 256 << 20
	n, copyErr := io.Copy(f, io.LimitReader(resp.Body, max+1))
	syncErr := f.Sync()
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if syncErr != nil {
		return syncErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n > max {
		return fmt.Errorf("安装包超过 %s", FormatBytes(max))
	}
	if n < 1_000_000 {
		return fmt.Errorf("安装包太小（%d 字节）", n)
	}
	return nil
}

func verifyExecutable(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var magic [2]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return err
	}
	if magic[0] != 'M' || magic[1] != 'Z' {
		return fmt.Errorf("不是有效的 Windows 可执行文件")
	}
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() < 1_000_000 {
		return fmt.Errorf("文件太小（%d 字节）", st.Size())
	}
	return nil
}

func replaceExecutable(exe, newPath string) error {
	backup := exe + ".old"
	_ = os.Remove(backup)
	if err := os.Rename(exe, backup); err != nil {
		return err
	}
	var lastErr error
	for i := 0; i < 10; i++ {
		if err := os.Rename(newPath, exe); err == nil {
			_ = os.Remove(backup)
			return nil
		} else {
			lastErr = err
		}
		time.Sleep(250 * time.Millisecond)
	}
	// Put the old binary back so the installation remains runnable.
	_ = os.Rename(backup, exe)
	return lastErr
}

// nodeExecutable resolves the talon binary that runs the node role. The UI is
// normally launched by `talon ui` with --node-exe; the same-directory fallback
// keeps `talon-ui.exe` usable when it was started by hand.
func (c *Core) nodeExecutable() (string, error) {
	if c.NodeExe != "" {
		return filepath.Abs(c.NodeExe)
	}
	self, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("无法定位程序目录：%v", err)
	}
	dir := filepath.Dir(self)
	// Windows ships talon.exe; Linux and the other Unix builds use talon.
	nodeName := "talon.exe"
	if runtime.GOOS != "windows" {
		nodeName = "talon"
	}
	candidate := filepath.Join(dir, nodeName)
	if _, err := os.Stat(candidate); err == nil {
		return filepath.Abs(candidate)
	}
	if strings.EqualFold(filepath.Base(self), nodeName) {
		return filepath.Abs(self)
	}
	return "", fmt.Errorf("同目录下找不到 %s，无法定位节点程序。", nodeName)
}

// parseVersion accepts "1.2.3", "v1.2.3" and prerelease suffixes such as
// "1.2.3-rc1"; the prerelease part is ignored for ordering this phase.
func parseVersion(s string) ([]int, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	if s == "" {
		return nil, false
	}
	parts := strings.Split(s, ".")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			return nil, false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

func compareVersions(a, b string) (int, bool) {
	av, ok := parseVersion(a)
	if !ok {
		return 0, false
	}
	bv, ok := parseVersion(b)
	if !ok {
		return 0, false
	}
	for i := 0; i < len(av) || i < len(bv); i++ {
		var x, y int
		if i < len(av) {
			x = av[i]
		}
		if i < len(bv) {
			y = bv[i]
		}
		if x < y {
			return -1, true
		}
		if x > y {
			return 1, true
		}
	}
	return 0, true
}
