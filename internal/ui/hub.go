package ui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"talon/internal/config"
)

// Hub defaults mirror cmd/talon's flag defaults. They are only used when the
// optional keys are absent from config.toml; the running hub remains the
// authority because command-line flags override the file.
const (
	DefaultHubPort        = 18790
	DefaultFailThreshold  = 5
	DefaultFailWindow     = "5m"
	DefaultLockout        = "15m"
	DefaultTrustedProxies = "127.0.0.1"
)

// Hub is the hub-role backend. It is deliberately separate from Core: Core
// owns local configuration and logs, while Hub owns the loopback management
// API. Both are bound into the same Wails App so one binary serves both roles.
type Hub struct {
	Core *Core

	// HubBaseURL is the loopback management API base. It defaults to
	// http://127.0.0.1:18790 and is built from config.toml's optional port key
	// when one is recorded. Tests may override it directly.
	HubBaseURL string
}

// NewHub creates a hub backend sharing Core's data directory.
func NewHub(core *Core) *Hub {
	h := &Hub{Core: core}
	port := DefaultHubPort
	if core != nil {
		if values, err := config.Load(core.DataDir); err == nil && values.HubPort > 0 {
			port = values.HubPort
		}
	}
	h.HubBaseURL = fmt.Sprintf("http://127.0.0.1:%d", port)
	return h
}

func (h *Hub) dataDir() string {
	if h == nil || h.Core == nil {
		return "."
	}
	return h.Core.DataDir
}

func (h *Hub) baseURL() string {
	if h == nil {
		return DefaultHubAPI
	}
	base := strings.TrimSpace(h.HubBaseURL)
	if base == "" {
		base = DefaultHubAPI
	}
	return strings.TrimRight(base, "/")
}

func (h *Hub) client(timeout time.Duration) *http.Client {
	if h != nil && h.Core != nil && h.Core.HTTP != nil {
		return &http.Client{Transport: h.Core.HTTP.Transport, Timeout: timeout}
	}
	return &http.Client{Timeout: timeout}
}

// HubToken reads node_token from <data-dir>/config.toml. The value is never
// logged and never placed in an error message.
func (h *Hub) HubToken() string {
	if h == nil || h.Core == nil {
		return ""
	}
	values, err := config.Load(h.Core.DataDir)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(values.NodeToken)
}

// ------------------------------------------------------------------ health

func healthAt(client *http.Client, base string) (healthRecord, error) {
	var out healthRecord
	req, err := http.NewRequest(http.MethodGet, strings.TrimRight(base, "/")+"/health", nil)
	if err != nil {
		return out, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return out, friendlyNetworkError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return out, err
	}
	return out, nil
}

// HubOverview powers the hub 概览 page. It never returns an error: a stopped
// hub is a normal state that the window must render without a blank page.
type HubOverview struct {
	Running         bool   `json:"running"`
	StateLabel      string `json:"stateLabel"`
	Detail          string `json:"detail"`
	BaseURL         string `json:"baseUrl"`
	Version         string `json:"version"`
	Protocol        int    `json:"protocol"`
	DataDir         string `json:"dataDir"`
	ConfigPath      string `json:"configPath"`
	TokenConfigured bool   `json:"tokenConfigured"`
	Total           int    `json:"total"`
	Online          int    `json:"online"`
	Pending         int    `json:"pending"`
	Offline         int    `json:"offline"`
	Uptime          string `json:"uptime"`
	UptimeSeconds   int64  `json:"uptimeSeconds"`
	StartedAt       string `json:"startedAt"`
	CheckedAt       string `json:"checkedAt"`
}

