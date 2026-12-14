// Package config reads and writes Talon's small TOML configuration file and
// generates hub node tokens. It deliberately implements only the tiny subset of
// TOML that Talon writes itself: `key = "string"` lines.
package config

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// ProtectedCapSysInfo can never be disabled: it is the diagnostic capability
// operators need when everything else is turned off.
const ProtectedCapSysInfo = "sys.info"

// Values is the union of the keys Talon understands. Hub files always use
// NodeToken; node files use Hub, Token and Name. PairCode is a transient
// one-time credential written by the UI's pairing flow and removed again once
// the node has persisted its dedicated token. The remaining hub fields are
// optional: `talon hub` does not write them today, but the UI reads them when
// an operator records them by hand (and otherwise shows the documented
// defaults).
type Values struct {
	NodeToken string
	Hub       string
	Token     string
	Name      string
	// NodeID is the node's persistent identity (`node_id`). It is generated on
	// the node's first start and preserved across UI/config rewrites.
	NodeID         string
	PairCode       string
	StartMinimized bool

	// Startup policy keys. start_minimized is the single config key for the
	// "minimize to tray" option; there is deliberately no minimize_to_tray key.
	//   CrashRestart: false by default (set by SaveStartupPolicy).
	//   IdlePauseMinutes: 0 or negative disables the idle pause.
	//   StartupDelaySeconds: 0-300; out-of-range saves are rejected.
	CrashRestart        bool `toml:"crash_restart"`
	IdlePauseMinutes    int  `toml:"idle_pause_minutes"`
	StartupDelaySeconds int  `toml:"startup_delay_seconds"`

	// Update options. AutoCheckUpdate defaults to true when the key is absent.
	// UpdateChannel is "stable" (version.json) or "beta" (version-beta.json).
	AutoCheckUpdate bool   `toml:"auto_check_update"`
	UpdateChannel   string `toml:"update_channel"`

	// BrowserExecutable is the optional `browser_executable` setting. An empty
	// value means "auto-detect". A non-empty value is authoritative: if the
	// file disappears later, launch fails instead of silently falling back.
	BrowserExecutable string
	// BrowserProfileDir is the optional `browser_profile_dir` setting. An empty
	// value keeps the automatic candidate list; a non-empty value is
	// authoritative and must be writable, otherwise launch fails instead of
	// silently falling back.
	BrowserProfileDir string
	// BrowserRuntime is the optional `browser_runtime` setting: "" means
	// auto-detect, otherwise "chromium" or "playwright".
	BrowserRuntime string
	// BrowserSandbox is the optional `browser_sandbox` setting. false (the
	// zero value and documented default) makes launch pass --no-sandbox; true
	// keeps Chromium's own sandbox for deployments that require isolation.
	BrowserSandbox bool
	// BrowserProxy is the optional `browser_proxy` setting: the proxy URL used
	// only by browser.ensure downloads. An empty value means "not configured",
	// so ensure falls back to HTTPS_PROXY and then HTTP_PROXY. A non-empty value
	// is authoritative and is used even when those environment variables are
	// set, because a process started by a scheduled task usually has neither.
	BrowserProxy string

	// Optional hub settings. Zero values mean "not recorded in config.toml".
	HubPort        int
	FailThreshold  int
	FailWindow     string
	Lockout        string
	TrustedProxies []string
	PublicURL      string

	// DashboardURL is an optional external dashboard address shown in the hub
	// tray menu. Only http(s) URLs are actionable; an unset value hides the menu
	// item rather than inventing one.
	DashboardURL string

	// CUADriverPath is the optional `cua.driver_path` setting. It points at a
	// cua-driver executable and is the second probe source after an explicit
	// --cua-driver flag.
	CUADriverPath string

	// UpdateMirror is the optional `update_mirror` setting: "github" (the
	// default) or "atomgit". Unknown values are not an error; callers use
	// NormalizeUpdateMirror and `talon doctor` explains the fallback.
	UpdateMirror string

	// Tags is the optional node-local `tags` list reported in the hello frame
	// and mirrored into the Hub's NodeRecord.Tags. At most 8 tags, each at
	// most 24 characters.
	Tags []string `toml:"tags"`

	// Connection options for the node's WebSocket dialer. See
	// node_connection.go for validation and defaults.
	//   HubProxy: "" direct, "system" HTTPS_PROXY/HTTP_PROXY, or an
	//             http:// / socks5:// URL.
	//   TLSMode:  strict (default) / insecure / pin.
	//   TLSPin:   sha256:AB:CD:... (required when TLSMode is pin).
	//   AutoReconnect: default true (a missing key loads as true).
	HubProxy      string `toml:"hub_proxy"`
	TLSMode       string `toml:"tls_mode"`
	TLSPin        string `toml:"tls_pin"`
	AutoReconnect bool   `toml:"auto_reconnect"`

	// DisabledCaps is the local capability deny-list, e.g.
	// ["computer.act", "shell.exec"]. Sys.info is always ignored here: the
	// diagnostic capability can never be disabled.
	DisabledCaps []string `toml:"disabled_caps"`
	// ShellAllowlist / ShellDenylist restrict shell.exec commands by prefix.
	// Both empty means unrestricted; when both are set the denylist wins.
	ShellAllowlist []string `toml:"shell_allowlist"`
	ShellDenylist  []string `toml:"shell_denylist"`
	// FsAllowPaths restricts fs.read/fs.write/fs.list to these path prefixes.
	// Empty means unrestricted.
	FsAllowPaths []string `toml:"fs_allow_paths"`
	// ExecTimeoutSeconds caps one shell.exec invocation; 0 uses the default.
	ExecTimeoutSeconds int `toml:"exec_timeout_seconds"`
	// AllowElevated permits shell.exec in an elevated context (default false).
	AllowElevated bool `toml:"allow_elevated"`
}

