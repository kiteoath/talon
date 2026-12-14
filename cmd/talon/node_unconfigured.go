package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"talon/internal/config"
	"talon/internal/executor"
)

// unconfiguredLogLine is emitted exactly once when `talon node` starts without
// a usable hub/token and stays resident in the "待配置" state. It must not be
// repeated by the poll loop: the operator sees the tray state instead.
const unconfiguredLogLine = "talon node: 尚未配置 Hub 地址与令牌，请在设置界面填入（托盘图标 → 打开节点设置）"

// nodeConfigPollInterval is deliberately short. The tray contract promises
// that saving the connection page takes effect within 5 seconds, and the first
// stat must happen before that deadline even on a coarse mtime filesystem.
const nodeConfigPollInterval = 2 * time.Second

// nodeConfigSignature is the cheap change detector for config.toml. mtime alone
// is not enough: a same-second rewrite can share it on some filesystems, so the
// size is compared too.
type nodeConfigSignature struct {
	exists  bool
	modNano int64
	size    int64
}

func configSignature(dataDir string) nodeConfigSignature {
	info, err := os.Stat(config.Path(dataDir))
	if err != nil {
		return nodeConfigSignature{}
	}
	return nodeConfigSignature{
		exists:  true,
		modNano: info.ModTime().UnixNano(),
		size:    info.Size(),
	}
}

// awaitedNodeConfig is the effective configuration that ended the wait.
type awaitedNodeConfig struct {
	Hub    string
	Token  string
	Name   string
	Values config.Values
}

// waitForNodeConfiguration blocks until config.toml yields a usable hub plus
// token (or the CLI provided a pair code), or ctx is cancelled. It polls every
// nodeConfigPollInterval and reloads only after mtime/size changes, so an
// unconfigured node is quiet and cheap.
//
// CLI flags stay authoritative: explicitHub/explicitToken ignore the file.
// config.toml's pair_code is intentionally not consulted — pairing comes only
// from --pair or TALON_PAIR_CODE, matching the pre-existing behavior.
//
// The §12 same-machine gate is enforced for --hub and for config files that
// are already complete at process start (see runNode). A hub discovered by
// this loop is honored: the node is already resident and the operator just
// saved that address, so refusing it would leave an unfixable dead end until
// the next launch.
func waitForNodeConfiguration(
	ctx context.Context,
	dataDir string,
	explicitHub, explicitToken, explicitName bool,
	currentHub, currentToken, currentName, pairCode string,
) (awaitedNodeConfig, bool) {
	ticker := time.NewTicker(nodeConfigPollInterval)
	defer ticker.Stop()

	for {
		sig := configSignature(dataDir)
		values, err := config.Load(dataDir)
		if err == nil {
			if resolved, ok := resolveAwaitingNodeConfig(
				values, explicitHub, explicitToken, explicitName,
				currentHub, currentToken, currentName, pairCode,
			); ok {
				return resolved, true
			}
		}

		// Wait for config.toml to appear or change; this also keeps an
		// incomplete file from causing a reload every tick.
		for {
			select {
			case <-ctx.Done():
				return awaitedNodeConfig{}, false
			case <-ticker.C:
			}
			if configSignature(dataDir) != sig {
				break
			}
		}
	}
}

// resolveAwaitingNodeConfig applies CLI overrides to one loaded config file and
// reports whether it contains enough to start connecting.
func resolveAwaitingNodeConfig(
	values config.Values,
	explicitHub, explicitToken, explicitName bool,
	currentHub, currentToken, currentName, pairCode string,
) (awaitedNodeConfig, bool) {
	hub := strings.TrimSpace(values.Hub)
	token := strings.TrimSpace(values.Token)
	name := strings.TrimSpace(values.Name)
	if explicitHub || hub == "" {
		hub = currentHub
	}
	if explicitToken || token == "" {
		token = currentToken
	}
	if explicitName || name == "" {
		name = currentName
	}
	if hub == "" || (token == "" && pairCode == "") {
		return awaitedNodeConfig{}, false
	}
	return awaitedNodeConfig{Hub: hub, Token: token, Name: name, Values: values}, true
}

// waitForChangedCredentials blocks until config.toml yields credentials that
// differ from the pair the hub just rejected, or ctx is cancelled. It lets a
// node that started unconfigured stay in the tray after a mistyped token: the
// operator fixes the value in the settings window and the node retries without
// a restart. CLI-pinned values (--token) cannot change here, so such a node
// simply remains in the failed state until it is relaunched.
func waitForChangedCredentials(
	ctx context.Context,
	dataDir string,
	explicitHub, explicitToken, explicitName bool,
	rejectedHub, rejectedToken, currentName, pairCode string,
) (awaitedNodeConfig, bool) {
	ticker := time.NewTicker(nodeConfigPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return awaitedNodeConfig{}, false
		case <-ticker.C:
		}
		values, err := config.Load(dataDir)
		if err != nil {
			continue
		}
		resolved, ok := resolveAwaitingNodeConfig(
			values, explicitHub, explicitToken, explicitName,
			rejectedHub, rejectedToken, currentName, pairCode,
		)
		if !ok || (resolved.Hub == rejectedHub && resolved.Token == rejectedToken) {
			continue
		}
		return resolved, true
	}
}