// GetHubOverview reads /health (no token) and, when possible, /nodes.
func (h *Hub) GetHubOverview() HubOverview {
	base := h.baseURL()
	out := HubOverview{
		StateLabel: "Hub 未运行",
		BaseURL:    base,
		DataDir:    h.dataDir(),
		ConfigPath: config.Path(h.dataDir()),
		CheckedAt:  time.Now().Format("2006-01-02 15:04:05"),
		Uptime:     "—",
	}
	token := h.HubToken()
	out.TokenConfigured = token != ""

	health, err := healthAt(h.client(4*time.Second), base)
	if err != nil {
		out.Detail = "无法连接 " + base + "：" + friendlyNetworkError(err).Error() + "。请确认 Hub 已启动，再点「启动 Hub」。"
		return out
	}
	out.Running = true
	out.StateLabel = "运行中"
	out.Version = health.Version
	out.Protocol = health.Protocol

	if token == "" {
		out.Detail = "Hub 正在运行，但尚未配置共享令牌，无法读取节点统计。请到「配置」页检查令牌。"
		return out
	}
	nodes, err := h.listNodesRaw(h.client(8*time.Second), token)
	if err != nil {
		out.Detail = "Hub 正在运行，但读取节点统计失败：" + friendlyHubError(err) + "。请稍后重试，或到「日志与审计」页查看原因。"
		return out
	}
	for _, n := range nodes {
		out.Total++
		if n.Online {
			out.Online++
		} else {
			out.Offline++
		}
		if n.Status == "pending" {
			out.Pending++
		}
	}
	if out.StartedAt, out.UptimeSeconds = h.hubStart(); out.UptimeSeconds > 0 {
		out.Uptime = humanDuration(time.Duration(out.UptimeSeconds) * time.Second)
	}
	out.Detail = fmt.Sprintf("Hub 正在监听 %s，共 %d 个节点。", base, out.Total)
	return out
}

// ------------------------------------------------------------------ nodes

type hubNodeRecord struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Platform     string   `json:"platform"`
	Online       bool     `json:"online"`
	Status       string   `json:"status"`
	Approved     bool     `json:"approved"`
	LastSeen     int64    `json:"last_seen"`
	Caps         []string `json:"caps"`
	DisabledCaps []string `json:"disabled_caps"`
	Tags         []string `json:"tags"`
	Builtin      bool     `json:"builtin"`
	Stats        struct {
		Invocations int64 `json:"invocations"`
	} `json:"stats"`
}

// HubNode is one row in the hub 节点 table plus the data needed by the
// expandable detail panel. The management API has no IP field (and must not be
// changed), so only the built-in node has a meaningful local address here.
type HubNode struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Platform      string   `json:"platform"`
	Status        string   `json:"status"`
	StatusLabel   string   `json:"statusLabel"`
	Online        bool     `json:"online"`
	Approved      bool     `json:"approved"`
	Builtin       bool     `json:"builtin"`
	Invocations   int      `json:"invocations"`
	Caps          []string `json:"caps"`
	DisabledCaps  []string `json:"disabledCaps"`
	Tags          []string `json:"tags"`
	CapsCount     int      `json:"capsCount"`
	LastSeen      int64    `json:"lastSeen"`
	LastSeenLabel string   `json:"lastSeenLabel"`
	IP            string   `json:"ip"`
	IPNote        string   `json:"ipNote"`
	CanApprove    bool     `json:"canApprove"`
	CanReject     bool     `json:"canReject"`
	CanRemove     bool     `json:"canRemove"`
	RemoveHint    string   `json:"removeHint"`
}

// HubNodeList is the envelope returned to the frontend. When the hub is down it
// has Running=false and an empty Nodes slice, which the 节点 page renders as an
// empty state rather than an error.
type HubNodeList struct {
	Running bool      `json:"running"`
	Nodes   []HubNode `json:"nodes"`
	Message string    `json:"message"`
	BaseURL string    `json:"baseUrl"`
	Total   int       `json:"total"`
	Online  int       `json:"online"`
	Pending int       `json:"pending"`
	Offline int       `json:"offline"`
}

// ListNodes fetches GET /nodes with the hub token and decorates each row.
func (h *Hub) ListNodes() HubNodeList {
	out := HubNodeList{Nodes: []HubNode{}, BaseURL: h.baseURL()}
	health, err := healthAt(h.client(4*time.Second), out.BaseURL)
	if err != nil {
		out.Message = "Hub 未运行（" + out.BaseURL + "）。启动 Hub 后这里会显示节点。"
		return out
	}
	_ = health
	out.Running = true
	token := h.HubToken()
	if token == "" {
		out.Message = "Hub 正在运行，但尚未配置共享令牌，无法读取节点列表。请到「配置」页检查令牌。"
		return out
	}
	records, err := h.listNodesRaw(h.client(8*time.Second), token)
	if err != nil {
		out.Message = "读取节点失败：" + friendlyHubError(err)
		return out
	}
	out.Nodes = make([]HubNode, 0, len(records))
	for _, rec := range records {
		n := decorateHubNode(rec)
		out.Nodes = append(out.Nodes, n)
		out.Total++
		if n.Online {
			out.Online++
		} else {
			out.Offline++
		}
		if rec.Status == "pending" {
			out.Pending++
		}
	}
	if len(out.Nodes) == 0 {
		out.Message = "Hub 上还没有节点。启动 talon node 后会自动登记。"
	}
	return out
}

