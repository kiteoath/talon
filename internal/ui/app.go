// Package ui implements the backend of the Talon desktop settings window.
//
// The UI is a separate, short-lived process. It reads and writes the same
// config.toml as `talon node` through internal/config, asks the loopback hub
// management API for live node state, and never starts or stops the node
// unless the user explicitly asks for a one-click update.
package ui

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"talon/internal/audit"
	"talon/internal/config"
	"talon/internal/executor"
	"talon/internal/node"
	"talon/internal/protocol"
)

const (
	// DefaultHubAPI is the loopback management API used by `talon hub`.
	DefaultHubAPI = "http://127.0.0.1:18790"
	// DefaultUpdateBase is the legacy public binary directory used by the
	// in-app one-click updater. The URL itself lives in config so the UI layer
	// carries no hard-coded update source.
	DefaultUpdateBase = config.LegacyUpdateBase

	RegistryRunPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	AutostartValue  = "TalonNode"
)

// Core is the UI backend. One instance lives for the lifetime of the window.
type Core struct {
	DataDir    string
	HubAPI     string
	UpdateBase string
	NodeExe    string
	HTTP       *http.Client
	// Role is "node" or "hub". It only affects a few messages and which
	// process ApplyUpdate restarts; the CLI behavior is unchanged.
	Role string

	mu sync.Mutex

	// The service hooks below are nil in production and replaced by tests so
	// status/stop/restart can be exercised without touching a real node.
	probeServiceFn func(dataDir, nodeExe string) (serviceProcess, bool, string, error)
	stopServiceFn  func(proc serviceProcess) error
	startServiceFn func(exe string, args []string, dir string, env []string) (int, error)
	stopTimeout    time.Duration

	// startUninstallFn is executor.StartDetached in production. Tests replace
	// it so RunUninstall can inspect the detached command without running the
	// uninstall script for real.
	startUninstallFn func(exe string, args []string, dir string, env []string) (int, error)
}

// NewCore creates a backend rooted at dataDir.
func NewCore(dataDir string) *Core {
	if dataDir == "" {
		dataDir = "."
	}
	if abs, err := filepath.Abs(dataDir); err == nil {
		dataDir = abs
	}
	return &Core{
		DataDir:    dataDir,
		HubAPI:     DefaultHubAPI,
		UpdateBase: DefaultUpdateBase,
		HTTP:       &http.Client{Timeout: 15 * time.Second},
		Role:       "node",
	}
}

// ------------------------------------------------------------------ overview

// Overview is everything the overview page shows.
type Overview struct {
	State             string `json:"state"` // online | offline | pending | unconfigured | unknown
	StateLabel        string `json:"stateLabel"`
	StatusDetail      string `json:"statusDetail"`
	HubURL            string `json:"hubUrl"`
	NodeName          string `json:"nodeName"`
	NodeID            string `json:"nodeId"`
	Version           string `json:"version"`
	LastSeen          string `json:"lastSeen"`
	LastSeenLabel     string `json:"lastSeenLabel"`
	LastSeenUnix      int64  `json:"lastSeenUnix"`
	HubReachable      bool   `json:"hubReachable"`
	HubReachableKnown bool   `json:"hubReachableKnown"`
	HubVersion        string `json:"hubVersion"`
	HubProtocol       int    `json:"hubProtocol"`
	TokenConfigured   bool   `json:"tokenConfigured"`
	DataDir           string `json:"dataDir"`
	ConfigPath        string `json:"configPath"`
}

type nodeRecord struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Platform     string   `json:"platform"`
	Online       bool     `json:"online"`
	Status       string   `json:"status"`
	Approved     bool     `json:"approved"`
	LastSeen     int64    `json:"last_seen"`
	Caps         []string `json:"caps"`
	DisabledCaps []string `json:"disabled_caps"`
	Builtin      bool     `json:"builtin"`
}

type healthRecord struct {
	OK       bool   `json:"ok"`
	Version  string `json:"version"`
	Protocol int    `json:"protocol"`
}