// applyNodeBrowserSettings injects the config-backed browser choices into the
// process-level executor. It runs at startup and again when a configuration
// discovered by the poll loop replaces the empty startup values.
func applyNodeBrowserSettings(values config.Values, dataDir string) {
	executor.SetBrowserDefaults(values.BrowserExecutable, values.BrowserRuntime, dataDir)
	executor.SetBrowserSandbox(values.BrowserSandbox)
	executor.SetBrowserProfileDir(values.BrowserProfileDir)
	executor.SetBrowserProxy(values.BrowserProxy)
}

// applyNodePolicy installs the local capability policy into the process-wide
// executor so executor.Caps() omits disabled capabilities in the hello frame.
// Node invocations reload it on every call as well, so live capability
// switches apply on the next invocation without a restart.
func applyNodePolicy(values config.Values) {
	executor.SetPolicy(executor.PolicyFromValues(values, nil))
}

// applyNodeIdlePolicy installs idle_pause_minutes into the process-wide
// executor. Zero/negative disables the idle pause.
func applyNodeIdlePolicy(values config.Values) {
	executor.SetIdlePauseMinutes(values.IdlePauseMinutes)
	if minutes := config.NormalizeIdlePauseMinutes(values.IdlePauseMinutes); minutes > 0 {
		log.Printf("talon node: 空闲暂停已开启：%d 分钟无调用后暂停接受新调用（sys.info 可唤醒）", minutes)
	}
}

// waitStartupDelay sleeps for --delay before the node starts connecting. It
// honours cancellation so shutdown during a long delay is immediate.
func waitStartupDelay(ctx context.Context, seconds int) bool {
	if seconds <= 0 {
		return true
	}
	if seconds > config.MaxStartupDelaySeconds {
		seconds = config.MaxStartupDelaySeconds
	}
	log.Printf("talon node: 启动延迟 %d 秒", seconds)
	timer := time.NewTimer(time.Duration(seconds) * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// logCrashRestartPolicy records the startup-time interpretation of
// crash_restart. Platforms/mechanisms that cannot distinguish exit codes say so
// honestly and do not pretend to restart on failure.
func logCrashRestartPolicy(values config.Values, dataDir string) {
	if !values.CrashRestart {
		return
	}
	switch runtime.GOOS {
	case "windows":
		if _, err := os.Stat(filepath.Join(dataDir, "talon-node-supervisor.ps1")); err == nil {
			log.Printf("talon node: crash_restart 已开启：由自启守护脚本在非 0 退出时重启，退出码 0 时停止")
		} else {
			log.Printf("talon node: crash_restart 已开启，但未找到自启守护脚本；只有通过开机自启（守护脚本）启动时才会自动重启")
		}
	case "linux":
		if _, err := os.Stat("/run/systemd/system"); err == nil {
			log.Printf("talon node: crash_restart 已开启：systemd 单元使用 Restart=on-failure（正常退出不重启）")
		} else {
			log.Printf("talon node: crash_restart 已开启，但当前环境没有 systemd，当前平台不支持自动重启")
		}
	default:
		log.Printf("talon node: crash_restart 已开启，但当前平台不支持自动重启")
	}
}

// watchNodeConfigChanges surfaces hub/token edits made after the node started
// connecting. Live reconnection is deliberately out of scope for this change;
// instead of silently keeping the old endpoint, the node logs that a restart is
// needed. The watcher stops with ctx and never touches the connection.
func watchNodeConfigChanges(ctx context.Context, dataDir, hub, token, pairCode string) {
	sig := configSignature(dataDir)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		next := configSignature(dataDir)
		if next == sig {
			continue
		}
		sig = next
		values, err := config.Load(dataDir)
		if err != nil {
			continue
		}
		newHub := strings.TrimSpace(values.Hub)
		newToken := strings.TrimSpace(values.Token)
		if newHub == "" {
			newHub = hub
		}
		// In pair mode the node itself rewrites the token after the handshake;
		// that is not an operator edit and must not produce a restart notice.
		if pairCode != "" || newToken == "" {
			newToken = token
		}
		if newHub == hub && newToken == token {
			continue
		}
		hub, token = newHub, newToken
		log.Printf("talon node: config.toml changed (hub/token); restart the node to apply the new connection settings")
	}
}
