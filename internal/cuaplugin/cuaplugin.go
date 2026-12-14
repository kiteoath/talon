// Package cuaplugin integrates the optional cua-driver binary as Talon's
// element-addressed GUI backend.
//
// It deliberately shells out to cua-driver for everything (manifest, daemon
// lifecycle, and tool calls); Talon contains no UIA/MSAA implementation and no
// copy of the driver. When the driver is absent every entry point returns a
// CUA_* error instead of panicking or blocking.
package cuaplugin

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"talon/internal/config"
)

const (
	// DefaultTimeout bounds one cua-driver tool call. The contract default is
	// 15 seconds and can be overridden per computer.act request.
	DefaultTimeout = 15 * time.Second

	// MinDriverVersion is the first driver family whose element_token model
	// matches the interface this task targets (tree_format=elements,
	// stale_element_token, same-session snapshots).
	MinDriverVersion = "0.35.0"

	// SnapshotTTL is how long the latest snapshot for one window may be reused.
	SnapshotTTL = 30 * time.Second

	probeTimeout  = 5 * time.Second
	daemonTimeout = 5 * time.Second
	pollInterval  = 250 * time.Millisecond
)

// Status is the JSON shape printed by `talon cua status`.
type Status struct {
	Installed bool   `json:"installed"`
	Path      string `json:"path,omitempty"`
	Version   string `json:"version,omitempty"`
	Daemon    string `json:"daemon"` // running | stopped | unhealthy | unknown
	Error     string `json:"error,omitempty"`
}

// Options configures one Manager. DriverPath is the --cua-driver override and
// wins over config.toml, the data-dir plugin copy and PATH.
type Options struct {
	DataDir    string
	DriverPath string
	Timeout    time.Duration
	Session    string
	// Now is injectable for deterministic cache tests. Production uses time.Now.
	Now func() time.Time
}

// Manager owns probe/call/cache state for one Talon process.
type Manager struct {
	opts    Options
	session string
	now     func() time.Time

	mu    sync.Mutex
	cache map[cacheKey]*snapshot

	// The MCP transport is a single long-lived child. callMu serializes
	// request/response pairs; connMu guards the connection pointer and the
	// shutdown flag. Snapshot cache locking stays on mu.
	callMu   sync.Mutex
	connMu   sync.Mutex
	conn     *mcpConn
	shutdown bool
}

type driverInfo struct {
	exePath      string
	reportedPath string
	version      string
	tooOld       bool
}

// NewManager normalizes Options and returns a ready manager. It does not touch
// the filesystem or start any process.
func NewManager(opts Options) *Manager {
	if opts.DataDir == "" {
		opts.DataDir = executableDir()
	}
	if abs, err := filepath.Abs(opts.DataDir); err == nil {
		opts.DataDir = abs
	}
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultTimeout
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	session := strings.TrimSpace(opts.Session)
	if session == "" {
		session = newSessionLabel()
	}
	return &Manager{
		opts:    opts,
		session: session,
		now:     opts.Now,
		cache:   make(map[cacheKey]*snapshot),
	}
}

func newSessionLabel() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("talon-%d", os.Getpid())
	}
	return fmt.Sprintf("talon-%d-%x", os.Getpid(), b[:])
}