// GetOverview reads config.toml and, when the hub is reachable, the live
// /nodes table. It never mutates anything.
func (c *Core) GetOverview() Overview {
	values, cfgErr := config.Load(c.DataDir)
	name := strings.TrimSpace(values.Name)
	if name == "" {
		name, _ = os.Hostname()
	}
	out := Overview{
		State:           "unconfigured",
		StateLabel:      "未配置",
		HubURL:          strings.TrimSpace(values.Hub),
		NodeName:        name,
		Version:         protocol.Version,
		TokenConfigured: strings.TrimSpace(values.Token) != "",
		DataDir:         c.DataDir,
		ConfigPath:      config.Path(c.DataDir),
	}
	if cfgErr != nil {
		out.State = "unknown"
		out.StateLabel = "状态未知"
		out.StatusDetail = "读取 config.toml 失败：" + cfgErr.Error()
		return out
	}

	// The node writes its assigned id to the log on every successful connect.
	// Use it as a fallback identity when the hub is down or the node was
	// renamed after its last run.
	logID, logTime, logConnected := c.lastConnectionFromLogs()
	if logID != "" {
		out.NodeID = logID
	}
	if !logTime.IsZero() {
		out.LastSeen = logTime.Format("2006-01-02 15:04:05")
		out.LastSeenUnix = logTime.Unix()
	}

	// `talon node` stays resident and waits for both halves of the credential,
	// so a missing hub or token is "未配置" here too — not "离线".
	if out.HubURL == "" || !out.TokenConfigured {
		out.State = "unconfigured"
		out.StateLabel = "未配置"
		switch {
		case out.HubURL == "" && !out.TokenConfigured:
			out.StatusDetail = "还没有填写 Hub 地址和令牌。打开「连接」页完成配置。"
		case out.HubURL == "":
			out.StatusDetail = "还没有填写 Hub 地址。打开「连接」页完成配置。"
		default:
			out.StatusDetail = "还没有填写节点令牌。打开「连接」页完成配置。"
		}
		return out
	}

	// 远程 Hub：管理 API 只在 hub 本机的回环地址上，节点机器探不到
	// /health，所以改用节点日志里最后一条连接记录判断在线状态。
	if !isLocalHubURL(out.HubURL) {
		out.LastSeenLabel = "最近连接"
		switch {
		case logID != "" && logConnected:
			out.State = "online"
			out.StateLabel = "在线"
			out.StatusDetail = "远程 Hub " + out.HubURL + "：日志显示最近一次连接成功。"
		case !logTime.IsZero():
			out.State = "offline"
			out.StateLabel = "离线"
			out.StatusDetail = "远程 Hub " + out.HubURL + "：日志显示最后一次连接已断开。"
		default:
			out.State = "unknown"
			out.StateLabel = "状态未知"
			out.StatusDetail = "远程 Hub " + out.HubURL + "：日志里没有连接记录。"
		}
		return out
	}

	health, healthErr := c.fetchHealth()
	if healthErr != nil {
		out.State = "offline"
		out.StateLabel = "离线"
		out.HubReachableKnown = true
		out.StatusDetail = "Hub 未运行（" + c.HubAPI + "）：" + healthErr.Error()
		out.LastSeenLabel = "最近连接"
		return out
	}
	out.HubReachable = true
	out.HubVersion = health.Version
	out.HubProtocol = health.Protocol

	token := strings.TrimSpace(values.NodeToken)
	if token == "" {
		token = strings.TrimSpace(values.Token)
	}
	if token == "" {
		out.State = "unknown"
		out.StateLabel = "状态未知"
		out.StatusDetail = "Hub 在线，但还没有配置可用于管理 API 的令牌。请打开「连接」页填写共享令牌。"
		out.LastSeenLabel = "最近连接"
		return out
	}

	nodes, err := c.fetchNodes(token)
	if err != nil {
		out.State = "unknown"
		out.StateLabel = "状态未知"
		out.StatusDetail = "无法读取 /nodes：" + err.Error()
		out.LastSeenLabel = "最近连接"
		return out
	}

	rec, ok := matchNode(nodes, name, out.NodeID)
	if !ok {
		out.State = "offline"
		out.StateLabel = "离线"
		out.StatusDetail = "Hub 在线，但节点表里还没有这台机器。启动 talon node 后会自动登记。"
		out.LastSeenLabel = "最近连接"
		return out
	}
	out.NodeID = rec.ID
	out.NodeName = rec.Name
	if rec.LastSeen > 0 {
		out.LastSeen = time.Unix(rec.LastSeen, 0).Format("2006-01-02 15:04:05")
		out.LastSeenUnix = rec.LastSeen
	}
	if rec.Status == "pending" {
		out.State = "pending"
		out.StateLabel = "待批准"
		out.StatusDetail = "节点已连上 Hub，请在 Hub 的「节点」页批准。"
		out.LastSeenLabel = "最近心跳"
		return out
	}
	if rec.Online {
		out.State = "online"
		out.StateLabel = "在线"
		out.StatusDetail = "节点已连接，Hub 正在接收心跳。"
		out.LastSeenLabel = "最近心跳"
		return out
	}
	out.State = "offline"
	out.StateLabel = "离线"
	out.StatusDetail = "Hub 在线，但节点当前没有连接（最近一次连接见右侧时间）。"
	out.LastSeenLabel = "最近连接"
	return out
}

func matchNode(nodes []nodeRecord, name, id string) (nodeRecord, bool) {
	if id != "" {
		for _, n := range nodes {
			if n.ID == id {
				return n, true
			}
		}
	}
	for _, n := range nodes {
		if n.Name == name {
			return n, true
		}
	}
	return nodeRecord{}, false
}

func (c *Core) fetchHealth() (healthRecord, error) {
	var h healthRecord
	req, err := http.NewRequest(http.MethodGet, strings.TrimRight(c.HubAPI, "/")+"/health", nil)
	if err != nil {
		return h, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return h, friendlyNetworkError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return h, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&h); err != nil {
		return h, err
	}
	return h, nil
}