// Path returns <data-dir>/config.toml.
func Path(dataDir string) string {
	return filepath.Join(dataDir, "config.toml")
}

// Load reads <data-dir>/config.toml. A missing file returns an empty Values and
// a nil error: callers regenerate or fall back to defaults.
func Load(dataDir string) (Values, error) {
	var v Values
	data, err := os.ReadFile(Path(dataDir))
	if err != nil {
		if os.IsNotExist(err) {
			v.AutoReconnect = true
			v.TLSMode = TLSModeStrict
			v.Tags = []string{}
			v.AutoCheckUpdate = true
			v.UpdateChannel = UpdateChannelStable
			return v, nil
		}
		return v, err
	}
	// Notepad and several Windows editors save UTF-8 with a BOM. Without this
	// trim the first key (usually `hub`) never matches and a hand-written
	// config looks empty while the node waits for configuration.
	content := strings.TrimPrefix(string(data), "\ufeff")
	// auto_reconnect defaults to true; only an explicit `false` disables it.
	autoReconnect := true
	// auto_check_update defaults to true as well.
	autoCheckUpdate := true
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, raw, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val := parseValue(raw)
		switch key {
		case "node_token":
			v.NodeToken = val
		case "hub":
			v.Hub = val
		case "token":
			v.Token = val
		case "name":
			v.Name = val
		case "tags":
			v.Tags = CleanTags(parseList(raw))
		case "hub_proxy":
			v.HubProxy = strings.TrimSpace(val)
		case "tls_mode":
			v.TLSMode = strings.ToLower(strings.TrimSpace(val))
		case "tls_pin":
			v.TLSPin = strings.TrimSpace(val)
		case "auto_reconnect":
			rawBool := strings.ToLower(strings.TrimSpace(val))
			if rawBool == "false" {
				autoReconnect = false
			} else if rawBool == "true" {
				autoReconnect = true
			}
		case "node_id":
			v.NodeID = strings.TrimSpace(val)
		case "pair_code":
			v.PairCode = val
		case "start_minimized":
			v.StartMinimized = strings.EqualFold(strings.TrimSpace(val), "true")
		case "crash_restart":
			v.CrashRestart = strings.EqualFold(strings.TrimSpace(val), "true")
		case "idle_pause_minutes":
			if n, err := strconv.Atoi(strings.TrimSpace(val)); err == nil {
				v.IdlePauseMinutes = NormalizeIdlePauseMinutes(n)
			}
		case "startup_delay_seconds":
			if n, err := strconv.Atoi(strings.TrimSpace(val)); err == nil {
				v.StartupDelaySeconds = NormalizeStartupDelaySeconds(n)
			}
		case "auto_check_update":
			rawBool := strings.ToLower(strings.TrimSpace(val))
			if rawBool == "false" {
				autoCheckUpdate = false
			} else if rawBool == "true" {
				autoCheckUpdate = true
			}
		case "update_channel":
			v.UpdateChannel = strings.ToLower(strings.TrimSpace(val))
		case "browser_executable":
			v.BrowserExecutable = strings.TrimSpace(val)
		case "browser_profile_dir":
			v.BrowserProfileDir = strings.TrimSpace(val)
		case "browser_runtime":
			v.BrowserRuntime = strings.TrimSpace(val)
		case "browser_sandbox":
			v.BrowserSandbox = strings.EqualFold(strings.TrimSpace(val), "true")
		case "browser_proxy":
			v.BrowserProxy = strings.TrimSpace(val)
		case "port":
			if n, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && n > 0 {
				v.HubPort = n
			}
		case "fail_threshold":
			if n, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && n > 0 {
				v.FailThreshold = n
			}
		case "fail_window":
			v.FailWindow = strings.TrimSpace(val)
		case "lockout":
			v.Lockout = strings.TrimSpace(val)
		case "trusted_proxies":
			v.TrustedProxies = parseList(raw)
		case "public_url":
			v.PublicURL = strings.TrimSpace(val)
		case "dashboard_url":
			v.DashboardURL = strings.TrimSpace(val)
		case "cua.driver_path":
			v.CUADriverPath = strings.TrimSpace(val)
		case "update_mirror":
			v.UpdateMirror = strings.TrimSpace(val)
		case "disabled_caps":
			v.DisabledCaps, _ = normalizeDisabledCaps(parseList(raw), true)
		case "shell_allowlist":
			v.ShellAllowlist = trimStringList(parseList(raw), false)
		case "shell_denylist":
			v.ShellDenylist = trimStringList(parseList(raw), false)
		case "fs_allow_paths":
			v.FsAllowPaths = trimStringList(parseList(raw), true)
		case "exec_timeout_seconds":
			if n, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && n > 0 {
				v.ExecTimeoutSeconds = n
			}
		case "allow_elevated":
			v.AllowElevated = strings.EqualFold(strings.TrimSpace(val), "true")
		}
	}
	v.AutoReconnect = autoReconnect
	v.AutoCheckUpdate = autoCheckUpdate
	if v.UpdateChannel == "" {
		v.UpdateChannel = UpdateChannelStable
	}
	if v.TLSMode == "" {
		v.TLSMode = TLSModeStrict
	}
	return v, nil
}