func executableDir() string {
	if exe, err := os.Executable(); err == nil {
		return filepath.Dir(exe)
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "."
}

func (m *Manager) timeoutFor(d time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	if m.opts.Timeout > 0 {
		return m.opts.Timeout
	}
	return DefaultTimeout
}

// Status probes the executable with `manifest` and, when valid, asks the
// daemon for its state. Status itself never returns an error: failures are
// reported in the Error field and the CLI still exits 0.
func (m *Manager) Status(ctx context.Context) Status {
	info, err := m.probe(ctx)
	if err != nil {
		return Status{Installed: false, Daemon: "unknown", Error: err.Error()}
	}
	status := Status{
		Installed: true,
		Path:      info.reportedPath,
		Version:   info.version,
		Daemon:    "unknown",
	}
	if info.tooOld {
		status.Error = fmt.Sprintf("cua-driver %s is too old (need >= %s)", info.version, MinDriverVersion)
		return status
	}
	daemon, detail := m.daemonState(ctx, info)
	status.Daemon = daemon
	if daemon == "unhealthy" || daemon == "unknown" {
		status.Error = detail
	}
	return status
}

// probe resolves the executable in contract order and validates it with
// `manifest`. A file that exists but cannot produce a manifest is unavailable;
// existence alone is never treated as installation.
func (m *Manager) probe(ctx context.Context) (*driverInfo, error) {
	exe, err := m.resolveDriver()
	if err != nil {
		return nil, err
	}
	timeout := m.timeoutFor(probeTimeout)
	if timeout > probeTimeout {
		timeout = probeTimeout
	}
	res := m.run(ctx, timeout, exe, "manifest")
	if res.timedOut {
		return nil, fmt.Errorf("cua-driver manifest timed out after %s (%s)", timeout, snippet(res.stderr))
	}
	if res.err != nil {
		return nil, fmt.Errorf("cua-driver manifest failed: %s", firstNonEmpty(snippet(res.stderr), snippet(res.stdout), res.err.Error()))
	}
	var manifest struct {
		BinaryPath    string `json:"binary_path"`
		BinaryVersion string `json:"binary_version"`
	}
	if err := json.Unmarshal(res.stdout, &manifest); err != nil {
		return nil, fmt.Errorf("cua-driver manifest returned invalid JSON: %v (%s)", err, snippet(res.stdout))
	}
	if strings.TrimSpace(manifest.BinaryVersion) == "" {
		return nil, fmt.Errorf("cua-driver manifest did not report binary_version")
	}
	reported := strings.TrimSpace(manifest.BinaryPath)
	if reported == "" {
		reported = exe
	}
	return &driverInfo{
		exePath:      exe,
		reportedPath: reported,
		version:      strings.TrimSpace(manifest.BinaryVersion),
		tooOld:       versionLess(manifest.BinaryVersion, MinDriverVersion),
	}, nil
}

// resolveDriver implements the documented probe order. An explicit
// --cua-driver or cua.driver_path is authoritative: if it is broken the
// manager reports that failure instead of silently falling through to a
// different copy. The data-dir copy and PATH are tried after it.
func (m *Manager) resolveDriver() (string, error) {
	if strings.TrimSpace(m.opts.DriverPath) != "" {
		return resolveExplicitDriver(m.opts.DriverPath, "--cua-driver")
	}
	if m.opts.DataDir != "" {
		if values, err := config.Load(m.opts.DataDir); err == nil && strings.TrimSpace(values.CUADriverPath) != "" {
			return resolveExplicitDriver(values.CUADriverPath, "cua.driver_path")
		}
	}
	pluginDir := filepath.Join(m.opts.DataDir, "plugins", "cua")
	for _, name := range executableNames() {
		candidate := filepath.Join(pluginDir, name)
		if fileExists(candidate) {
			return candidate, nil
		}
	}
	for _, name := range executableNames() {
		if found, err := exec.LookPath(name); err == nil {
			return found, nil
		}
	}
	return "", fmt.Errorf("cua-driver not found: checked %s, %s and PATH", filepath.Join(pluginDir, executableName()), namesList())
}

func resolveExplicitDriver(path, source string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("%s is empty", source)
	}
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		path = filepath.Join(path, executableName())
	}
	if fileExists(path) {
		if abs, err := filepath.Abs(path); err == nil {
			return abs, nil
		}
		return path, nil
	}
	// Allow --cua-driver cua-driver (a bare command name).
	if !strings.ContainsAny(path, `/\`) {
		if found, err := exec.LookPath(path); err == nil {
			return found, nil
		}
	}
	return "", fmt.Errorf("%s: cua-driver not found at %s", source, path)
}

func executableName() string {
	if runtime.GOOS == "windows" {
		return "cua-driver.exe"
	}
	return "cua-driver"
}

func executableNames() []string {
	if runtime.GOOS == "windows" {
		return []string{"cua-driver.exe", "cua-driver"}
	}
	return []string{"cua-driver"}
}

func namesList() string {
	return strings.Join(executableNames(), ", ")
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// daemonState runs `status` and classifies its output. The driver writes
// "Cua Driver daemon is not running" to stderr and exits 1 in the common
// stopped case, so output wins over exit code.
func (m *Manager) daemonState(ctx context.Context, info *driverInfo) (string, string) {
	timeout := m.timeoutFor(daemonTimeout)
	if timeout > daemonTimeout {
		timeout = daemonTimeout
	}
	res := m.run(ctx, timeout, info.exePath, "status")
	text := strings.ToLower(string(res.stdout) + "\n" + string(res.stderr))
	trimmed := strings.TrimSpace(firstNonEmpty(snippet(res.stderr), snippet(res.stdout)))
	switch {
	case strings.Contains(text, "unhealthy"):
		return "unhealthy", firstNonEmpty(trimmed, "cua-driver daemon is unhealthy")
	case strings.Contains(text, "not running"):
		return "stopped", ""
	case res.timedOut:
		return "unknown", fmt.Sprintf("cua-driver status timed out after %s", timeout)
	case res.err != nil:
		return "unknown", fmt.Sprintf("cua-driver status failed: %s", firstNonEmpty(trimmed, res.err.Error()))
	case strings.Contains(text, "running"):
		return "running", ""
	default:
		// Exit 0 is the driver's own success signal for status.
		return "running", ""
	}
}

// ready is the gate used by tree/click: resolved + manifest-valid + daemon
// running. Failures become CUA_UNAVAILABLE with an actionable detail.
func (m *Manager) ready(ctx context.Context) (*driverInfo, error) {
	info, err := m.probe(ctx)
	if err != nil {
		return nil, pluginError(CodeUnavailable, "cua-driver unavailable: "+err.Error())
	}
	if info.tooOld {
		return nil, pluginError(CodeUnavailable,
			fmt.Sprintf("cua-driver %s is too old (need >= %s)", info.version, MinDriverVersion))
	}
	daemon, detail := m.daemonState(ctx, info)
	if daemon == "unknown" {
		// The MCP runtime owns its own connection to the driver and does not
		// require the CLI daemon socket (the reference Hermes implementation
		// documents the same split). "unknown" means the status probe itself
		// could not classify the daemon, so let the MCP handshake decide
		// instead of hard-failing before we ever spawn `cua-driver mcp`.
		return info, nil
	}
	if daemon != "running" {
		reason := detail
		if daemon == "stopped" {
			reason = "cua-driver daemon is not running; start it with `talon cua daemon start`"
		}
		if reason == "" {
			reason = "cua-driver daemon is " + daemon
		}
		return nil, pluginError(CodeUnavailable, reason)
	}
	return info, nil
}

// StartDaemon starts `cua-driver serve` detached (never as a Talon child),
// redirects its output to <data-dir>/logs/cua-daemon.log, and polls status for
// at most 10 seconds.
func (m *Manager) StartDaemon(ctx context.Context) error {
	info, err := m.probe(ctx)
	if err != nil {
		return pluginError(CodeUnavailable, "cua-driver unavailable: "+err.Error())
	}
	if info.tooOld {
		return pluginError(CodeUnavailable,
			fmt.Sprintf("cua-driver %s is too old (need >= %s)", info.version, MinDriverVersion))
	}
	if state, _ := m.daemonState(ctx, info); state == "running" {
		return nil
	}

	logPath, logFile, err := m.openDaemonLog()
	if err != nil {
		return fmt.Errorf("cannot open cua daemon log: %w", err)
	}
	cmd := exec.Command(info.exePath, "serve")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Env = append(os.Environ(), "CUA_DRIVER_RS_UPDATE_CHECK=false")
	detachProcess(cmd)
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return fmt.Errorf("cannot start cua-driver serve: %w", err)
	}
	// Release detaches the OS process object; Talon is not its parent in any
	// lifecycle sense and exiting Talon does not stop the daemon.
	_ = cmd.Process.Release()
	_ = logFile.Close()

	deadline := time.Now().Add(10 * time.Second)
	pollCtx, cancelPoll := context.WithDeadline(ctx, deadline)
	defer cancelPoll()
	last := "unknown"
	var lastDetail string
	for {
		if pollCtx.Err() != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("cua-driver daemon did not report running within 10s (last status: %s%s); see %s",
				last, detailSuffix(lastDetail), logPath)
		}
		state, detail := m.daemonState(pollCtx, info)
		last, lastDetail = state, detail
		if state == "running" {
			return nil
		}
		select {
		case <-pollCtx.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("cua-driver daemon did not report running within 10s (last status: %s%s); see %s",
				last, detailSuffix(lastDetail), logPath)
		case <-time.After(pollInterval):
		}
	}
}

func (m *Manager) openDaemonLog() (string, *os.File, error) {
	dir := filepath.Join(m.opts.DataDir, "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", nil, err
	}
	path := filepath.Join(dir, "cua-daemon.log")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return "", nil, err
	}
	return path, file, nil
}

// StopDaemon asks the driver to stop and waits briefly until status agrees.
func (m *Manager) StopDaemon(ctx context.Context) error {
	info, err := m.probe(ctx)
	if err != nil {
		return pluginError(CodeUnavailable, "cua-driver unavailable: "+err.Error())
	}
	if state, _ := m.daemonState(ctx, info); state == "stopped" {
		return nil
	}
	res := m.run(ctx, m.timeoutFor(10*time.Second), info.exePath, "stop")
	if res.timedOut {
		return &Error{Code: CodeTimeout, Detail: "cua-driver stop timed out", Stderr: snippet(res.stderr)}
	}
	if res.err != nil {
		return fmt.Errorf("cua-driver stop failed: %s", firstNonEmpty(snippet(res.stderr), snippet(res.stdout), res.err.Error()))
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		state, _ := m.daemonState(ctx, info)
		if state == "stopped" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("cua-driver daemon is still %s after stop", state)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

// Autostart maps Talon's on/off/status vocabulary onto the driver's
// enable/disable/status verbs and returns its raw output.
func (m *Manager) Autostart(ctx context.Context, action string) (string, error) {
	var verb string
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "on":
		verb = "enable"
	case "off":
		verb = "disable"
	case "status":
		verb = "status"
	default:
		return "", fmt.Errorf("autostart action must be on, off or status (got %q)", action)
	}
	info, err := m.probe(ctx)
	if err != nil {
		return "", pluginError(CodeUnavailable, "cua-driver unavailable: "+err.Error())
	}
	res := m.run(ctx, m.timeoutFor(15*time.Second), info.exePath, "autostart", verb)
	if res.timedOut {
		return "", &Error{Code: CodeTimeout, Detail: "cua-driver autostart timed out", Stderr: snippet(res.stderr)}
	}
	if res.err != nil {
		return "", fmt.Errorf("cua-driver autostart %s failed: %s", verb,
			firstNonEmpty(snippet(res.stderr), snippet(res.stdout), res.err.Error()))
	}
	return firstNonEmpty(strings.TrimSpace(string(res.stdout)), strings.TrimSpace(string(res.stderr))), nil
}

// UpdateCheck passes through `cua-driver check-update --json`.
func (m *Manager) UpdateCheck(ctx context.Context) ([]byte, error) {
	info, err := m.probe(ctx)
	if err != nil {
		return nil, pluginError(CodeUnavailable, "cua-driver unavailable: "+err.Error())
	}
	res := m.run(ctx, m.timeoutFor(30*time.Second), info.exePath, "check-update", "--json")
	if res.timedOut {
		return nil, &Error{Code: CodeTimeout, Detail: "cua-driver check-update timed out", Stderr: snippet(res.stderr)}
	}
	if res.err != nil {
		return nil, fmt.Errorf("cua-driver check-update failed: %s",
			firstNonEmpty(snippet(res.stderr), snippet(res.stdout), res.err.Error()))
	}
	return res.stdout, nil
}

// ------------------------------------------------------------------ process

type runResult struct {
	stdout   []byte
	stderr   []byte
	err      error
	timedOut bool
}

func (m *Manager) run(ctx context.Context, timeout time.Duration, exe string, args ...string) runResult {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, exe, args...)
	cmd.Env = append(os.Environ(), "CUA_DRIVER_RS_UPDATE_CHECK=false")
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	res := runResult{stdout: []byte(stdout.String()), stderr: []byte(stderr.String()), err: err}
	if runCtx.Err() == context.DeadlineExceeded {
		res.timedOut = true
	}
	return res
}

func snippet(b []byte) string {
	text := strings.TrimSpace(string(b))
	if text == "" {
		return ""
	}
	const limit = 2000
	if len(text) > limit {
		text = "..." + text[len(text)-limit:]
	}
	return text
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func detailSuffix(detail string) string {
	if strings.TrimSpace(detail) == "" {
		return ""
	}
	return "; " + strings.TrimSpace(detail)
}

// versionLess compares dotted numeric versions. If either side cannot be
// parsed, the driver is not rejected: the manifest contract only guarantees a
// version string, not a strict semver grammar.
func versionLess(v, min string) bool {
	a, okA := parseVersion(v)
	b, okB := parseVersion(min)
	if !okA || !okB {
		return false
	}
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

func parseVersion(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "v"))
	if v == "" {
		return out, false
	}
	core := v
	if i := strings.IndexAny(core, "-+"); i >= 0 {
		core = core[:i]
	}
	parts := strings.Split(core, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return out, false
	}
	for i, part := range parts {
		n := 0
		if part == "" {
			return out, false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return out, false
			}
			n = n*10 + int(r-'0')
		}
		out[i] = n
	}
	return out, true
}