func (c *Core) fetchNodes(token string) ([]nodeRecord, error) {
	req, err := http.NewRequest(http.MethodGet, strings.TrimRight(c.HubAPI, "/")+"/nodes", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, friendlyNetworkError(err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, fmt.Errorf("管理 API 拒绝了令牌（HTTP %d）", resp.StatusCode)
	default:
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var nodes []nodeRecord
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&nodes); err != nil {
		return nil, err
	}
	return nodes, nil
}

func friendlyNetworkError(err error) error {
	var op *net.OpError
	if errors.As(err, &op) {
		lower := strings.ToLower(op.Err.Error())
		switch {
		case strings.Contains(lower, "refused"):
			return fmt.Errorf("连接被拒绝")
		case strings.Contains(lower, "no such host"):
			return fmt.Errorf("找不到主机")
		case strings.Contains(lower, "timeout"), strings.Contains(lower, "deadline exceeded"):
			return fmt.Errorf("连接超时")
		case strings.Contains(lower, "cannot assign requested address"):
			return fmt.Errorf("无法分配本地地址")
		}
		return fmt.Errorf("连接失败（%s）", op.Err)
	}
	return err
}

var connectedRe = regexp.MustCompile(`connected as (n_[0-9a-f]+)`)
var logTimeRe = regexp.MustCompile(`^(\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2})`)

func (c *Core) lastConnectionFromLogs() (string, time.Time, bool) {
	path, _ := c.latestLogPath()
	if path == "" {
		return "", time.Time{}, false
	}
	lines, _, err := tailLines(path, 500)
	if err != nil {
		return "", time.Time{}, false
	}
	// 从后往前找第一条「连接成功」或「连接断开」的记录：谁在前谁就是当前状态。
	for i := len(lines) - 1; i >= 0; i-- {
		if m := connectedRe.FindStringSubmatch(lines[i]); m != nil {
			var ts time.Time
			if tm := logTimeRe.FindStringSubmatch(lines[i]); tm != nil {
				ts, _ = time.ParseInLocation("2006/01/02 15:04:05", tm[1], time.Local)
			}
			return m[1], ts, true
		}
		if strings.Contains(lines[i], "connection ended") {
			var ts time.Time
			if tm := logTimeRe.FindStringSubmatch(lines[i]); tm != nil {
				ts, _ = time.ParseInLocation("2006/01/02 15:04:05", tm[1], time.Local)
			}
			return "", ts, false
		}
	}
	return "", time.Time{}, false
}

// isLocalHubURL reports whether the configured hub runs on this machine.
// Only a loopback hub exposes the management API (and its /health endpoint)
// to the settings window; a remote hub can only be judged by node logs.
func isLocalHubURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

// ------------------------------------------------------------------ connection

// Connection is the editable connection form.
type Connection struct {
	Hub           string   `json:"hub"`
	Token         string   `json:"token"`
	Name          string   `json:"name"`
	HasToken      bool     `json:"hasToken"`
	Dedicated     bool     `json:"dedicated"`
	Hostname      string   `json:"hostname"`
	ConfigPath    string   `json:"configPath"`
	Tags          []string `json:"tags"`
	HubProxy      string   `json:"hubProxy"`
	TLSMode       string   `json:"tlsMode"`
	TLSPin        string   `json:"tlsPin"`
	AutoReconnect bool     `json:"autoReconnect"`
}

// GetConnection returns the current node settings. The frontend masks Token by
// default and only reveals it after the user presses 显示. A pairing-issued
// dedicated token is never sent in full: only a short mask is returned, and the
// UI leaves it untouched (a new pairing replaces it).
func (c *Core) GetConnection() Connection {
	values, _ := config.Load(c.DataDir)
	host, _ := os.Hostname()
	token := strings.TrimSpace(values.Token)
	dedicated := strings.HasPrefix(token, "tln_p_")
	if dedicated {
		token = maskToken(token)
	}
	tlsMode := strings.ToLower(strings.TrimSpace(values.TLSMode))
	if tlsMode == "" {
		tlsMode = config.TLSModeStrict
	}
	return Connection{
		Hub:           values.Hub,
		Token:         token,
		Name:          values.Name,
		HasToken:      strings.TrimSpace(values.Token) != "",
		Dedicated:     dedicated,
		Hostname:      host,
		ConfigPath:    config.Path(c.DataDir),
		Tags:          nonNilStrings(values.Tags),
		HubProxy:      values.HubProxy,
		TLSMode:       tlsMode,
		TLSPin:        values.TLSPin,
		AutoReconnect: values.AutoReconnect,
	}
}

// SaveResult is returned by SaveConnection.
type SaveResult struct {
	OK         bool   `json:"ok"`
	Message    string `json:"message"`
	ConfigPath string `json:"configPath"`
}

// SaveConnection validates and writes hub/token/name to config.toml.
func (c *Core) SaveConnection(hub, token, name string) SaveResult {
	hub = strings.TrimSpace(hub)
	token = strings.TrimSpace(token)
	name = strings.TrimSpace(name)
	res := SaveResult{ConfigPath: config.Path(c.DataDir)}
	if err := validateHubURL(hub); err != nil {
		res.Message = err.Error()
		return res
	}
	if name == "" {
		name, _ = os.Hostname()
	}
	existing, _ := config.Load(c.DataDir)
	// 空串或掩码 = 「不动令牌」。配对得到的 tln_p_ 在界面上只显示前 10 位 + …，
	// 用户改 Hub / 名字时输入框里留的就是那串掩码；照原样写回会把真令牌毁掉，
	// 重启后节点直接认证失败。所以这里一律沿用已有值，只有真填了新值才覆盖。
	effective, ok := resolveTokenValue(token, existing.Token)
	if !ok {
		res.Message = "共享令牌不能为空，且这台机器上还没有已保存的令牌。"
		return res
	}
	if err := config.SaveNode(c.DataDir, config.Values{
		Hub: hub, Token: effective, Name: name, StartMinimized: existing.StartMinimized,
		BrowserExecutable: existing.BrowserExecutable,
		BrowserRuntime:    existing.BrowserRuntime,
	}); err != nil {
		res.Message = "写入 config.toml 失败：" + err.Error()
		return res
	}
	res.OK = true
	// 待配置的节点会轮询 config.toml 并自动开始连接；已连接的节点当前不会热
	// 重连，所以提示仍然保留「重启」这一半。
	const saved = "保存后：未连接的节点会自动开始连接；已连接的节点点「立即重连」或重启节点后生效。"
	if effective != token {
		res.Message = "已保存到 config.toml（令牌沿用原有值）。" + saved
	} else {
		res.Message = "已保存到 config.toml。" + saved
	}
	return res
}

// TestResult is returned by TestConnection.
type TestResult struct {
	OK        bool   `json:"ok"`
	Message   string `json:"message"`
	LatencyMS int64  `json:"latencyMs"`
}

// TestConnection performs a real WebSocket handshake with the node token. It
// deliberately does not send a hello frame: that would register a second
// node record and briefly kick the running node with the same name.
func (c *Core) TestConnection(hub, token string) TestResult {
	hub = strings.TrimSpace(hub)
	token = strings.TrimSpace(token)
	if err := validateHubURL(hub); err != nil {
		return TestResult{Message: err.Error()}
	}
	// 与 SaveConnection 同一套规则：留空或掩码 = 用配置里已存的令牌，
	// 这样配对令牌的机器也能在不重新输入令牌的前提下测试新 Hub 地址。
	values, _ := config.Load(c.DataDir)
	effective, ok := resolveTokenValue(token, values.Token)
	if !ok {
		return TestResult{Message: "共享令牌不能为空，且这台机器上还没有已保存的令牌。"}
	}
	token = effective
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)
	dialer, err := node.NewDialer(node.DialOptions{
		Proxy:   values.HubProxy,
		TLSMode: values.TLSMode,
		TLSPin:  values.TLSPin,
	})
	if err != nil {
		return TestResult{Message: "连接选项无效：" + err.Error()}
	}
	start := time.Now()
	conn, resp, err := dialer.DialContext(ctx, hub, header)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		if resp != nil {
			switch resp.StatusCode {
			case http.StatusUnauthorized, http.StatusForbidden:
				return TestResult{LatencyMS: latency, Message: fmt.Sprintf("Hub 拒绝了令牌（HTTP %d）。", resp.StatusCode)}
			}
			return TestResult{LatencyMS: latency, Message: fmt.Sprintf("Hub 返回 HTTP %d。", resp.StatusCode)}
		}
		return TestResult{LatencyMS: latency, Message: "连接失败：" + err.Error()}
	}
	_ = conn.Close()
	return TestResult{OK: true, LatencyMS: latency, Message: fmt.Sprintf("握手成功（%d ms），令牌有效。", latency)}
}

func validateHubURL(raw string) error {
	if raw == "" {
		return fmt.Errorf("Hub 地址不能为空。")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("Hub 地址格式不对：%v", err)
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return fmt.Errorf("Hub 地址必须以 ws:// 或 wss:// 开头。")
	}
	if u.Host == "" {
		return fmt.Errorf("Hub 地址缺少主机名。")
	}
	return nil
}

// ------------------------------------------------------------------ pairing

// PairResult is returned by PairWithCode. TokenTip is a short prefix of the
// dedicated token (for display only); the complete token never leaves the
// backend.
type PairResult struct {
	OK       bool   `json:"ok"`
	Message  string `json:"message"`
	NodeID   string `json:"nodeId,omitempty"`
	TokenTip string `json:"tokenTip,omitempty"` // e.g. "tln_p_ab12…"
}

var pairCodeRe = regexp.MustCompile(`^[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}$`)

const pairTokenWait = 20 * time.Second