// normalizeDisabledCaps trims, lowercases, de-duplicates and sorts a
// disabled_caps list. sys.info is always removed; when warn is true a warning
// is logged because the operator's configuration was ignored.
func normalizeDisabledCaps(list []string, warn bool) ([]string, bool) {
	seen := make(map[string]bool, len(list))
	out := make([]string, 0, len(list))
	ignored := false
	for _, raw := range list {
		name := strings.ToLower(strings.TrimSpace(raw))
		if name == "" {
			continue
		}
		if name == ProtectedCapSysInfo {
			ignored = true
			continue
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	sort.Strings(out)
	if ignored && warn {
		log.Printf("talon config: ignoring protected capability %q in disabled_caps; it can never be disabled", ProtectedCapSysInfo)
	}
	return out, ignored
}

func trimStringList(list []string, trimSpace bool) []string {
	out := make([]string, 0, len(list))
	for _, raw := range list {
		value := raw
		if trimSpace || strings.TrimSpace(value) == "" {
			value = strings.TrimSpace(value)
		}
		if strings.TrimSpace(value) == "" {
			continue
		}
		out = append(out, value)
	}
	return out
}

// MergeDisabledCaps returns the union of the node's local disabled list and a
// Hub-provided list. Either side disabling a capability wins; sys.info is
// never disabled. The result is sorted and safe to use in error-free callers.
func MergeDisabledCaps(local, hub []string) []string {
	combined := make([]string, 0, len(local)+len(hub))
	combined = append(combined, local...)
	combined = append(combined, hub...)
	out, _ := normalizeDisabledCaps(combined, true)
	return out
}

// parseValue accepts a quoted TOML basic string or a bare value, ignoring a
// trailing comment for bare values.
func parseValue(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if raw[0] == '"' {
		for i := 1; i < len(raw); i++ {
			if raw[i] == '\\' {
				i++
				continue
			}
			if raw[i] == '"' {
				if s, err := strconv.Unquote(raw[:i+1]); err == nil {
					return s
				}
				return raw[1:i]
			}
		}
		return strings.Trim(raw, `"`)
	}
	if i := strings.IndexByte(raw, '#'); i >= 0 {
		raw = strings.TrimSpace(raw[:i])
	}
	return raw
}

// parseList accepts either a TOML array of strings (["127.0.0.1", "10.0.0.1"])
// or a comma-separated bare value. It is intentionally small, matching the
// hand-written TOML subset the rest of this package supports.
func parseList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if strings.HasPrefix(raw, "[") {
		if i := strings.LastIndexByte(raw, ']'); i > 0 {
			raw = raw[1:i]
		}
	} else if i := strings.IndexByte(raw, '#'); i >= 0 {
		raw = raw[:i]
	}
	var out []string
	var buf strings.Builder
	quoted := false
	flush := func() {
		item := strings.TrimSpace(buf.String())
		buf.Reset()
		if item == "" {
			return
		}
		out = append(out, parseValue(item))
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c == '\\' && quoted && i+1 < len(raw):
			buf.WriteByte(c)
			i++
			buf.WriteByte(raw[i])
		case c == '"':
			quoted = !quoted
			buf.WriteByte(c)
		case c == ',' && !quoted:
			flush()
		default:
			buf.WriteByte(c)
		}
	}
	flush()
	return out
}