func decorateHubNode(rec hubNodeRecord) HubNode {
	n := HubNode{
		ID:           rec.ID,
		Name:         rec.Name,
		Platform:     rec.Platform,
		Status:       rec.Status,
		Online:       rec.Online,
		Approved:     rec.Approved,
		Builtin:      rec.Builtin || rec.ID == "local",
		Invocations:  int(rec.Stats.Invocations),
		Caps:         cloneStrings(rec.Caps),
		DisabledCaps: cloneStrings(rec.DisabledCaps),
		Tags:         cloneStrings(rec.Tags),
		CapsCount:    len(rec.Caps),
		LastSeen:     rec.LastSeen,
		CanRemove:    !(rec.Builtin || rec.ID == "local"),
	}
	if n.Name == "" {
		n.Name = rec.ID
	}
	if n.Platform == "" {
		n.Platform = "—"
	}
	if rec.LastSeen > 0 {
		n.LastSeenLabel = time.Unix(rec.LastSeen, 0).Format("2006-01-02 15:04:05")
	} else {
		n.LastSeenLabel = "—"
	}
	switch rec.Status {
	case "pending":
		n.StatusLabel = "待批准"
	case "rejected":
		n.StatusLabel = "已拒绝"
	case "approved":
		if rec.Online {
			n.StatusLabel = "在线"
		} else {
			n.StatusLabel = "离线"
		}
	default:
		if rec.Online {
			n.StatusLabel = "在线"
		} else {
			n.StatusLabel = "离线"
		}
	}
	if n.Builtin {
		n.IP = "127.0.0.1"
		n.IPNote = "内置节点（本机）"
		n.CanApprove = false
		n.CanReject = false
		n.RemoveHint = "内置节点不能移除"
	} else {
		n.IP = "—"
		n.IPNote = "管理 API 不暴露远端节点 IP"
		n.CanApprove = rec.Status != "approved"
		n.CanReject = rec.Status != "rejected"
	}
	return n
}

func (h *Hub) listNodesRaw(client *http.Client, token string) ([]hubNodeRecord, error) {
	data, status, err := h.apiRequest(client, http.MethodGet, "/nodes", nil, token)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, decodeHubAPIError(status, data)
	}
	var nodes []hubNodeRecord
	if err := json.Unmarshal(data, &nodes); err != nil {
		return nil, fmt.Errorf("节点列表不是合法 JSON：%v", err)
	}
	return nodes, nil
}

// ------------------------------------------------------------------ actions

// HubActionResult is returned by approve / reject / remove.
type HubActionResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	ID      string `json:"id"`
}

// ApproveNode calls POST /nodes/{id}/approve.
func (h *Hub) ApproveNode(id string) HubActionResult {
	return h.nodeAction(id, "approve")
}

// RejectNode calls POST /nodes/{id}/reject.
func (h *Hub) RejectNode(id string) HubActionResult {
	return h.nodeAction(id, "reject")
}

func (h *Hub) nodeAction(id, action string) HubActionResult {
	id = strings.TrimSpace(id)
	if id == "" {
		return HubActionResult{Message: "节点 ID 为空。"}
	}
	if h.HubToken() == "" {
		return HubActionResult{Message: "尚未配置共享令牌，无法调用管理 API。请到「配置」页检查令牌。", ID: id}
	}
	path := "/nodes/" + url.PathEscape(id) + "/" + action
	data, status, err := h.apiRequest(h.client(15*time.Second), http.MethodPost, path, nil, h.HubToken())
	if err != nil {
		return HubActionResult{Message: friendlyHubError(err), ID: id}
	}
	if status < 200 || status >= 300 {
		return HubActionResult{Message: friendlyHubError(decodeHubAPIError(status, data)), ID: id}
	}
	verb := "已批准"
	if action == "reject" {
		verb = "已拒绝"
	}
	return HubActionResult{OK: true, Message: verb + "节点 " + id + "。", ID: id}
}

// RemoveNode calls DELETE /nodes/{id}. The built-in local node is refused
// locally as well as by the hub so the UI can explain why.
func (h *Hub) RemoveNode(id string) HubActionResult {
	id = strings.TrimSpace(id)
	if id == "" {
		return HubActionResult{Message: "节点 ID 为空。"}
	}
	if id == "local" {
		return HubActionResult{Message: "内置节点不能移除。", ID: id}
	}
	if h.HubToken() == "" {
		return HubActionResult{Message: "尚未配置共享令牌，无法调用管理 API。请到「配置」页检查令牌。", ID: id}
	}
	path := "/nodes/" + url.PathEscape(id)
	data, status, err := h.apiRequest(h.client(15*time.Second), http.MethodDelete, path, nil, h.HubToken())
	if err != nil {
		return HubActionResult{Message: friendlyHubError(err), ID: id}
	}
	if status < 200 || status >= 300 {
		return HubActionResult{Message: friendlyHubError(decodeHubAPIError(status, data)), ID: id}
	}
	return HubActionResult{OK: true, Message: "已移除节点 " + id + "。若该节点仍在运行，它会自动重连并以「待批准」出现。", ID: id}
}