// PairWithCode stores a one-time pair code, restarts this machine's node with
// `--pair`, and waits for the node to persist the dedicated `tln_p_` token the
// hub issues in its welcome frame.
//
// The pair code is never logged. On every post-write exit path it is removed
// from config.toml again so a failed attempt cannot leave a stale credential
// behind; the previous token is preserved unless the node itself replaces it.
func (c *Core) PairWithCode(hub, code, name string) PairResult {
	c.mu.Lock()
	defer c.mu.Unlock()

	hub = strings.TrimSpace(hub)
	code = strings.ToUpper(strings.TrimSpace(code))
	name = strings.TrimSpace(name)
	res := PairResult{}
	if err := validateHubURL(hub); err != nil {
		res.Message = err.Error()
		return res
	}
	if !pairCodeRe.MatchString(code) {
		res.Message = "配对码格式应为 XXXX-XXXX（8 位十六进制）。"
		return res
	}
	if name == "" {
		name, _ = os.Hostname()
	}
	exe, err := c.nodeExecutable()
	if err != nil {
		res.Message = "找不到 talon.exe：" + err.Error()
		return res
	}
	if _, err := os.Stat(exe); err != nil {
		res.Message = "找不到 talon.exe：" + err.Error()
		return res
	}

	existing, _ := config.Load(c.DataDir)
	// Keep the old token: the node needs it only if pairing fails; on success
	// the welcome frame overwrites it with the dedicated token.
	if err := config.SaveNode(c.DataDir, config.Values{
		Hub: hub, Token: existing.Token, Name: name, PairCode: code,
		StartMinimized:    existing.StartMinimized,
		BrowserExecutable: existing.BrowserExecutable,
		BrowserRuntime:    existing.BrowserRuntime,
	}); err != nil {
		res.Message = "写入 config.toml 失败：" + err.Error()
		return res
	}
	started := time.Now()
	restarted, restartErr := platformRestartNodeWithPair(exe, c.DataDir, code)
	if !restarted {
		c.clearPairCode()
		res.Message = "启动节点失败"
		if restartErr != nil {
			res.Message += "：" + restartErr.Error()
		} else {
			res.Message += "。"
		}
		return res
	}

	deadline := time.Now().Add(pairTokenWait)
	for time.Now().Before(deadline) {
		if v, err := config.Load(c.DataDir); err == nil && strings.HasPrefix(strings.TrimSpace(v.Token), "tln_p_") {
			token := strings.TrimSpace(v.Token)
			c.clearPairCode()
			res.OK = true
			res.Message = "配对成功，已换发专属令牌。"
			res.TokenTip = maskToken(token)
			if id, ts, _ := c.lastConnectionFromLogs(); id != "" && !ts.IsZero() && !ts.Before(started.Add(-2*time.Second)) {
				res.NodeID = id
			}
			return res
		}
		time.Sleep(250 * time.Millisecond)
	}

	c.clearPairCode()
	res.Message = "配对超时：20 秒内没有换发专属令牌。请确认配对码未过期、Hub 地址正确，并查看节点日志。"
	return res
}

// clearPairCode removes pair_code while preserving hub/token/name. Load errors
// are ignored on purpose: a failed cleanup must not mask the pairing result.
func (c *Core) clearPairCode() {
	v, err := config.Load(c.DataDir)
	if err != nil || v.PairCode == "" {
		return
	}
	v.PairCode = ""
	_ = config.SaveNode(c.DataDir, v)
}

// maskToken returns at most the first ten characters plus an ellipsis.
func maskToken(token string) string {
	if len(token) <= 10 {
		return token
	}
	return token[:10] + "…"
}

// isMaskedToken reports whether the value is the display mask produced by
// maskToken (or a hand-typed stand-in), not a real token. Real tokens are
// tln_/tln_p_ plus base64url characters — they never contain U+2026 or "..." .
func isMaskedToken(value string) bool {
	return strings.Contains(value, "…") || strings.Contains(value, "...")
}

// resolveTokenValue decides which token to actually use for a save/test call.
// An empty value or a display mask means "keep what's already in config.toml";
// anything else is a real new token and wins. The second return is false when
// there is nothing to fall back to.
func resolveTokenValue(input, existing string) (string, bool) {
	input = strings.TrimSpace(input)
	if input != "" && !isMaskedToken(input) {
		return input, true
	}
	existing = strings.TrimSpace(existing)
	if existing == "" {
		return "", false
	}
	return existing, true
}

// ------------------------------------------------------------------ capabilities

// Capability is one editable capability row.
type Capability struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Label       string `json:"label"`
	Platform    string `json:"platform"`
	Enabled     bool   `json:"enabled"`
	Locked      bool   `json:"locked"`
	DisabledBy  string `json:"disabledBy"` // "" | "local" | "hub" | "both"
}

var capDescriptions = map[string]string{
	"sys.info":        "采集 CPU、内存、磁盘、网卡和进程 Top 等系统信息。",
	"shell.exec":      "在本机执行 PowerShell / shell 命令，并回传 stdout / stderr。",
	"fs.list":         "列出指定目录下的文件与子目录。",
	"fs.read":         "读取指定文件的原始内容。",
	"fs.write":        "写入、创建或覆盖文件（高危，请只在可信 Hub 上使用）。",
	"process.manage":  "后台进程托管：启动、查询日志和结束进程。",
	"browser.cdp":     "通过 CDP 控制本机浏览器会话。",
	"screen.snapshot": "截取当前桌面并返回 PNG（需要可用的桌面会话）。",
	"computer.act":    "注入鼠标点击、键盘输入、滚轮和拖拽（需要未锁屏的交互桌面）。",
	"notify":          "在本机弹出系统通知。",
}

var capLabels = map[string]string{
	"sys.info":        "基础信息",
	"shell.exec":      "执行命令",
	"fs.list":         "列出目录",
	"fs.read":         "读取文件",
	"fs.write":        "写入文件",
	"process.manage":  "后台进程",
	"browser.cdp":     "浏览器控制",
	"screen.snapshot": "屏幕截图",
	"computer.act":    "桌面操作",
	"notify":          "系统通知",
}