// SaveHub writes the hub configuration, preserving node_token and the
// optional keys a hub restart must not erase (dashboard_url, cua.driver_path,
// node_id and the node-side browser selection when both roles share a data
// directory).
func SaveHub(dataDir, nodeToken string) error {
	existing, _ := Load(dataDir)
	var b strings.Builder
	b.WriteString("# Talon hub configuration. Generated by `talon hub`.\n")
	b.WriteString("# node_token authenticates node WebSocket connections; the\n")
	b.WriteString("# management API also accepts it unless --hub-token is set.\n")
	fmt.Fprintf(&b, "node_token = %s\n", strconv.Quote(nodeToken))
	if existing.DashboardURL != "" {
		fmt.Fprintf(&b, "dashboard_url = %s\n", strconv.Quote(existing.DashboardURL))
	}
	if existing.CUADriverPath != "" {
		fmt.Fprintf(&b, "cua.driver_path = %s\n", strconv.Quote(existing.CUADriverPath))
	}
	// Browser settings are node-side, but a hub and a node may share one data
	// directory; `talon hub` must not erase a choice the operator made.
	if existing.BrowserExecutable != "" {
		fmt.Fprintf(&b, "browser_executable = %s\n", strconv.Quote(existing.BrowserExecutable))
	}
	if existing.BrowserProfileDir != "" {
		fmt.Fprintf(&b, "browser_profile_dir = %s\n", strconv.Quote(existing.BrowserProfileDir))
	}
	if runtimeName := strings.TrimSpace(existing.BrowserRuntime); runtimeName != "" && ValidateBrowserRuntime(runtimeName) == nil {
		fmt.Fprintf(&b, "browser_runtime = %s\n", strconv.Quote(runtimeName))
	}
	if existing.BrowserSandbox {
		b.WriteString("browser_sandbox = true\n")
	}
	if existing.BrowserProxy != "" {
		fmt.Fprintf(&b, "browser_proxy = %s\n", strconv.Quote(existing.BrowserProxy))
	}
	if mirror := savedUpdateMirror(Values{}, existing); mirror != "" {
		fmt.Fprintf(&b, "update_mirror = %s\n", strconv.Quote(mirror))
	}
	if existing.NodeID != "" {
		fmt.Fprintf(&b, "node_id = %s\n", strconv.Quote(existing.NodeID))
	}
	// Node-side tags and connection options must survive a hub save when both
	// roles share one data directory.
	if len(existing.Tags) > 0 {
		fmt.Fprintf(&b, "tags = [%s]\n", quoteList(existing.Tags))
	}
	writeConnectionOptionLines(&b, existing)
	// Startup policy and update options are node-side too; a hub rewrite must
	// not erase them when both roles share one data directory.
	writeStartupPolicyLines(&b, existing)
	writeUpdateOptionsLines(&b, existing)
	// Capability policy is node-side, but a hub sharing the data directory must
	// not erase the operator's settings either.
	writePolicyLines(&b, existing.DisabledCaps, existing.ShellAllowlist, existing.ShellDenylist,
		existing.FsAllowPaths, existing.ExecTimeoutSeconds, existing.AllowElevated)
	return writeAtomic(Path(dataDir), b.String())
}

// writeConnectionOptionLines appends the non-default connection keys in a
// stable order.
func writeConnectionOptionLines(b *strings.Builder, v Values) {
	if proxy := strings.TrimSpace(v.HubProxy); proxy != "" {
		fmt.Fprintf(b, "hub_proxy = %s\n", strconv.Quote(proxy))
	}
	if mode := strings.TrimSpace(v.TLSMode); mode != "" {
		fmt.Fprintf(b, "tls_mode = %s\n", strconv.Quote(mode))
	}
	if pin := strings.TrimSpace(v.TLSPin); pin != "" {
		fmt.Fprintf(b, "tls_pin = %s\n", strconv.Quote(pin))
	}
	if !v.AutoReconnect {
		b.WriteString("auto_reconnect = false\n")
	}
}

// writePolicyLines appends the non-default policy keys in a stable order.
func writePolicyLines(b *strings.Builder, disabled, allowShell, denyShell, fsPaths []string, timeoutSeconds int, allowElevated bool) {
	if len(disabled) > 0 {
		fmt.Fprintf(b, "disabled_caps = [%s]\n", quoteList(disabled))
	}
	if len(allowShell) > 0 {
		fmt.Fprintf(b, "shell_allowlist = [%s]\n", quoteList(allowShell))
	}
	if len(denyShell) > 0 {
		fmt.Fprintf(b, "shell_denylist = [%s]\n", quoteList(denyShell))
	}
	if len(fsPaths) > 0 {
		fmt.Fprintf(b, "fs_allow_paths = [%s]\n", quoteList(fsPaths))
	}
	if timeoutSeconds > 0 {
		fmt.Fprintf(b, "exec_timeout_seconds = %d\n", timeoutSeconds)
	}
	if allowElevated {
		b.WriteString("allow_elevated = true\n")
	}
}

// SaveNodeToken updates only the node token in <data-dir>/config.toml. It is
// used after a pair-code handshake hands the node its dedicated token, so the
// other node settings (hub, name, start_minimized) and a hub token that may
// live in the same file are preserved.
func SaveNodeToken(dataDir, token string) error {
	v, err := Load(dataDir)
	if err != nil {
		return err
	}
	v.Token = token
	return SaveNode(dataDir, v)
}