// TokenResetResult carries the new token exactly once. The frontend reveals it
// in a modal and clears the DOM node when the modal closes.
type TokenResetResult struct {
	OK      bool   `json:"ok"`
	Token   string `json:"token"`
	Message string `json:"message"`
}

// ResetToken calls POST /admin/token/reset with the current token.
func (h *Hub) ResetToken() TokenResetResult {
	current := h.HubToken()
	if current == "" {
		return TokenResetResult{Message: "尚未配置共享令牌，无法重置。"}
	}
	data, status, err := h.apiRequest(h.client(15*time.Second), http.MethodPost, "/admin/token/reset", nil, current)
	if err != nil {
		return TokenResetResult{Message: friendlyHubError(err)}
	}
	if status < 200 || status >= 300 {
		return TokenResetResult{Message: friendlyHubError(decodeHubAPIError(status, data))}
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(data, &body); err != nil || strings.TrimSpace(body.Token) == "" {
		return TokenResetResult{Message: "重置接口没有返回新令牌。"}
	}
	token := strings.TrimSpace(body.Token)
	return TokenResetResult{
		OK:      true,
		Token:   token,
		Message: "共享令牌已重置。使用共享令牌的节点需配置新令牌；已配对节点会用自己的专属令牌自动重连。所有在线连接会被短暂断开。",
	}
}

// ------------------------------------------------------------------ config

// HubConfig is the read-only 配置 page view. Token is plaintext over the Wails
// binding and is masked by the frontend until the operator presses 显示.
type HubConfig struct {
	Port            int      `json:"port"`
	BaseURL         string   `json:"baseUrl"`
	Token           string   `json:"token"`
	TokenMask       string   `json:"tokenMask"`
	TokenConfigured bool     `json:"tokenConfigured"`
	FailThreshold   int      `json:"failThreshold"`
	FailWindow      string   `json:"failWindow"`
	Lockout         string   `json:"lockout"`
	TrustedProxies  []string `json:"trustedProxies"`
	PublicURL       string   `json:"publicUrl"`
	ConfigPath      string   `json:"configPath"`
	Running         bool     `json:"running"`
	StateLabel      string   `json:"stateLabel"`
	Message         string   `json:"message"`
	Source          string   `json:"source"`
	// LastSavedAt is the config.toml mtime formatted for display. It is empty
	// when the file does not exist so the UI can show "从未保存".
	LastSavedAt string `json:"last_saved_at"`
}

// GetHubConfig reads optional hub keys from config.toml and falls back to the
// documented `talon hub` defaults. It also reports whether /health answers.
func (h *Hub) GetHubConfig() HubConfig {
	out := HubConfig{
		Port:           DefaultHubPort,
		BaseURL:        h.baseURL(),
		ConfigPath:     config.Path(h.dataDir()),
		FailThreshold:  DefaultFailThreshold,
		FailWindow:     DefaultFailWindow,
		Lockout:        DefaultLockout,
		TrustedProxies: []string{DefaultTrustedProxies},
		Source:         "默认值（config.toml 未记录 Hub 参数）",
	}
	values, err := config.Load(h.dataDir())
	if err != nil {
		out.Message = "读取 config.toml 失败：" + err.Error()
	} else {
		out.Token = strings.TrimSpace(values.NodeToken)
		out.TokenMask = hubTokenMask(out.Token)
		out.TokenConfigured = out.Token != ""
		out.PublicURL = strings.TrimSpace(values.PublicURL)
		if values.HubPort > 0 {
			out.Port = values.HubPort
		}
		if values.FailThreshold > 0 {
			out.FailThreshold = values.FailThreshold
		}
		if values.FailWindow != "" {
			out.FailWindow = values.FailWindow
		}
		if values.Lockout != "" {
			out.Lockout = values.Lockout
		}
		if len(values.TrustedProxies) > 0 {
			out.TrustedProxies = cloneStrings(values.TrustedProxies)
		}
		if values.HubPort > 0 || values.FailThreshold > 0 || values.FailWindow != "" ||
			values.Lockout != "" || len(values.TrustedProxies) > 0 {
			out.Source = "config.toml（命令行参数可能覆盖）"
		}
	}
	if st, err := os.Stat(out.ConfigPath); err == nil {
		out.LastSavedAt = st.ModTime().Format("2006-01-02 15:04:05")
	}
	if _, err := healthAt(h.client(3*time.Second), out.BaseURL); err == nil {
		out.Running = true
		out.StateLabel = "运行中"
	} else {
		out.StateLabel = "Hub 未运行"
	}
	return out
}

// SaveHubConfig persists the hub section through Core's implementation. The
// Hub-role window binds this method; Core owns the file semantics.
func (h *Hub) SaveHubConfig(cfg HubConfig) SaveResult {
	if h == nil || h.Core == nil {
		return SaveResult{Message: "Hub 未绑定数据目录，无法保存配置。"}
	}
	return h.Core.SaveHubConfig(cfg)
}

// ------------------------------------------------------------------ start

// StartHubResult is returned by the 启动 Hub button.
type StartHubResult struct {
	OK        bool   `json:"ok"`
	Running   bool   `json:"running"`
	Message   string `json:"message"`
	BaseURL   string `json:"baseUrl"`
	ElapsedMS int64  `json:"elapsedMs"`
}

// StartHub launches `talon.exe hub --data-dir <dir>` and polls /health for up
// to 15 seconds. It never starts a second hub when one already answers.
func (h *Hub) StartHub() StartHubResult {
	base := h.baseURL()
	out := StartHubResult{BaseURL: base}
	if _, err := healthAt(h.client(1500*time.Millisecond), base); err == nil {
		out.OK = true
		out.Running = true
		out.Message = "Hub 已在运行。"
		return out
	}
	exe, err := h.talonExe()
	if err != nil {
		out.Message = err.Error()
		return out
	}
	args := []string{"hub", "--data-dir", h.dataDir()}
	if values, err := config.Load(h.dataDir()); err == nil && values.HubPort > 0 {
		args = append(args, "--port", strconv.Itoa(values.HubPort))
	}
	cmd := exec.Command(exe, args...)
	configureHubSpawn(cmd)
	start := time.Now()
	if err := cmd.Start(); err != nil {
		out.Message = "无法启动 Hub：" + err.Error()
		return out
	}
	// 收尸：UI 窗口关掉前 hub 若被停掉，不 wait 就会留僵尸。
	go func() { _ = cmd.Wait() }()

	deadline := time.Now().Add(15 * time.Second)
	client := h.client(900 * time.Millisecond)
	for time.Now().Before(deadline) {
		time.Sleep(300 * time.Millisecond)
		if _, err := healthAt(client, base); err == nil {
			out.OK = true
			out.Running = true
			out.ElapsedMS = time.Since(start).Milliseconds()
			out.Message = fmt.Sprintf("Hub 已启动（%s，用时 %d ms）。", base, out.ElapsedMS)
			return out
		}
	}
	out.ElapsedMS = time.Since(start).Milliseconds()
	out.Message = "已尝试启动 Hub，但 15 秒内健康检查没有响应。请打开日志查看原因。"
	return out
}

func (h *Hub) talonExe() (string, error) {
	candidates := []string{}
	if h.Core != nil && strings.TrimSpace(h.Core.NodeExe) != "" {
		candidates = append(candidates, h.Core.NodeExe)
	}
	if self, err := os.Executable(); err == nil {
		dir := filepath.Dir(self)
		candidates = append(candidates,
			filepath.Join(dir, "talon.exe"),
			filepath.Join(dir, "..", "..", "..", "talon.exe"),
		)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, "talon.exe"))
	}
	for _, c := range candidates {
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		st, err := os.Stat(abs)
		if err != nil || st.IsDir() {
			continue
		}
		if strings.EqualFold(filepath.Base(abs), "talon-ui.exe") {
			continue
		}
		return abs, nil
	}
	return "", fmt.Errorf("找不到当前程序文件（talon.exe / talon），无法启动 Hub；请用 --node-exe 指定程序路径。")
}