// GetCapabilities reports all capabilities this build implements, including
// locally or Hub-disabled ones so the settings page can offer switches for
// them. Enabled is false when either side disables the capability (union).
func (c *Core) GetCapabilities() []Capability {
	values, _ := config.Load(c.DataDir)
	localDisabled := make(map[string]bool)
	for _, name := range values.DisabledCaps {
		localDisabled[strings.ToLower(strings.TrimSpace(name))] = true
	}
	hubList := c.localHubDisabledCaps(values)
	hubDisabled := make(map[string]bool)
	for _, name := range hubList {
		hubDisabled[strings.ToLower(strings.TrimSpace(name))] = true
	}
	merged := config.MergeDisabledCaps(values.DisabledCaps, hubList)
	mergedSet := make(map[string]bool, len(merged))
	for _, name := range merged {
		mergedSet[name] = true
	}

	caps := executor.ImplementedCaps()
	sort.Strings(caps)
	out := make([]Capability, 0, len(caps))
	for _, name := range caps {
		desc, ok := capDescriptions[name]
		if !ok {
			desc = "本构建实现了该能力。"
		}
		label, ok := capLabels[name]
		if !ok {
			label = name
		}
		platform := "通用"
		if strings.HasPrefix(name, "screen.") || name == "computer.act" {
			platform = "Windows"
		}
		locked := name == config.ProtectedCapSysInfo
		enabled := !mergedSet[name]
		disabledBy := ""
		if locked {
			enabled = true
		} else {
			local := localDisabled[name]
			hub := hubDisabled[name]
			switch {
			case local && hub:
				disabledBy = "both"
			case local:
				disabledBy = "local"
			case hub:
				disabledBy = "hub"
			}
		}
		out = append(out, Capability{
			Name:        name,
			Description: desc,
			Label:       label,
			Platform:    platform,
			Enabled:     enabled,
			Locked:      locked,
			DisabledBy:  disabledBy,
		})
	}
	return out
}

// localHubDisabledCaps fetches the Hub's NodeRecord.DisabledCaps for this node
// when the configured Hub runs on this machine. Remote management APIs are not
// reachable from a remote node, so the local policy remains the node-side
// source of truth there (the Hub still enforces its own deny list on /invoke).
func (c *Core) localHubDisabledCaps(values config.Values) []string {
	if !isLocalHubURL(values.Hub) {
		return nil
	}
	token := strings.TrimSpace(values.NodeToken)
	if token == "" {
		token = strings.TrimSpace(values.Token)
	}
	if token == "" {
		return nil
	}
	nodes, err := c.fetchNodes(token)
	if err != nil {
		return nil
	}
	name := strings.TrimSpace(values.Name)
	if name == "" {
		name, _ = os.Hostname()
	}
	rec, ok := matchNode(nodes, name, values.NodeID)
	if !ok {
		return nil
	}
	return rec.DisabledCaps
}

// CapabilityPolicy is the editable node-side capability configuration.
type CapabilityPolicy struct {
	OK                 bool     `json:"ok"`
	DisabledCaps       []string `json:"disabledCaps"`
	ShellAllowlist     []string `json:"shellAllowlist"`
	ShellDenylist      []string `json:"shellDenylist"`
	FsAllowPaths       []string `json:"fsAllowPaths"`
	ExecTimeoutSeconds int      `json:"execTimeoutSeconds"`
	AllowElevated      bool     `json:"allowElevated"`
	ConfigPath         string   `json:"configPath"`
	Message            string   `json:"message"`
}

func capabilityPolicyFromValues(dataDir string, values config.Values) CapabilityPolicy {
	return CapabilityPolicy{
		OK:                 true,
		DisabledCaps:       nonNilStrings(values.DisabledCaps),
		ShellAllowlist:     nonNilStrings(values.ShellAllowlist),
		ShellDenylist:      nonNilStrings(values.ShellDenylist),
		FsAllowPaths:       nonNilStrings(values.FsAllowPaths),
		ExecTimeoutSeconds: values.ExecTimeoutSeconds,
		AllowElevated:      values.AllowElevated,
		ConfigPath:         config.Path(dataDir),
	}
}

func nonNilStrings(list []string) []string {
	if list == nil {
		return []string{}
	}
	return append([]string{}, list...)
}

func trimmedList(list []string) []string {
	out := make([]string, 0, len(list))
	for _, raw := range list {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		out = append(out, value)
	}
	return out
}

// GetCapabilityPolicy returns the local policy currently stored in config.toml.
func (c *Core) GetCapabilityPolicy() CapabilityPolicy {
	values, err := config.Load(c.DataDir)
	out := capabilityPolicyFromValues(c.DataDir, values)
	if err != nil {
		out.OK = false
		out.Message = "读取 config.toml 失败：" + err.Error()
	}
	return out
}

// SetCapabilityEnabled writes disabled_caps immediately. sys.info is locked on
// and ignores disable requests.
func (c *Core) SetCapabilityEnabled(name string, enabled bool) CapabilityPolicy {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == config.ProtectedCapSysInfo {
		out := c.GetCapabilityPolicy()
		out.Message = "sys.info 是诊断能力，永远开启，不能被禁用。"
		return out
	}
	if name == "" {
		out := c.GetCapabilityPolicy()
		out.OK = false
		out.Message = "能力名不能为空。"
		return out
	}
	values, err := config.Load(c.DataDir)
	if err != nil {
		out := capabilityPolicyFromValues(c.DataDir, values)
		out.OK = false
		out.Message = "读取 config.toml 失败：" + err.Error()
		return out
	}
	next := make([]string, 0, len(values.DisabledCaps)+1)
	for _, existing := range values.DisabledCaps {
		if existing != name {
			next = append(next, existing)
		}
	}
	if !enabled {
		next = append(next, name)
	}
	values.DisabledCaps = config.MergeDisabledCaps(next, nil)
	if err := config.SavePolicy(c.DataDir, values); err != nil {
		out := capabilityPolicyFromValues(c.DataDir, values)
		out.OK = false
		out.Message = "写入 config.toml 失败：" + err.Error()
		return out
	}
	out := c.GetCapabilityPolicy()
	if enabled {
		out.Message = "已开启能力 " + name + "；下一次调用立即生效（无需重启节点）。"
	} else {
		out.Message = "已禁用能力 " + name + "；下一次调用立即生效（无需重启节点）。"
	}
	return out
}

// SaveShellPolicy writes shell_allowlist / shell_denylist immediately.
func (c *Core) SaveShellPolicy(allowlist, denylist []string) CapabilityPolicy {
	values, err := config.Load(c.DataDir)
	if err != nil {
		out := capabilityPolicyFromValues(c.DataDir, values)
		out.OK = false
		out.Message = "读取 config.toml 失败：" + err.Error()
		return out
	}
	values.ShellAllowlist = trimmedList(allowlist)
	values.ShellDenylist = trimmedList(denylist)
	if err := config.SavePolicy(c.DataDir, values); err != nil {
		out := capabilityPolicyFromValues(c.DataDir, values)
		out.OK = false
		out.Message = "写入 config.toml 失败：" + err.Error()
		return out
	}
	out := c.GetCapabilityPolicy()
	out.Message = "已保存 shell.exec 命令白名单/黑名单；下一次调用立即生效。"
	return out
}