// SaveNode writes the node configuration. A node_token already present in the
// same file (a hub running from the same data directory) is preserved: the UI
// must be able to save connection settings without invalidating the hub.
func SaveNode(dataDir string, v Values) error {
	existing, _ := Load(dataDir)
	var b strings.Builder
	b.WriteString("# Talon node configuration. Generated by `talon node` or `talon ui`.\n")
	if existing.NodeToken != "" {
		fmt.Fprintf(&b, "node_token = %s\n", strconv.Quote(existing.NodeToken))
	}
	fmt.Fprintf(&b, "hub = %s\n", strconv.Quote(v.Hub))
	fmt.Fprintf(&b, "token = %s\n", strconv.Quote(v.Token))
	fmt.Fprintf(&b, "name = %s\n", strconv.Quote(v.Name))
	tags := v.Tags
	if tags == nil {
		tags = existing.Tags
	} else {
		normalized, err := NormalizeTags(tags)
		if err != nil {
			return err
		}
		tags = normalized
	}
	if len(tags) > 0 {
		fmt.Fprintf(&b, "tags = [%s]\n", quoteList(tags))
	}
	// UI settings pages construct Values without NodeID; never drop the
	// identity that `talon node` persisted, or the next start would register
	// as a different node.
	nodeID := strings.TrimSpace(v.NodeID)
	if nodeID == "" {
		nodeID = strings.TrimSpace(existing.NodeID)
	}
	if nodeID != "" {
		fmt.Fprintf(&b, "node_id = %s\n", strconv.Quote(nodeID))
	}
	if v.PairCode != "" {
		fmt.Fprintf(&b, "pair_code = %s\n", strconv.Quote(v.PairCode))
	}
	if v.StartMinimized {
		b.WriteString("start_minimized = true\n")
	}
	// New startup-policy fields follow the same "zero values preserve the
	// existing key" convention as browser_*: connection/pair saves construct
	// Values without them and must not reset the operator's choices.
	crashRestart := v.CrashRestart || existing.CrashRestart
	if crashRestart {
		b.WriteString("crash_restart = true\n")
	}
	idlePause := NormalizeIdlePauseMinutes(v.IdlePauseMinutes)
	if idlePause == 0 {
		idlePause = existing.IdlePauseMinutes
	}
	if idlePause > 0 {
		fmt.Fprintf(&b, "idle_pause_minutes = %d\n", idlePause)
	}
	startupDelay := v.StartupDelaySeconds
	if startupDelay == 0 {
		startupDelay = existing.StartupDelaySeconds
	}
	if err := ValidateStartupDelaySeconds(startupDelay); err != nil {
		return err
	}
	if startupDelay > 0 {
		fmt.Fprintf(&b, "startup_delay_seconds = %d\n", startupDelay)
	}
	autoCheck := v.AutoCheckUpdate || existing.AutoCheckUpdate
	if !autoCheck {
		b.WriteString("auto_check_update = false\n")
	}
	updateChannel := strings.ToLower(strings.TrimSpace(v.UpdateChannel))
	if updateChannel == "" {
		updateChannel = strings.ToLower(strings.TrimSpace(existing.UpdateChannel))
	}
	if updateChannel != "" {
		fmt.Fprintf(&b, "update_channel = %s\n", strconv.Quote(updateChannel))
	}
	// Match start_minimized's style: zero values are omitted entirely rather
	// than written as empty/false. Existing browser choices are preserved when
	// the caller did not supply them, because connection/pair saves construct
	// Values from scratch. SaveBrowserSettings is the dedicated,
	// line-preserving writer used to clear these keys.
	executable := strings.TrimSpace(v.BrowserExecutable)
	if executable == "" {
		executable = strings.TrimSpace(existing.BrowserExecutable)
	}
	if executable != "" {
		fmt.Fprintf(&b, "browser_executable = %s\n", strconv.Quote(executable))
	}
	profileDir := strings.TrimSpace(v.BrowserProfileDir)
	if profileDir == "" {
		profileDir = strings.TrimSpace(existing.BrowserProfileDir)
	}
	if profileDir != "" {
		fmt.Fprintf(&b, "browser_profile_dir = %s\n", strconv.Quote(profileDir))
	}
	runtimeName := strings.TrimSpace(v.BrowserRuntime)
	if runtimeName == "" {
		if saved := strings.TrimSpace(existing.BrowserRuntime); ValidateBrowserRuntime(saved) == nil {
			runtimeName = saved
		}
	}
	if runtimeName != "" {
		if err := ValidateBrowserRuntime(runtimeName); err != nil {
			return err
		}
		fmt.Fprintf(&b, "browser_runtime = %s\n", strconv.Quote(runtimeName))
	}
	// Like the other browser keys, only the non-zero value is written. A true
	// value already in the file survives connection/pair saves; use
	// SaveBrowserSettings to clear it deliberately.
	if v.BrowserSandbox || existing.BrowserSandbox {
		b.WriteString("browser_sandbox = true\n")
	}
	// browser_proxy uses the same "only non-zero values are written" style.
	// An existing proxy survives connection/pair saves;
	// SaveBrowserSettingsWithProxy is the dedicated way to clear it.
	proxy := strings.TrimSpace(v.BrowserProxy)
	if proxy == "" {
		proxy = strings.TrimSpace(existing.BrowserProxy)
	}
	if proxy != "" {
		fmt.Fprintf(&b, "browser_proxy = %s\n", strconv.Quote(proxy))
	}
	// Connection options are only overridden when the caller supplied a
	// non-zero value; SaveConnectionOptions is the authoritative line-oriented
	// writer that can also clear them or persist auto_reconnect=false.
	connectionOptions := existing
	if proxy := strings.TrimSpace(v.HubProxy); proxy != "" {
		connectionOptions.HubProxy = proxy
	}
	if mode := strings.TrimSpace(v.TLSMode); mode != "" {
		connectionOptions.TLSMode = mode
	}
	if pin := strings.TrimSpace(v.TLSPin); pin != "" {
		connectionOptions.TLSPin = pin
	}
	writeConnectionOptionLines(&b, connectionOptions)
	if mirror := savedUpdateMirror(v, existing); mirror != "" {
		fmt.Fprintf(&b, "update_mirror = %s\n", strconv.Quote(mirror))
	}
	dashboard := strings.TrimSpace(v.DashboardURL)
	if dashboard == "" {
		dashboard = existing.DashboardURL
	}
	if dashboard != "" {
		fmt.Fprintf(&b, "dashboard_url = %s\n", strconv.Quote(dashboard))
	}
	driverPath := strings.TrimSpace(v.CUADriverPath)
	if driverPath == "" {
		driverPath = existing.CUADriverPath
	}
	if driverPath != "" {
		fmt.Fprintf(&b, "cua.driver_path = %s\n", strconv.Quote(driverPath))
	}

	// Capability policy follows the same "only non-zero values are written"
	// rule as browser_* so connection/pair saves never erase a policy that was
	// edited in the capability page. SavePolicy is the authoritative writer
	// that can also clear keys deliberately.
	disabled, _ := normalizeDisabledCaps(v.DisabledCaps, true)
	if v.DisabledCaps == nil {
		disabled = existing.DisabledCaps
	}
	allowShell := trimStringList(v.ShellAllowlist, false)
	if v.ShellAllowlist == nil {
		allowShell = existing.ShellAllowlist
	}
	denyShell := trimStringList(v.ShellDenylist, false)
	if v.ShellDenylist == nil {
		denyShell = existing.ShellDenylist
	}
	fsPaths := trimStringList(v.FsAllowPaths, true)
	if v.FsAllowPaths == nil {
		fsPaths = existing.FsAllowPaths
	}
	timeoutSeconds := v.ExecTimeoutSeconds
	if timeoutSeconds <= 0 {
		timeoutSeconds = existing.ExecTimeoutSeconds
	}
	allowElevated := v.AllowElevated || existing.AllowElevated
	writePolicyLines(&b, disabled, allowShell, denyShell, fsPaths, timeoutSeconds, allowElevated)
	return writeAtomic(Path(dataDir), b.String())
}