// ------------------------------------------------------------------ uptime

// hubStart finds the most recent hub listening line in <data-dir>/logs. The
// management API does not expose uptime, and adding a field would break the
// fixed API contract. The log line is local, truthful and written by `talon hub`
// on every start.
func (h *Hub) hubStart() (string, int64) {
	dir := filepath.Join(h.dataDir(), "logs")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", 0
	}
	type logFile struct {
		path string
		mod  time.Time
	}
	var files []logFile
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".log") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, logFile{path: filepath.Join(dir, e.Name()), mod: fi.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	if len(files) > 8 {
		files = files[:8]
	}
	for _, f := range files {
		if ts, ok := hubStartInLog(f.path); ok {
			if ts.After(time.Now().Add(2 * time.Second)) {
				return "", 0
			}
			secs := int64(time.Since(ts) / time.Second)
			if secs < 0 {
				secs = 0
			}
			return ts.Format("2006-01-02 15:04:05"), secs
		}
	}
	return "", 0
}

func hubStartInLog(path string) (time.Time, bool) {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return time.Time{}, false
	}
	// The line sits near the start of a run. A long-running hub may have many
	// MiB after it, so read the head; also read the tail for restarts that are
	// logged later in the same file. The newest matching timestamp wins.
	const headMax = 256 << 10
	const tailMax = 512 << 10
	var chunks [][]byte
	head := make([]byte, headMax)
	n, _ := io.ReadFull(f, head)
	chunks = append(chunks, head[:n])
	if st.Size() > headMax {
		start := st.Size() - tailMax
		if start < headMax {
			start = headMax
		}
		if _, err := f.Seek(start, io.SeekStart); err == nil {
			tail := make([]byte, st.Size()-start)
			n, _ = io.ReadFull(f, tail)
			chunks = append(chunks, tail[:n])
		}
	}
	var best time.Time
	for _, data := range chunks {
		text := strings.ToValidUTF8(string(data), "\uFFFD")
		lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
		for _, line := range lines {
			if !strings.Contains(line, "talon hub: listening on http://127.0.0.1:") {
				continue
			}
			if len(line) < 19 {
				continue
			}
			ts, err := time.ParseInLocation("2006/01/02 15:04:05", line[:19], time.Local)
			if err != nil {
				continue
			}
			if ts.After(best) {
				best = ts
			}
		}
	}
	return best, !best.IsZero()
}

func humanDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	d = d.Round(time.Second)
	days := int(d / (24 * time.Hour))
	d -= time.Duration(days) * 24 * time.Hour
	hours := int(d / time.Hour)
	d -= time.Duration(hours) * time.Hour
	mins := int(d / time.Minute)
	secs := int((d - time.Duration(mins)*time.Minute) / time.Second)
	switch {
	case days > 0:
		return fmt.Sprintf("%d 天 %02d:%02d:%02d", days, hours, mins, secs)
	case hours > 0:
		return fmt.Sprintf("%d 小时 %02d 分 %02d 秒", hours, mins, secs)
	case mins > 0:
		return fmt.Sprintf("%d 分 %02d 秒", mins, secs)
	default:
		return fmt.Sprintf("%d 秒", secs)
	}
}

// ------------------------------------------------------------------ http

type hubAPIError struct {
	status  int
	code    string
	message string
}

func (e *hubAPIError) Error() string {
	if e.code != "" && e.message != "" {
		return e.code + ": " + e.message
	}
	if e.message != "" {
		return e.message
	}
	return fmt.Sprintf("HTTP %d", e.status)
}

func decodeHubAPIError(status int, data []byte) error {
	var body struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(data, &body)
	return &hubAPIError{status: status, code: body.Code, message: body.Message}
}

func friendlyHubError(err error) string {
	if err == nil {
		return ""
	}
	var apiErr *hubAPIError
	if ok := asHubAPIError(err, &apiErr); ok {
		switch apiErr.status {
		case http.StatusBadRequest:
			if apiErr.message != "" {
				return apiErr.message
			}
			return "请求参数不正确。"
		case http.StatusUnauthorized, http.StatusForbidden:
			if apiErr.code == "DENIED" {
				return "内置节点不能移除。"
			}
			return "管理 API 拒绝了令牌（HTTP " + strconv.Itoa(apiErr.status) +
				"）。令牌可能已在别处重置，请到「配置」页查看当前令牌。"
		case http.StatusNotFound:
			return "节点不存在（可能已被移除）。"
		}
		if apiErr.message != "" {
			return fmt.Sprintf("Hub 返回 HTTP %d：%s", apiErr.status, apiErr.message)
		}
		return "Hub 返回 HTTP " + strconv.Itoa(apiErr.status) + "。"
	}
	return friendlyNetworkError(err).Error()
}