// SaveFsAllowPaths writes fs_allow_paths immediately.
func (c *Core) SaveFsAllowPaths(paths []string) CapabilityPolicy {
	values, err := config.Load(c.DataDir)
	if err != nil {
		out := capabilityPolicyFromValues(c.DataDir, values)
		out.OK = false
		out.Message = "读取 config.toml 失败：" + err.Error()
		return out
	}
	values.FsAllowPaths = trimmedList(paths)
	if err := config.SavePolicy(c.DataDir, values); err != nil {
		out := capabilityPolicyFromValues(c.DataDir, values)
		out.OK = false
		out.Message = "写入 config.toml 失败：" + err.Error()
		return out
	}
	out := c.GetCapabilityPolicy()
	out.Message = "已保存 fs.* 允许路径；下一次调用立即生效。"
	return out
}

// SaveExecPolicy writes exec_timeout_seconds and allow_elevated immediately.
func (c *Core) SaveExecPolicy(timeoutSeconds int, allowElevated bool) CapabilityPolicy {
	if timeoutSeconds < 0 {
		timeoutSeconds = 0
	}
	values, err := config.Load(c.DataDir)
	if err != nil {
		out := capabilityPolicyFromValues(c.DataDir, values)
		out.OK = false
		out.Message = "读取 config.toml 失败：" + err.Error()
		return out
	}
	values.ExecTimeoutSeconds = timeoutSeconds
	values.AllowElevated = allowElevated
	if err := config.SavePolicy(c.DataDir, values); err != nil {
		out := capabilityPolicyFromValues(c.DataDir, values)
		out.OK = false
		out.Message = "写入 config.toml 失败：" + err.Error()
		return out
	}
	out := c.GetCapabilityPolicy()
	out.Message = "已保存执行策略；下一次调用立即生效。"
	return out
}

// ------------------------------------------------------------------ startup

// StartupInfo backs the 启动 page.
type StartupInfo struct {
	OK                    bool   `json:"ok"`
	Supported             bool   `json:"supported"`
	AutostartEnabled      bool   `json:"autostartEnabled"`
	AutostartMatches      bool   `json:"autostartMatches"`
	AutostartCommand      string `json:"autostartCommand"`
	ExpectedCommand       string `json:"expectedCommand"`
	Mechanism             string `json:"mechanism"`
	MechanismLabel        string `json:"mechanismLabel"`
	Detected              string `json:"detected"`
	StartMinimized        bool   `json:"startMinimized"`
	CrashRestart          bool   `json:"crashRestart"`
	CrashRestartSupported bool   `json:"crashRestartSupported"`
	CrashRestartDetail    string `json:"crashRestartDetail"`
	IdlePauseMinutes      int    `json:"idlePauseMinutes"`
	StartupDelaySeconds   int    `json:"startupDelaySeconds"`
	RegistryPath          string `json:"registryPath"`
	NodeExe               string `json:"nodeExe"`
	Message               string `json:"message"`
	SettingsFile          string `json:"settingsFile"`
	AutostartValueName    string `json:"autostartValueName"`
}

