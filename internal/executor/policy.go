package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"talon/internal/config"
)

// PolicyError marks an invocation rejected by the node-side capability policy.
// The audit layer turns it into a "denied: ..." entry.
type PolicyError struct {
	Message string
}

func (e *PolicyError) Error() string { return e.Message }

func deniedf(format string, args ...any) error {
	return &PolicyError{Message: fmt.Sprintf(format, args...)}
}

// Policy is the node-side capability policy. It is consulted before every
// capability execution and also decides which capabilities are advertised in
// the hello frame (Caps()).
//
// Other than Disabled, the policy is deliberately opt-in: empty lists and a
// zero timeout mean "unrestricted", matching config.toml's backward-compatible
// defaults.
type Policy struct {
	Disabled      map[string]bool
	AllowShell    []string
	DenyShell     []string
	FsPaths       []string
	Timeout       time.Duration
	AllowElevated bool
}

// PolicyFromValues builds a Policy from config.toml values. hubDisabled is the
// Hub-side NodeRecord.DisabledCaps list; the two sides are unioned, so either
// side disabling a capability wins. sys.info is always ignored.
func PolicyFromValues(v config.Values, hubDisabled []string) *Policy {
	disabledList := config.MergeDisabledCaps(v.DisabledCaps, hubDisabled)
	disabled := make(map[string]bool, len(disabledList))
	for _, name := range disabledList {
		if name == config.ProtectedCapSysInfo {
			continue
		}
		disabled[name] = true
	}
	timeout := time.Duration(v.ExecTimeoutSeconds) * time.Second
	if timeout < 0 {
		timeout = 0
	}
	return &Policy{
		Disabled:      disabled,
		AllowShell:    cleanList(v.ShellAllowlist, false),
		DenyShell:     cleanList(v.ShellDenylist, false),
		FsPaths:       cleanList(v.FsAllowPaths, true),
		Timeout:       timeout,
		AllowElevated: v.AllowElevated,
	}
}

// PolicyForDataDir loads <dataDir>/config.toml and builds its Policy. A missing
// or unreadable file yields an unrestricted policy: the invoker is not going to
// fail closed on a diagnostics path.
func PolicyForDataDir(dataDir string, hubDisabled []string) *Policy {
	if strings.TrimSpace(dataDir) == "" {
		return &Policy{}
	}
	values, err := config.Load(dataDir)
	if err != nil {
		return &Policy{}
	}
	return PolicyFromValues(values, hubDisabled)
}