// SavePolicy updates only the capability-policy keys in
// <data-dir>/config.toml. Like SaveHubSettings it is line-oriented: every key
// it does not own (hub/token/name/node_id/browser_*/hub settings) is copied
// through untouched. An empty list/number/false removes its key rather than
// writing an empty value, so clearing a policy returns the file to the empty
// (= unrestricted) default.
func SavePolicy(dataDir string, v Values) error {
	path := Path(dataDir)
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	existing := string(data)
	var lines []string
	if existing != "" {
		lines = strings.Split(existing, "\n")
		if strings.HasSuffix(existing, "\n") && len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
	}

	disabled, _ := normalizeDisabledCaps(v.DisabledCaps, true)
	allowShell := trimStringList(v.ShellAllowlist, false)
	denyShell := trimStringList(v.ShellDenylist, false)
	fsPaths := trimStringList(v.FsAllowPaths, true)

	updates := map[string]string{}
	remove := map[string]bool{}
	setList := func(key string, values []string) {
		if len(values) > 0 {
			updates[key] = key + " = [" + quoteList(values) + "]"
		} else if hasTomlKey(lines, key) {
			remove[key] = true
		}
	}
	setList("disabled_caps", disabled)
	setList("shell_allowlist", allowShell)
	setList("shell_denylist", denyShell)
	setList("fs_allow_paths", fsPaths)
	if v.ExecTimeoutSeconds > 0 {
		updates["exec_timeout_seconds"] = fmt.Sprintf("exec_timeout_seconds = %d", v.ExecTimeoutSeconds)
	} else if hasTomlKey(lines, "exec_timeout_seconds") {
		remove["exec_timeout_seconds"] = true
	}
	if v.AllowElevated {
		updates["allow_elevated"] = "allow_elevated = true"
	} else if hasTomlKey(lines, "allow_elevated") {
		remove["allow_elevated"] = true
	}
	if len(updates) == 0 && len(remove) == 0 {
		return nil
	}

	order := []string{
		"disabled_caps", "shell_allowlist", "shell_denylist", "fs_allow_paths",
		"exec_timeout_seconds", "allow_elevated",
	}
	seen := make(map[string]bool, len(updates))
	out := make([]string, 0, len(lines)+len(updates))
	for _, line := range lines {
		if key, ok := tomlKey(line); ok {
			if remove[key] {
				seen[key] = true
				continue
			}
			if replacement, ok := updates[key]; ok {
				out = append(out, replacement)
				seen[key] = true
				continue
			}
		}
		out = append(out, line)
	}
	for _, key := range order {
		if replacement, ok := updates[key]; ok && !seen[key] {
			out = append(out, replacement)
			seen[key] = true
		}
	}
	if len(out) == 0 {
		return writeAtomic(path, "")
	}
	return writeAtomic(path, strings.Join(out, "\n")+"\n")
}