// GetStartup reads the platform autostart state and the UI preference file.
// Supported is decided entirely by the platform implementation: Linux probes
// every mechanism it knows about, Windows uses the Run key.
func (c *Core) GetStartup() StartupInfo {
	base, nodeExe, expectedErr := c.autostartCommand()
	info := c.platformAutostartStatus(base)
	if strings.TrimSpace(info.ExpectedCommand) == "" {
		info.ExpectedCommand = base
	}
	info.NodeExe = nodeExe
	info.RegistryPath = `HKCU\` + RegistryRunPath
	info.SettingsFile = config.Path(c.DataDir)
	info.AutostartValueName = AutostartValue
	values, _ := config.Load(c.DataDir)
	info.StartMinimized = values.StartMinimized
	info.CrashRestart = values.CrashRestart
	info.IdlePauseMinutes = config.NormalizeIdlePauseMinutes(values.IdlePauseMinutes)
	info.StartupDelaySeconds = config.NormalizeStartupDelaySeconds(values.StartupDelaySeconds)
	info.CrashRestartSupported, info.CrashRestartDetail = c.crashRestartSupport(info)
	if expectedErr != nil {
		info.Supported = false
		info.Message = expectedErr.Error()
	}
	return info
}

// SetAutostart writes or deletes the platform autostart entry.
func (c *Core) SetAutostart(enabled bool) StartupInfo {
	base, _, err := c.autostartCommand()
	if err != nil {
		info := c.GetStartup()
		info.OK = false
		info.Message = err.Error()
		return info
	}
	info := c.GetStartup()
	if !info.Supported {
		return info
	}
	if err := c.platformSetAutostart(enabled, base); err != nil {
		info.Message = err.Error()
		return info
	}
	info = c.GetStartup()
	if enabled {
		if info.AutostartEnabled && info.AutostartMatches {
			info.OK = true
			msg := "已写入开机自启（" + info.MechanismLabel + "）。"
			if info.Mechanism == "windows-run" {
				msg = "已写入开机自启（HKCU Run\\TalonNode）。"
			}
			if info.Message != "" {
				msg += " " + info.Message
			}
			info.Message = msg
		}
	} else {
		if !info.AutostartEnabled {
			info.OK = true
			info.Message = "已删除开机自启项。"
		}
	}
	if !info.OK && info.Message == "" {
		info.Message = "开机自启设置未生效，请检查系统登录项权限。"
	}
	return info
}

// SetStartMinimized stores start_minimized in config.toml. This is the single
// key behind the "启动后只留托盘" option; no minimize_to_tray key is added.
func (c *Core) SetStartMinimized(enabled bool) StartupInfo {
	values, _ := config.Load(c.DataDir)
	values.StartMinimized = enabled
	if err := config.SaveStartupPolicy(c.DataDir, values); err != nil {
		info := c.GetStartup()
		info.OK = false
		info.Message = "保存设置失败：" + err.Error()
		return info
	}
	info := c.GetStartup()
	info.OK = true
	if enabled {
		info.Message = "已保存：启动后只留托盘，不弹出设置窗口；下次启动生效。"
	} else {
		info.Message = "已保存：启动时正常显示；下次启动生效。"
	}
	return info
}

// SaveStartupPolicy writes crash_restart, idle_pause_minutes and
// startup_delay_seconds immediately. startup_delay_seconds outside 0-300 is
// rejected before config.toml is touched; a negative idle value is stored as 0.
// When autostart is already enabled the platform entry is refreshed so the next
// login uses the new delay/restart policy.
func (c *Core) SaveStartupPolicy(crashRestart bool, idlePauseMinutes, startupDelaySeconds int) StartupInfo {
	if err := config.ValidateStartupDelaySeconds(startupDelaySeconds); err != nil {
		info := c.GetStartup()
		info.OK = false
		info.Message = "保存失败：" + err.Error() + "；配置未修改。"
		return info
	}
	current := c.GetStartup()
	if crashRestart && !current.CrashRestartSupported && !current.CrashRestart {
		current.OK = false
		current.Message = "当前平台不支持自动重启：" + current.CrashRestartDetail
		return current
	}
	values, err := config.Load(c.DataDir)
	if err != nil {
		info := c.GetStartup()
		info.OK = false
		info.Message = "读取 config.toml 失败：" + err.Error()
		return info
	}
	values.CrashRestart = crashRestart
	values.IdlePauseMinutes = config.NormalizeIdlePauseMinutes(idlePauseMinutes)
	values.StartupDelaySeconds = startupDelaySeconds
	if err := config.SaveStartupPolicy(c.DataDir, values); err != nil {
		info := c.GetStartup()
		info.OK = false
		info.Message = "保存失败：" + err.Error()
		return info
	}
	// Refresh an already-enabled autostart entry so delay/restart changes are
	// reflected in the actual Run value / systemd unit, not only in config.
	if base, _, err := c.autostartCommand(); err == nil {
		if refreshed := c.GetStartup(); refreshed.Supported && refreshed.AutostartEnabled {
			_ = c.platformSetAutostart(true, base)
		}
	}
	info := c.GetStartup()
	info.OK = true
	info.Message = "已保存启动策略；下次启动生效。"
	return info
}

func (c *Core) autostartCommand() (string, string, error) {
	abs, err := c.nodeExecutable()
	if err != nil {
		return "", "", err
	}
	cmd := quoteArg(abs) + ` node --data-dir ` + quoteArg(c.DataDir)
	return cmd, abs, nil
}

func quoteArg(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

// ------------------------------------------------------------------ version

// VersionInfo backs the 更新 / 关于 page header.
type VersionInfo struct {
	Current    string `json:"current"`
	Protocol   int    `json:"protocol"`
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	ExePath    string `json:"exePath"`
	DataDir    string `json:"dataDir"`
	GoVersion  string `json:"goVersion"`
	License    string `json:"license"`
	ConfigPath string `json:"configPath"`
	LogDir     string `json:"logDir"`
}

// LicenseNote is shown on the 关于 page until a repository LICENSE file is
// added. Keeping it on the backend leaves the frontend row in place.
const LicenseNote = "未指定（见仓库 LICENSE）"

// GetVersion returns build identity without touching the network.
func (c *Core) GetVersion() VersionInfo {
	exe, _ := os.Executable()
	return VersionInfo{
		Current:    protocol.Version,
		Protocol:   protocol.Protocol,
		OS:         runtime.GOOS,
		Arch:       runtime.GOARCH,
		ExePath:    exe,
		DataDir:    c.DataDir,
		GoVersion:  runtime.Version(),
		License:    LicenseNote,
		ConfigPath: config.Path(c.DataDir),
		LogDir:     filepath.Join(c.DataDir, "logs"),
	}
}

// ------------------------------------------------------------------ logs

// LogInfo backs the 日志 page.
type LogInfo struct {
	File      string   `json:"file"`
	Path      string   `json:"path"`
	Dir       string   `json:"dir"`
	Size      int64    `json:"size"`
	Lines     []string `json:"lines"`
	Truncated bool     `json:"truncated"`
	Message   string   `json:"message"`
}

// GetLogs returns the last 200 lines of the newest file under <data-dir>/logs.
func (c *Core) GetLogs() LogInfo {
	dir := filepath.Join(c.DataDir, "logs")
	info := LogInfo{Dir: dir, Lines: []string{}}
	path, err := c.latestLogPath()
	if err != nil || path == "" {
		if strings.EqualFold(strings.TrimSpace(c.Role), "hub") {
			info.Message = "还没有日志文件（" + dir + "）。启动 Hub 并产生请求后，日志会自动出现在这里；也可以点右上角「打开所在文件夹」查看文件。"
		} else {
			info.Message = "还没有日志文件（" + dir + "）。启动节点并产生一次调用后，日志会出现在这里；也可以点「打开日志目录」查看文件。"
		}
		return info
	}
	st, err := os.Stat(path)
	if err != nil {
		info.Message = "读取日志失败：" + err.Error()
		return info
	}
	lines, truncated, err := tailLines(path, 200)
	if err != nil {
		info.Message = "读取日志失败：" + err.Error()
		return info
	}
	info.File = filepath.Base(path)
	info.Path = path
	info.Size = st.Size()
	info.Lines = lines
	info.Truncated = truncated
	if len(lines) == 0 {
		info.Message = "日志文件是空的。"
	}
	return info
}

func (c *Core) latestLogPath() (string, error) {
	dir := filepath.Join(c.DataDir, "logs")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var best string
	var bestTime time.Time
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".log") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		if best == "" || fi.ModTime().After(bestTime) {
			best = filepath.Join(dir, e.Name())
			bestTime = fi.ModTime()
		}
	}
	return best, nil
}

// tailLines reads at most 512 KiB from the end of path and returns up to n
// complete lines. UTF-8 is repaired so a mid-character cut cannot break the UI.
func tailLines(path string, n int) ([]string, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	const maxTail = 512 << 10
	size := st.Size()
	start := int64(0)
	if size > maxTail {
		start = size - maxTail
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, false, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxTail+1))
	if err != nil {
		return nil, false, err
	}
	truncated := start > 0
	text := strings.ToValidUTF8(string(data), "\uFFFD")
	if start > 0 {
		// Drop the partial first line.
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			text = text[i+1:]
		}
	}
	text = strings.TrimRight(text, "\r\n")
	var lines []string
	if text != "" {
		lines = strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
		truncated = true
	}
	return lines, truncated, nil
}

// ActionResult is a small envelope for file-manager actions.
type ActionResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

// OpenLogFolder opens Explorer with the newest log selected.
func (c *Core) OpenLogFolder() ActionResult {
	path, _ := c.latestLogPath()
	target := filepath.Join(c.DataDir, "logs")
	if path != "" {
		target = path
	}
	if err := platformOpenPath(target, path != ""); err != nil {
		return ActionResult{Message: err.Error()}
	}
	return ActionResult{OK: true, Message: "已打开日志位置。"}
}

// ExportResult is returned by ExportLogs.
type ExportResult struct {
	OK      bool   `json:"ok"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

// ExportLogs copies the newest log file into <data-dir>/exports/. It never
// opens a system file picker: a fixed export directory is predictable and
// cannot block the Wails window.
func (c *Core) ExportLogs() ExportResult {
	src, err := c.latestLogPath()
	if err != nil || src == "" {
		return ExportResult{Message: "还没有可导出的日志文件（" + filepath.Join(c.DataDir, "logs") + "）。"}
	}
	dir := filepath.Join(c.DataDir, "exports")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ExportResult{Message: "创建导出目录失败：" + err.Error()}
	}
	base := "talon-logs-" + time.Now().Format("20060102-150405")
	dst := uniqueFilePath(dir, base, ".log")
	if err := copyFile(src, dst); err != nil {
		_ = os.Remove(dst)
		return ExportResult{Message: "导出日志失败：" + err.Error()}
	}
	return ExportResult{OK: true, Path: dst, Message: "已导出到 " + dst}
}