// asHubAPIError avoids importing errors just for one type assertion; it keeps
// the error mapping in one place.
func asHubAPIError(err error, target **hubAPIError) bool {
	for err != nil {
		if e, ok := err.(*hubAPIError); ok {
			*target = e
			return true
		}
		type unwrapper interface{ Unwrap() error }
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// apiRequest performs one management API request. It always attaches the
// bearer token except for the token reset call, which is also authenticated.
func (h *Hub) apiRequest(client *http.Client, method, path string, body any, token string) ([]byte, int, error) {
	base := h.baseURL()
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequest(method, base+path, reader)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, friendlyNetworkError(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return data, resp.StatusCode, nil
}

// SaveHubConfig is the implementation behind Hub.SaveHubConfig. The Hub type
// keeps the public surface; this half lives on Core because it owns DataDir.
//
// SaveHubConfig writes the editable hub keys. The port is read-only by
// design: changing it requires `--port` plus a hub restart. node_token and all
// node-side keys are preserved by config.SaveHubSettings.
func (c *Core) SaveHubConfig(cfg HubConfig) SaveResult {
	res := SaveResult{ConfigPath: config.Path(c.DataDir)}
	existing, err := config.Load(c.DataDir)
	if err != nil {
		res.Message = "读取 config.toml 失败：" + err.Error()
		return res
	}
	currentPort := existing.HubPort
	if currentPort <= 0 {
		currentPort = DefaultHubPort
	}
	if cfg.Port != currentPort {
		res.Message = fmt.Sprintf(
			"端口是只读的（当前 %d，提交 %d）。要改端口请编辑 config.toml 的 port 项（启动参数 --port 会覆盖它）后重启 Hub，界面只做展示。",
			currentPort, cfg.Port)
		return res
	}

	// Zero/empty threshold fields mean "keep the current value". Passing them
	// through untouched lets SaveHubSettings skip the line entirely, which also
	// preserves an operator's inline comment. PublicURL is the exception: an
	// empty string clears the key. TrustedProxies nil means "keep", while a
	// non-nil empty slice clears the allow-list.
	var proxies []string
	if cfg.TrustedProxies != nil {
		proxies = make([]string, 0, len(cfg.TrustedProxies))
		for _, proxy := range cfg.TrustedProxies {
			if proxy = strings.TrimSpace(proxy); proxy != "" {
				proxies = append(proxies, proxy)
			}
		}
	}

	if err := config.SaveHubSettings(c.DataDir, config.Values{
		// Pass the existing port, never cfg.Port: the line must not move.
		HubPort:        existing.HubPort,
		FailThreshold:  cfg.FailThreshold,
		FailWindow:     strings.TrimSpace(cfg.FailWindow),
		Lockout:        strings.TrimSpace(cfg.Lockout),
		TrustedProxies: proxies,
		PublicURL:      strings.TrimSpace(cfg.PublicURL),
	}); err != nil {
		res.Message = "写入 config.toml 失败：" + err.Error()
		return res
	}
	res.OK = true
	res.Message = "已保存到 config.toml；防护阈值、失败窗口、封禁时长等防护参数需重启 Hub 生效。"
	return res
}

// hubTokenMask is maskToken plus a guard for malformed/short values: maskToken
// intentionally leaves values <=10 characters untouched (node tests rely on
// that), but the hub config page must never receive a complete token.
func hubTokenMask(token string) string {
	token = strings.TrimSpace(token)
	if token == "" {
		return ""
	}
	masked := maskToken(token)
	if masked != token {
		return masked
	}
	if len(token) <= 1 {
		return "…"
	}
	return token[:1] + "…"
}

func cloneStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	return append([]string{}, in...)
}

// ------------------------------------------------------------------ audit

// HubAuditEntry is one row of GET /audit. The hub returns entries newest
// first, so the UI renders them in the order received. TimeLabel is derived
// from TS in local time because the management API only carries Unix seconds.
type HubAuditEntry struct {
	TS           int64  `json:"ts"`
	TimeLabel    string `json:"timeLabel"`
	Session      string `json:"session"`
	Host         string `json:"host"`
	Action       string `json:"action"`
	ParamsDigest string `json:"paramsDigest"`
	DurationMS   int64  `json:"durationMs"`
	ExitCode     int    `json:"exitCode"`
}

// HubAuditList is the envelope for the 审计日志 tab. A stopped hub is a normal
// state: Running=false with a human-readable Message and no error return.
type HubAuditList struct {
	Running bool            `json:"running"`
	Entries []HubAuditEntry `json:"entries"`
	Message string          `json:"message"`
	Limit   int             `json:"limit"`
	Host    string          `json:"host"`
	Action  string          `json:"action"`
}

type hubAuditRecord struct {
	TS           int64  `json:"ts"`
	Session      string `json:"session"`
	Host         string `json:"host"`
	Action       string `json:"action"`
	ParamsDigest string `json:"params_digest"`
	DurationMS   int64  `json:"duration_ms"`
	ExitCode     int    `json:"exit_code"`
}

// GetAudit fetches GET /audit with an optional host/action filter. The default
// limit is 100; the hub itself caps the value at 1000, so this method never
// inflates a caller-supplied limit.
func (h *Hub) GetAudit(limit int, host, action string) HubAuditList {
	if limit <= 0 {
		limit = 100
	}
	host = strings.TrimSpace(host)
	action = strings.TrimSpace(action)
	out := HubAuditList{
		Running: true,
		Entries: []HubAuditEntry{},
		Limit:   limit,
		Host:    host,
		Action:  action,
	}
	token := h.HubToken()
	if token == "" {
		out.Running = false
		out.Message = "Hub 未运行或缺少令牌，请到「概览」启动 Hub，或到「配置」检查令牌。"
		return out
	}

	query := url.Values{}
	query.Set("limit", strconv.Itoa(limit))
	if host != "" {
		query.Set("host", host)
	}
	if action != "" {
		query.Set("action", action)
	}
	data, status, err := h.apiRequest(h.client(10*time.Second), http.MethodGet, "/audit?"+query.Encode(), nil, token)
	if err != nil {
		out.Running = false
		out.Message = "无法连接 Hub（" + h.baseURL() + "）。请到「概览」启动 Hub，或到「配置」检查令牌。"
		return out
	}
	if status < 200 || status >= 300 {
		out.Running = false
		out.Message = "读取审计日志失败：" + friendlyHubError(decodeHubAPIError(status, data))
		return out
	}

	var records []hubAuditRecord
	if err := json.Unmarshal(data, &records); err != nil {
		out.Running = false
		out.Message = "读取审计日志失败：返回内容格式不正确。请重试一次；仍失败请查看 Hub 日志。"
		return out
	}
	for _, rec := range records {
		out.Entries = append(out.Entries, HubAuditEntry{
			TS:           rec.TS,
			TimeLabel:    time.Unix(rec.TS, 0).Format("2006-01-02 15:04:05"),
			Session:      rec.Session,
			Host:         rec.Host,
			Action:       rec.Action,
			ParamsDigest: rec.ParamsDigest,
			DurationMS:   rec.DurationMS,
			ExitCode:     rec.ExitCode,
		})
	}
	return out
}

// PatchNodeTags calls PATCH /nodes/{id} with only a tags field. The body always
// carries "tags", including an empty array, so the hub clears the list instead
// of treating the request as a no-op. name and disabled_caps are never sent.
func (h *Hub) PatchNodeTags(id string, tags []string) HubActionResult {
	id = strings.TrimSpace(id)
	if id == "" {
		return HubActionResult{Message: "节点 ID 为空。"}
	}
	token := h.HubToken()
	if token == "" {
		return HubActionResult{Message: "尚未配置共享令牌，无法调用管理 API。请到「配置」页检查令牌。", ID: id}
	}
	if tags == nil {
		tags = []string{}
	}
	payload := struct {
		Tags []string `json:"tags"`
	}{Tags: tags}

	path := "/nodes/" + url.PathEscape(id)
	data, status, err := h.apiRequest(h.client(15*time.Second), http.MethodPatch, path, payload, token)
	if err != nil {
		return HubActionResult{Message: friendlyHubError(err), ID: id}
	}
	if status < 200 || status >= 300 {
		apiErr := decodeHubAPIError(status, data)
		msg := friendlyHubError(apiErr)
		// friendlyHubError intentionally replaces 403/404 with a short hint.
		// The tag editor still shows the hub's own message so the operator can
		// tell NODE_OFFLINE from a token problem.
		detail := strings.TrimSpace(apiErr.Error())
		if e, ok := apiErr.(*hubAPIError); ok {
			if raw := strings.TrimSpace(e.message); raw != "" {
				if strings.Contains(msg, raw) {
					detail = ""
				} else {
					detail = raw
				}
			}
		}
		if detail != "" && !strings.Contains(msg, detail) {
			if msg == "" {
				msg = detail
			} else {
				msg = strings.TrimSuffix(msg, "。") + "（" + detail + "）。"
			}
		}
		return HubActionResult{Message: msg, ID: id}
	}
	return HubActionResult{OK: true, Message: "已更新节点 " + id + " 的标签。", ID: id}
}