// SaveHubSettings updates only the optional hub keys in <data-dir>/config.toml.
// It is deliberately line-oriented: keys this package does not understand (and
// the node-side keys node_token / hub / token / name / node_id / pair_code) are
// copied through untouched. That matters when the hub and the node share one
// data directory, because SaveNode cannot express the hub section and SaveHub
// rewrites the whole file around node_token.
//
// Zero/empty values leave the existing key alone. TrustedProxies is the
// exception: a non-nil empty slice writes `trusted_proxies = []`, which lets the
// UI clear the allow-list. An empty PublicURL clears an existing public_url
// key but does not add one.
func SaveHubSettings(dataDir string, v Values) error {
	path := Path(dataDir)
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	existing := string(data)
	lines := strings.Split(existing, "\n")
	if strings.HasSuffix(existing, "\n") && len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	updates := map[string]string{}
	if v.HubPort > 0 {
		updates["port"] = fmt.Sprintf("port = %d", v.HubPort)
	}
	if v.FailThreshold > 0 {
		updates["fail_threshold"] = fmt.Sprintf("fail_threshold = %d", v.FailThreshold)
	}
	if v.FailWindow != "" {
		updates["fail_window"] = fmt.Sprintf("fail_window = %s", strconv.Quote(v.FailWindow))
	}
	if v.Lockout != "" {
		updates["lockout"] = fmt.Sprintf("lockout = %s", strconv.Quote(v.Lockout))
	}
	if v.TrustedProxies != nil {
		updates["trusted_proxies"] = "trusted_proxies = [" + quoteList(v.TrustedProxies) + "]"
	}
	publicURL := strings.TrimSpace(v.PublicURL)
	remove := map[string]bool{}
	if publicURL != "" {
		updates["public_url"] = fmt.Sprintf("public_url = %s", strconv.Quote(publicURL))
	} else if hasTomlKey(lines, "public_url") {
		// An explicitly empty PublicURL means "remove the key", not "write an
		// empty string": the UI uses this to clear a previously saved URL.
		remove["public_url"] = true
	}
	if len(updates) == 0 && len(remove) == 0 {
		return nil
	}

	// Replace in place so the operator's layout and comments survive; append
	// only the keys the file did not have yet.
	order := []string{"port", "fail_threshold", "fail_window", "lockout", "trusted_proxies", "public_url"}
	seen := make(map[string]bool, len(updates))
	out := make([]string, 0, len(lines)+len(updates))
	for _, line := range lines {
		if key, ok := tomlKey(line); ok {
			if remove[key] {
				seen[key] = true
				continue
			}
			if replacement, ok := updates[key]; ok {
				out = append(out, replacement)
				seen[key] = true
				continue
			}
		}
		out = append(out, line)
	}
	for _, key := range order {
		if replacement, ok := updates[key]; ok && !seen[key] {
			out = append(out, replacement)
			seen[key] = true
		}
	}
	if len(out) == 0 {
		return writeAtomic(path, "")
	}
	return writeAtomic(path, strings.Join(out, "\n")+"\n")
}

// ValidateBrowserRuntime accepts the three documented values: "" (auto),
// "chromium" and "playwright". Anything else is rejected before it can be
// persisted.
func ValidateBrowserRuntime(runtimeName string) error {
	switch strings.TrimSpace(runtimeName) {
	case "", "chromium", "playwright":
		return nil
	}
	return fmt.Errorf("invalid browser_runtime %q (want \"\", \"chromium\" or \"playwright\")", runtimeName)
}

// SaveBrowserSettings updates only the browser keys in
// <data-dir>/config.toml. Like SaveHubSettings it is line-oriented: unknown
// keys and the node/hub settings sharing the file are copied through
// untouched. An empty executable, profile directory and runtime remove their
// key rather than writing an empty string, matching SaveNode's "only non-zero
// values are written" style. An invalid runtime is rejected before the file is
// touched.
//
// sandbox is optional so callers that only save the string keys keep
// compiling. When omitted, an existing browser_sandbox key is left untouched;
// when supplied, true writes `browser_sandbox = true` and false removes the key
// (false is the default and is never written).
//
// browser_proxy is deliberately not touched here: it has its own writer,
// SaveBrowserSettingsWithProxy, because this signature is part of the existing
// contract and callers that know nothing about proxies must not erase one.
func SaveBrowserSettings(dir, executable, runtimeName, profileDir string, sandbox ...bool) error {
	return saveBrowserSettings(dir, executable, runtimeName, profileDir, "", false, sandbox...)
}