// ClearLogs backs up the newest log to exports/ and then truncates the original
// in place. The file itself is never deleted: `talon node` keeps the same file
// handle open while it logs.
func (c *Core) ClearLogs() ActionResult {
	src, err := c.latestLogPath()
	if err != nil || src == "" {
		return ActionResult{Message: "还没有可清空的日志文件（" + filepath.Join(c.DataDir, "logs") + "）。"}
	}
	dir := filepath.Join(c.DataDir, "exports")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ActionResult{Message: "创建备份目录失败：" + err.Error()}
	}
	base := "talon-logs-cleared-" + time.Now().Format("20060102-150405")
	backup := uniqueFilePath(dir, base, ".log")
	if err := copyFile(src, backup); err != nil {
		_ = os.Remove(backup)
		return ActionResult{Message: "备份日志失败，未清空：" + err.Error()}
	}
	f, err := os.OpenFile(src, os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return ActionResult{Message: "清空日志失败（备份已保留在 " + backup + "）：" + err.Error()}
	}
	if err := f.Close(); err != nil {
		return ActionResult{Message: "清空日志失败（备份已保留在 " + backup + "）：" + err.Error()}
	}
	return ActionResult{OK: true, Message: "已清空日志；原内容备份到 " + backup}
}

// OpenExportsFolder opens the export directory with the newest export selected.
func (c *Core) OpenExportsFolder() ActionResult {
	dir := filepath.Join(c.DataDir, "exports")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ActionResult{Message: "创建导出目录失败：" + err.Error()}
	}
	path := newestFile(dir, ".log")
	target := dir
	selectFile := false
	if path != "" {
		target = path
		selectFile = true
	}
	if err := platformOpenPath(target, selectFile); err != nil {
		return ActionResult{Message: err.Error()}
	}
	return ActionResult{OK: true, Message: "已打开导出目录。"}
}

// ------------------------------------------------------------------ audit

// GetAuditLog returns the newest node-local audit entries, newest first. The
// page requests at most 200; larger limits are clamped to keep the JSON payload
// bounded.
func (c *Core) GetAuditLog(limit int) []audit.Entry {
	if limit <= 0 {
		limit = 200
	}
	if limit > 200 {
		limit = 200
	}
	entries, err := audit.Recent(c.DataDir, limit)
	if err != nil || entries == nil {
		return []audit.Entry{}
	}
	return entries
}

// ExportAuditCSV writes the retained node-local audit trail to
// <data-dir>/exports/audit-YYYYMMDD-HHMMSS.csv with the documented columns.
func (c *Core) ExportAuditCSV() ExportResult {
	entries, err := audit.Recent(c.DataDir, 0)
	if err != nil {
		return ExportResult{Message: "读取审计记录失败：" + err.Error()}
	}
	if len(entries) == 0 {
		return ExportResult{Message: "还没有可导出的审计记录（" + audit.Dir(c.DataDir) + "）。"}
	}
	dir := filepath.Join(c.DataDir, "exports")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ExportResult{Message: "创建导出目录失败：" + err.Error()}
	}
	base := "audit-" + time.Now().Format("20060102-150405")
	dst := uniqueFilePath(dir, base, ".csv")
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return ExportResult{Message: "创建审计 CSV 失败：" + err.Error()}
	}
	w := csv.NewWriter(f)
	writeErr := w.Write([]string{"时间", "来源", "动作", "耗时(ms)", "结果"})
	if writeErr == nil {
		for _, e := range entries {
			if err := w.Write([]string{
				e.Time.Local().Format("2006-01-02 15:04:05"),
				e.Source,
				e.Action,
				strconv.FormatInt(e.Duration, 10),
				e.Result,
			}); err != nil {
				writeErr = err
				break
			}
		}
	}
	w.Flush()
	if writeErr == nil {
		writeErr = w.Error()
	}
	if closeErr := f.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		_ = os.Remove(dst)
		return ExportResult{Message: "写入审计 CSV 失败：" + writeErr.Error()}
	}
	return ExportResult{OK: true, Path: dst, Message: "已导出到 " + dst}
}

// uniqueFilePath returns dir/base+ext, appending -2, -3… when a file from the
// same second already exists. Tests rely on the first name being exact.
func uniqueFilePath(dir, base, ext string) string {
	candidate := filepath.Join(dir, base+ext)
	if _, err := os.Stat(candidate); err != nil {
		return candidate
	}
	for i := 2; ; i++ {
		candidate = filepath.Join(dir, fmt.Sprintf("%s-%d%s", base, i, ext))
		if _, err := os.Stat(candidate); err != nil {
			return candidate
		}
	}
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// newestFile returns the newest regular file with the given suffix in dir.
func newestFile(dir, suffix string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var best string
	var bestTime time.Time
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), strings.ToLower(suffix)) {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		if best == "" || fi.ModTime().After(bestTime) {
			best = filepath.Join(dir, e.Name())
			bestTime = fi.ModTime()
		}
	}
	return best
}

// OpenDataFolder opens the data directory.
func (c *Core) OpenDataFolder() ActionResult {
	if err := platformOpenPath(c.DataDir, false); err != nil {
		return ActionResult{Message: err.Error()}
	}
	return ActionResult{OK: true, Message: "已打开数据目录。"}
}

// ------------------------------------------------------------------ helpers

// ReadLimit is used by tests and keeps the HTTP decoders bounded.
const ReadLimit = 8 << 20

// FormatBytes is used by the log page.
func FormatBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MB"
	case n >= 1<<10:
		return strconv.FormatFloat(float64(n)/(1<<10), 'f', 1, 64) + " KB"
	default:
		return strconv.FormatInt(n, 10) + " B"
	}
}