func cleanList(list []string, trimSpace bool) []string {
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

var activePolicy atomic.Pointer[Policy]

// SetPolicy installs the process-wide policy used by Caps(). Node and hub
// update it from config.toml; tests reset it with SetPolicy(nil).
func SetPolicy(p *Policy) {
	activePolicy.Store(p)
}

// ActivePolicy returns the process-wide policy, or nil when none is installed.
func ActivePolicy() *Policy {
	return activePolicy.Load()
}

type policyContextKey struct{}

// WithPolicy attaches a policy to ctx. Run consults it before dispatching any
// capability and shellExec uses its Timeout as the per-call ceiling.
func WithPolicy(ctx context.Context, p *Policy) context.Context {
	return context.WithValue(ctx, policyContextKey{}, p)
}

func policyFromContext(ctx context.Context) *Policy {
	if ctx == nil {
		return nil
	}
	p, _ := ctx.Value(policyContextKey{}).(*Policy)
	return p
}

// AllowsCap reports whether a capability name may be advertised/executed.
// sys.info is always allowed.
func (p *Policy) AllowsCap(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || name == config.ProtectedCapSysInfo {
		return true
	}
	if p == nil || len(p.Disabled) == 0 {
		return true
	}
	if p.Disabled[name] {
		return false
	}
	if strings.HasPrefix(name, "process.") && p.Disabled["process.manage"] {
		return false
	}
	return true
}

// FilterCaps drops disabled capabilities, preserving the input order. It is
// used by the package-level Caps() when an active policy is installed.
func (p *Policy) FilterCaps(caps []string) []string {
	if p == nil || len(p.Disabled) == 0 {
		return append([]string(nil), caps...)
	}
	out := make([]string, 0, len(caps))
	for _, name := range caps {
		if p.AllowsCap(name) {
			out = append(out, name)
		}
	}
	return out
}

func disabledCapForAction(p *Policy, action string) string {
	if p == nil || len(p.Disabled) == 0 {
		return ""
	}
	if action == config.ProtectedCapSysInfo {
		return ""
	}
	if p.Disabled[action] {
		return action
	}
	if strings.HasPrefix(action, "process.") && p.Disabled["process.manage"] {
		return "process.manage"
	}
	return ""
}

// Check validates one invocation against the policy. It is called by Run before
// the capability implementation runs; callers can also use it directly.
func (p *Policy) Check(action string, params map[string]any) error {
	if p == nil {
		return nil
	}
	action = strings.TrimSpace(action)
	if action == "" {
		return nil
	}
	if disabled := disabledCapForAction(p, action); disabled != "" {
		return deniedf("capability %q is disabled by local policy", disabled)
	}

	switch action {
	case "shell.exec":
		command, _ := stringParam(params, "command")
		if elevated, _ := boolParam(params, "elevated"); elevated && !p.AllowElevated {
			return deniedf("elevated shell.exec is not allowed by local policy")
		}
		trimmed := strings.TrimSpace(command)
		for _, prefix := range p.DenyShell {
			if prefix == "" {
				continue
			}
			if strings.HasPrefix(trimmed, prefix) {
				return deniedf("command %q is denied by shell_denylist", trimmed)
			}
		}
		allowed := false
		hasAllow := false
		for _, prefix := range p.AllowShell {
			if prefix == "" {
				continue
			}
			hasAllow = true
			if strings.HasPrefix(trimmed, prefix) {
				allowed = true
				break
			}
		}
		if hasAllow && !allowed {
			return deniedf("command %q is not in shell_allowlist", trimmed)
		}
	case "fs.read", "fs.write", "fs.list":
		path, _ := stringParam(params, "path")
		if path == "" {
			if action == "fs.list" {
				path = "."
			} else {
				// fs.read/fs.write reject a missing path themselves.
				return nil
			}
		}
		hasRoot := false
		for _, root := range p.FsPaths {
			if root != "" {
				hasRoot = true
				break
			}
		}
		if !hasRoot {
			return nil
		}
		resolved, err := resolvePolicyPath(path)
		if err != nil {
			return deniedf("path %q is outside fs_allow_paths", path)
		}
		for _, root := range p.FsPaths {
			if root == "" {
				continue
			}
			resolvedRoot, rerr := resolvePolicyPath(root)
			if rerr != nil {
				resolvedRoot = filepath.Clean(root)
			}
			if pathWithin(resolved, resolvedRoot) {
				return nil
			}
		}
		return deniedf("path %q is outside fs_allow_paths", resolved)
	}
	return nil
}

func stringParam(params map[string]any, key string) (string, bool) {
	if params == nil {
		return "", false
	}
	value, ok := params[key]
	if !ok {
		return "", false
	}
	s, ok := value.(string)
	return s, ok
}

func boolParam(params map[string]any, key string) (bool, bool) {
	if params == nil {
		return false, false
	}
	value, ok := params[key]
	if !ok {
		return false, false
	}
	b, ok := value.(bool)
	return b, ok
}

// resolvePolicyPath turns a user-supplied path into an absolute path with all
// existing symlinks resolved. A path that does not exist yet (a new fs.write
// target) resolves its nearest existing ancestor and rejoins the remaining
// components, so a symlinked parent cannot be used to escape fs_allow_paths.
func resolvePolicyPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved), nil
	}
	cur := abs
	var suffix []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		suffix = append([]string{filepath.Base(cur)}, suffix...)
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{filepath.Clean(resolved)}, suffix...)
			return filepath.Clean(filepath.Join(parts...)), nil
		}
	}
	return abs, nil
}

// pathWithin reports whether path equals root or is a descendant of root.
// Component-boundary aware: /tmp/allow-other is outside /tmp/allow.
func pathWithin(path, root string) bool {
	path = filepath.Clean(path)
	root = filepath.Clean(root)
	if path == root {
		return true
	}
	sep := string(os.PathSeparator)
	prefix := root
	if !strings.HasSuffix(prefix, sep) {
		prefix += sep
	}
	if runtime.GOOS == "windows" {
		return strings.HasPrefix(strings.ToLower(path), strings.ToLower(prefix))
	}
	return strings.HasPrefix(path, prefix)
}

func decodeParamsMap(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var params map[string]any
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil
	}
	return params
}

// ResultLabel formats one invocation outcome for the local audit log. Policy
// denials are recorded as "denied: ..." because that is the audit trail
// operators need most.
func ResultLabel(res Result, err error) string {
	var denied *PolicyError
	if errors.As(err, &denied) {
		return "denied: " + denied.Error()
	}
	if err != nil {
		code := res.ExitCode
		if code == 0 {
			code = 1
		}
		return fmt.Sprintf("exit %d", code)
	}
	if res.ExitCode == 0 {
		return "ok"
	}
	return fmt.Sprintf("exit %d", res.ExitCode)
}

// policyTimeout returns the effective upper bound for one shell.exec call.
// A zero requested duration means the caller's default applies; a non-zero
// policy Timeout caps (or, for an unbounded PTY, supplies) the timeout.
func policyTimeout(ctx context.Context, requested time.Duration, defaultTimeout time.Duration) time.Duration {
	effective := requested
	if effective <= 0 {
		effective = defaultTimeout
	}
	if p := policyFromContext(ctx); p != nil && p.Timeout > 0 {
		if effective <= 0 || p.Timeout < effective {
			effective = p.Timeout
		}
	}
	return effective
}