// SaveBrowserSettingsWithProxy is SaveBrowserSettings plus the browser_proxy
// key. proxy is authoritative: a non-empty value writes `browser_proxy`, an
// empty value removes the key (the browser.ensure falls back to HTTPS_PROXY /
// HTTP_PROXY). Passing proxy is how the settings page saves and clears the
// download proxy without disturbing the other browser keys.
func SaveBrowserSettingsWithProxy(dir, executable, runtimeName, profileDir, proxy string, sandbox ...bool) error {
	return saveBrowserSettings(dir, executable, runtimeName, profileDir, strings.TrimSpace(proxy), true, sandbox...)
}

func saveBrowserSettings(dir, executable, runtimeName, profileDir, proxy string, setProxy bool, sandbox ...bool) error {
	executable = strings.TrimSpace(executable)
	runtimeName = strings.TrimSpace(runtimeName)
	profileDir = strings.TrimSpace(profileDir)
	proxy = strings.TrimSpace(proxy)
	if err := ValidateBrowserRuntime(runtimeName); err != nil {
		return err
	}

	path := Path(dir)
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	existing := string(data)
	var lines []string
	if existing != "" {
		lines = strings.Split(existing, "\n")
		if strings.HasSuffix(existing, "\n") && len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
	}

	updates := map[string]string{}
	remove := map[string]bool{}
	if executable != "" {
		updates["browser_executable"] = fmt.Sprintf("browser_executable = %s", strconv.Quote(executable))
	} else if hasTomlKey(lines, "browser_executable") {
		remove["browser_executable"] = true
	}
	if profileDir != "" {
		updates["browser_profile_dir"] = fmt.Sprintf("browser_profile_dir = %s", strconv.Quote(profileDir))
	} else if hasTomlKey(lines, "browser_profile_dir") {
		remove["browser_profile_dir"] = true
	}
	if runtimeName != "" {
		updates["browser_runtime"] = fmt.Sprintf("browser_runtime = %s", strconv.Quote(runtimeName))
	} else if hasTomlKey(lines, "browser_runtime") {
		remove["browser_runtime"] = true
	}
	if setProxy {
		if proxy != "" {
			updates["browser_proxy"] = fmt.Sprintf("browser_proxy = %s", strconv.Quote(proxy))
		} else if hasTomlKey(lines, "browser_proxy") {
			remove["browser_proxy"] = true
		}
	}
	if len(sandbox) > 0 {
		if sandbox[0] {
			updates["browser_sandbox"] = "browser_sandbox = true"
		} else if hasTomlKey(lines, "browser_sandbox") {
			remove["browser_sandbox"] = true
		}
	}
	// The removed headless-shell switch is no longer understood; drop it when
	// the operator saves browser settings so an old file is cleaned up.
	if hasTomlKey(lines, "browser_headless_shell") {
		remove["browser_headless_shell"] = true
	}
	if len(updates) == 0 && len(remove) == 0 {
		return nil
	}

	order := []string{"browser_executable", "browser_profile_dir", "browser_runtime", "browser_proxy", "browser_sandbox"}
	seen := make(map[string]bool, len(updates))
	out := make([]string, 0, len(lines)+len(updates))
	for _, line := range lines {
		if key, ok := tomlKey(line); ok {
			if remove[key] {
				seen[key] = true
				continue
			}
			if replacement, ok := updates[key]; ok {
				out = append(out, replacement)
				seen[key] = true
				continue
			}
		}
		out = append(out, line)
	}
	for _, key := range order {
		if replacement, ok := updates[key]; ok && !seen[key] {
			out = append(out, replacement)
			seen[key] = true
		}
	}
	if len(out) == 0 {
		return writeAtomic(path, "")
	}
	return writeAtomic(path, strings.Join(out, "\n")+"\n")
}

// tomlKey returns the key of a simple `key = value` line. Comments, blank lines,
// TOML sections and malformed lines are ignored.
func tomlKey(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "[") {
		return "", false
	}
	key, _, ok := strings.Cut(trimmed, "=")
	if !ok {
		return "", false
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", false
	}
	return key, true
}

func hasTomlKey(lines []string, want string) bool {
	for _, line := range lines {
		if key, ok := tomlKey(line); ok && key == want {
			return true
		}
	}
	return false
}

func quoteList(values []string) string {
	quoted := make([]string, 0, len(values))
	for _, value := range values {
		quoted = append(quoted, strconv.Quote(value))
	}
	return strings.Join(quoted, ", ")
}

func writeAtomic(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// GenerateToken returns "tln_" followed by 32 crypto-random bytes encoded with
// unpadded base64url (47 characters total).
func GenerateToken() (string, error) {
	return generateToken("tln_")
}

// GeneratePairToken returns a dedicated node token obtained by redeeming a
// pair code. The "tln_p_" prefix distinguishes it from the shared node token
// (but both are accepted by the node WebSocket endpoint).
func GeneratePairToken() (string, error) {
	return generateToken("tln_p_")
}

func generateToken(prefix string) (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(b[:]), nil
}
