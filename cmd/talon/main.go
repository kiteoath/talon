// Command talon is the single binary that runs as a hub, a node, or a
// diagnostic.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"talon/internal/audit"
	"talon/internal/config"
	"talon/internal/executor"
	"talon/internal/hub"
	"talon/internal/logging"
	"talon/internal/node"
	"talon/internal/protocol"
	"talon/internal/tray"
)

func main() {
	initConsole()
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "hub":
		if code := runHub(os.Args[2:]); code != 0 {
			os.Exit(code)
		}
	case "node":
		if code := runNode(os.Args[2:]); code != 0 {
			os.Exit(code)
		}
	case "pair":
		runPair(os.Args[2:])
	case "cua":
		if code := runCUA(os.Args[2:]); code != 0 {
			os.Exit(code)
		}
	case "browser":
		if code := runBrowser(os.Args[2:]); code != 0 {
			os.Exit(code)
		}
	case "exec":
		if code := runExec(os.Args[2:]); code != 0 {
			os.Exit(code)
		}
	case "mcp":
		if code := runMCP(os.Args[2:]); code != 0 {
			os.Exit(code)
		}
	case "doctor":
		runDoctor(os.Args[2:])
	case "ui":
		runUI(os.Args[2:])
	case "restart":
		runRestart(os.Args[2:])
	case "update":
		if code := runUpdate(os.Args[2:]); code != 0 {
			os.Exit(code)
		}
	case "version", "-v", "--version":
		// Print the same banner as usage(), but only to stdout and without the
		// unknown-command line: $(talon --version) and `2>&1` must stay clean.
		fmt.Printf("Talon %s (protocol %d)\n", protocol.Version, protocol.Protocol)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "talon: unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `Talon %s (protocol %d)

Usage:
  talon version | --version | -v    print the version (stdout only)
  talon hub  [--port 18790] [--data-dir <path>] [--hub-token <string>]
             [--fail-threshold 5] [--fail-window 5m] [--lockout 15m]
             [--trusted-proxies 127.0.0.1] [--public-url <url>]
             [--max-output-bytes 67108864] [--max-connections 256]
  talon node [--hub ws://host:port/hub] [--token <string> | --pair <code>]
             [--data-dir <path>] [--name <string>] [--allow-local-hub] [--delay 0-300]
  talon pair [--data-dir <hub-data-dir>] [--port <port>] [--name <remark>]
  talon cua status [--data-dir <path>] [--cua-driver <path>]
  talon cua daemon start|stop
  talon cua daemon autostart on|off|status
  talon cua update check
  talon browser status|ensure|check|list [--data-dir <path>]
  talon exec   [--hub <url>] [--token <tok>] [--data-dir <path>] [--session <name>]
               [--host <id>] (--command <cmd> | --command -) [--cwd <path>]
               [--timeout 30s] [--json] [--stream]
  talon mcp    [--hub <url>] [--token <tok> | $TALON_HUB_TOKEN] [--data-dir <path>]
               [--session <name>] [--disable <csv>] [--timeout <ms>]
               [--max-output <bytes>] [--http <loopback addr>]
  talon doctor [--data-dir <path>]
  talon ui     [--role node|hub] [--data-dir <path>]
  talon restart [--data-dir <path>]
  talon update [--check] [--force] [--data-dir <path>] [--mirror github|atomgit] [--base <url>]

Configuration lives in <data-dir>/config.toml and logs in
<data-dir>/logs/talon-YYYYMMDD.log. Command-line flags override config.toml and
are written back. Management API listens on 127.0.0.1 only; /health needs no
token. The node token is generated on the hub's first start and can be reset
with POST /admin/token/reset.
`, protocol.Version, protocol.Protocol)
}

func runHub(args []string) int {
	fs := flag.NewFlagSet("hub", flag.ExitOnError)
	port := fs.Int("port", 18790, "management API port (bound to 127.0.0.1)")
	dataDir := fs.String("data-dir", "", "data directory (default: directory of talon.exe)")
	hubToken := fs.String("hub-token", "", "optional pinned bearer token for the management API")
	publicURL := fs.String("public-url", "", "public hub URL (accepted for compatibility; unused)")
	failThreshold := fs.Int("fail-threshold", 5, "failed token attempts within the window before banning an IP")
	failWindow := fs.Duration("fail-window", 5*time.Minute, "sliding window for failed token attempts")
	lockout := fs.Duration("lockout", 15*time.Minute, "how long a banned IP is refused")
	trustedProxies := fs.String("trusted-proxies", "127.0.0.1", "comma-separated peers allowed to set X-Forwarded-For")
	maxOutputBytes := fs.Int64("max-output-bytes", 64<<20, "max decoded stdout+stderr bytes per /invoke or /invoke/stream (<=0: unlimited)")
	maxConnections := fs.Int("max-connections", 256, "max concurrent /hub WebSocket connections (<=0: unlimited)")
	_ = fs.Parse(args)
	_ = *publicURL

	if *dataDir == "" {
		*dataDir = defaultDataDir()
	}
	if err := os.MkdirAll(*dataDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "talon hub: cannot create data dir: %v\n", err)
		os.Exit(1)
	}
	executor.ConfigureCUA(*dataDir, "")
	defer executor.CloseCUA()
	closeLog, err := logging.Setup(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon hub: cannot open log file (continuing without file logging): %v\n", err)
		closeLog = func() {}
	}
	defer closeLog()

	values, err := config.Load(*dataDir)
	if err != nil {
		log.Printf("talon hub: cannot read config.toml, regenerating: %v", err)
	}
	// The hub's built-in local node executes browser.cdp in this same process;
	// inject the browser selection before any /invoke can arrive.
	executor.SetBrowserDefaults(values.BrowserExecutable, values.BrowserRuntime, *dataDir)
	executor.SetBrowserSandbox(values.BrowserSandbox)
	executor.SetBrowserProfileDir(values.BrowserProfileDir)
	executor.SetBrowserProxy(values.BrowserProxy)
	nodeToken := values.NodeToken
	if nodeToken == "" {
		nodeToken, err = config.GenerateToken()
		if err != nil {
			log.Printf("talon hub: cannot generate node token: %v", err)
			os.Exit(1)
		}
		log.Printf("talon hub: generated a new node token")
	}
	if err := config.SaveHub(*dataDir, nodeToken); err != nil {
		log.Printf("talon hub: cannot write config.toml: %v", err)
		os.Exit(1)
	}

	adminPinned := strings.TrimSpace(*hubToken) != ""
	adminToken := nodeToken
	if adminPinned {
		adminToken = *hubToken
	}

	var proxies []string
	for _, p := range strings.Split(*trustedProxies, ",") {
		if p = strings.TrimSpace(p); p != "" {
			proxies = append(proxies, p)
		}
	}

	if *failThreshold <= 0 {
		fmt.Fprintln(os.Stderr, "talon hub: --fail-threshold must be positive")
		os.Exit(2)
	}
	if *failWindow <= 0 || *lockout <= 0 {
		fmt.Fprintln(os.Stderr, "talon hub: --fail-window and --lockout must be positive")
		os.Exit(2)
	}

	ctx, cancel := signalContext()
	defer cancel()
	audit.StartPruner(ctx, *dataDir, audit.RetentionDays)
	executor.SetPolicy(executor.PolicyFromValues(values, nil))

	store := tray.NewStore(tray.View{
		Kind:         tray.Hub,
		Addr:         fmt.Sprintf(":%d", *port),
		State:        tray.Connecting,
		DashboardURL: values.DashboardURL,
		// The hub window needs the same talon-ui binary as the node window;
		// probing here keeps the menu item disabled instead of silently dead.
		CanOpenConfig: canOpenUIWindow(),
	})
	h := hub.New(hub.Config{
		Port:           *port,
		DataDir:        *dataDir,
		NodeToken:      nodeToken,
		AdminToken:     adminToken,
		AdminPinned:    adminPinned,
		FailThreshold:  *failThreshold,
		FailWindow:     *failWindow,
		Lockout:        *lockout,
		TrustedProxy:   proxies,
		MaxOutputBytes: *maxOutputBytes,
		MaxConnections: *maxConnections,
		OnListening: func(addr string) {
			store.Update(func(v *tray.View) {
				v.State = tray.Connected
				v.Detail = ""
				if _, actualPort, err := net.SplitHostPort(addr); err == nil {
					v.Addr = ":" + actualPort
				}
			})
		},
	})
	business := func() error {
		err := h.Run(ctx)
		if err != nil {
			store.Update(func(v *tray.View) {
				v.State = tray.Failed
				v.Detail = err.Error()
			})
		}
		return err
	}
	snapshot := func() tray.View {
		v := store.Snapshot()
		if v.State == tray.Connected {
			v.Online, v.Total = h.Snapshot()
		}
		return v
	}
	err = runBusinessWithTray(business, snapshot, tray.Actions{
		OnDashboard:  func() error { return openDashboard(values.DashboardURL) },
		OnOpenConfig: func() error { return launchHubConfigWindow(*dataDir) },
		OnLogs:       func() error { return openTrayLogs(*dataDir) },
		OnExit:       cancel,
	})
	if err != nil {
		log.Printf("talon hub: %v", err)
		return 1
	}
	return 0
}

// nodeSignalContext is signalContext in production. Tests replace it so
// runNode can be cancelled without delivering a real process signal.
var nodeSignalContext = signalContext

func runNode(args []string) int {
	fs := flag.NewFlagSet("node", flag.ExitOnError)
	hubURL := fs.String("hub", "", "hub WebSocket URL, e.g. ws://host:18790/hub")
	token := fs.String("token", "", "node token")
	pair := fs.String("pair", "", "one-time pair code (or set TALON_PAIR_CODE)")
	dataDir := fs.String("data-dir", "", "data directory (default: directory of talon.exe)")
	name := fs.String("name", "", "node name (default: hostname)")
	allowLocalHub := fs.Bool("allow-local-hub", false, "allow a node on the same machine as its hub")
	delay := fs.Int("delay", 0, "startup delay in seconds (0-300)")
	_ = fs.Parse(args)

	if *delay < 0 || *delay > config.MaxStartupDelaySeconds {
		fmt.Fprintf(os.Stderr, "talon node: --delay must be between 0 and %d seconds\n", config.MaxStartupDelaySeconds)
		return 2
	}

	set := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })

	if *dataDir == "" {
		*dataDir = defaultDataDir()
	}

	// Resolve config-backed values before creating anything: the same-machine
	// gate must run before a connection (or reconnect loop) can start.
	values, err := config.Load(*dataDir)
	if err != nil {
		log.Printf("talon node: cannot read config.toml: %v", err)
	}
	// browser.cdp launch/ensure resolve their defaults from this process-level
	// injection; executor never reads config.toml itself.
	applyNodeBrowserSettings(values, *dataDir)
	applyNodePolicy(values)
	applyNodeIdlePolicy(values)
	if !set["hub"] && values.Hub != "" {
		*hubURL = values.Hub
	}
	if !set["token"] && values.Token != "" {
		*token = values.Token
	}
	if !set["name"] && values.Name != "" {
		*name = values.Name
	}
	if *name == "" {
		*name, _ = os.Hostname()
	}
	pairCode := strings.TrimSpace(*pair)
	if pairCode == "" {
		pairCode = strings.TrimSpace(os.Getenv("TALON_PAIR_CODE"))
	}

	hub, nodeToken, nodeName := *hubURL, *token, *name
	// A complete configuration connects immediately; anything else enters the
	// resident "待配置" state and waits for config.toml to be filled in.
	configured := hub != "" && (nodeToken != "" || pairCode != "")
	if !*allowLocalHub && isLoopbackHub(hub) && (configured || set["hub"]) {
		// PROTOCOL.md §12: a hub on this machine already has the built-in local
		// node. `--hub` is always gated, and so is a config file that is
		// already complete at startup. A hub discovered later by the resident
		// wait loop is honored instead (with a warning), otherwise saving a
		// local address in the settings window could never take effect.
		fmt.Fprintln(os.Stderr, localHubRefusal)
		return 2
	}

	if err := os.MkdirAll(*dataDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "talon node: cannot create data dir: %v\n", err)
		return 1
	}
	executor.ConfigureCUA(*dataDir, "")
	defer executor.CloseCUA()
	closeLog, err := logging.Setup(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon node: cannot open log file (continuing without file logging): %v\n", err)
		closeLog = func() {}
	}
	defer closeLog()

	if !configured {
		// Exactly once: the poll loop must not turn this into a log flood.
		log.Print(unconfiguredLogLine)
	}
	logCrashRestartPolicy(values, *dataDir)

	ctx, cancel := nodeSignalContext()
	defer cancel()
	audit.StartPruner(ctx, *dataDir, audit.RetentionDays)

	_, uiErr := findUIBinary()
	initialState := tray.Connecting
	if !configured {
		initialState = tray.Unconfigured
	}
	store := tray.NewStore(tray.View{
		Kind:          tray.Node,
		Name:          nodeName,
		HubURL:        hub,
		Capabilities:  len(executor.Caps()),
		CanOpenConfig: uiErr == nil,
		State:         initialState,
	})
	var restartRequested atomic.Bool
	if values.AutoCheckUpdate {
		go autoCheckUpdate(ctx, *dataDir, values, store)
	}

	business := func() error {
		if !waitStartupDelay(ctx, *delay) {
			return nil
		}
		// A node that was already configured when it started keeps the legacy
		// "rejected token is terminal" behavior. A node that became configured
		// while resident must not lose its tray over a typo: it waits for the
		// operator to edit config.toml and retries automatically.
		wasUnconfigured := !configured
		watcherStarted := false
		for {
			if !configured {
				next, ok := waitForNodeConfiguration(
					ctx, *dataDir,
					set["hub"], set["token"], set["name"],
					hub, nodeToken, nodeName, pairCode,
				)
				if !ok {
					return nil
				}
				hub, nodeToken, nodeName = next.Hub, next.Token, next.Name
				values = next.Values
				applyNodeBrowserSettings(values, *dataDir)
				applyNodePolicy(values)
				applyNodeIdlePolicy(values)
				configured = true
				store.Update(func(v *tray.View) {
					v.State = tray.Connecting
					v.HubURL = hub
					v.Name = nodeName
					v.Detail = ""
				})
				if !*allowLocalHub && isLoopbackHub(hub) {
					log.Printf("talon node: 配置的 Hub 在本机（%s）；hub 自带 local 节点，通常不需要再跑 node", hub)
				}
				log.Printf("talon node: 检测到 Hub 配置，正在连接 %s", hub)
			}

			// A node without a persisted identity falls back to the
			// hub-derived id. It must keep running: an unwritable config.toml
			// is not fatal.
			nodeID, idErr := config.EnsureNodeID(*dataDir)
			if idErr != nil {
				log.Printf("talon node: cannot persist node_id (%v); starting with the derived identity", idErr)
			}
			if err := config.SaveNode(*dataDir, config.Values{
				Hub: hub, Token: nodeToken, Name: nodeName, NodeID: nodeID,
				StartMinimized:    values.StartMinimized,
				BrowserExecutable: values.BrowserExecutable,
				BrowserProfileDir: values.BrowserProfileDir,
				BrowserRuntime:    values.BrowserRuntime,
			}); err != nil {
				log.Printf("talon node: cannot write config.toml: %v", err)
			}
			if values.StartMinimized {
				minimizeConsole()
			}

			if pairCode != "" {
				fmt.Printf("talon node %q connecting to %s with a one-time pair code\n", nodeName, hub)
			} else {
				fmt.Printf("talon node %q connecting to %s\n", nodeName, hub)
			}

			cfg := node.Config{
				HubURL:        hub,
				Token:         nodeToken,
				PairCode:      pairCode,
				Name:          nodeName,
				NodeID:        nodeID,
				DataDir:       *dataDir,
				Tags:          values.Tags,
				HubProxy:      values.HubProxy,
				TLSMode:       values.TLSMode,
				TLSPin:        values.TLSPin,
				AutoReconnect: values.AutoReconnect,
				OnStatus: func(connected bool, err error) {
					if connected && !watcherStarted {
						watcherStarted = true
						go watchNodeConfigChanges(ctx, *dataDir, hub, nodeToken, pairCode)
					}
					store.Update(func(v *tray.View) {
						switch {
						case err != nil && errors.Is(err, node.ErrAuth):
							v.State = tray.Failed
							v.Detail = "令牌被拒"
						case connected:
							v.State = tray.Connected
							v.Detail = ""
						default:
							// Startup and ordinary network failures both mean
							// the node is retrying. Only a rejected credential
							// is terminal for a preconfigured node.
							v.State = tray.Connecting
							v.Detail = ""
						}
					})
				},
			}
			err = node.Run(ctx, cfg)
			if err == nil || !wasUnconfigured || pairCode != "" || !errors.Is(err, node.ErrAuth) {
				return err
			}

			log.Printf("talon node: 令牌被拒；保留托盘，等待 config.toml 中的连接设置变更后自动重试")
			store.Update(func(v *tray.View) {
				v.State = tray.Failed
				v.Detail = "令牌被拒"
			})
			next, ok := waitForChangedCredentials(
				ctx, *dataDir,
				set["hub"], set["token"], set["name"],
				hub, nodeToken, nodeName, pairCode,
			)
			if !ok {
				return nil
			}
			hub, nodeToken, nodeName = next.Hub, next.Token, next.Name
			values = next.Values
			applyNodeBrowserSettings(values, *dataDir)
			applyNodePolicy(values)
			applyNodeIdlePolicy(values)
			store.Update(func(v *tray.View) {
				v.State = tray.Connecting
				v.HubURL = hub
				v.Name = nodeName
				v.Detail = ""
			})
			log.Printf("talon node: 检测到新的连接设置，正在重试 %s", hub)
		}
	}

	err = runBusinessWithTray(business, store.Snapshot, tray.Actions{
		OnOpenConfig: func() error { return launchConfigWindow(*dataDir) },
		OnRestart: func() error {
			if err := spawnRestartHelper(*dataDir); err != nil {
				return err
			}
			restartRequested.Store(true)
			cancel()
			return nil
		},
		OnLogs: func() error { return openTrayLogs(*dataDir) },
		OnExit: cancel,
	})
	if err != nil {
		if errors.Is(err, node.ErrAuth) {
			fmt.Fprintln(os.Stderr, "talon node: authentication rejected by hub; check the token (not retrying)")
			return 1
		}
		log.Printf("talon node: %v", err)
		return 1
	}
	if restartRequested.Load() {
		// The detached `talon restart` helper is waiting on this PID. Exit 75
		// also tells a wrapper/scheduled task that a relaunch is requested.
		log.Printf("talon node: restart requested; exiting with code 75 for the restart helper")
		return 75
	}
	return 0
}

func runDoctor(args []string) {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	dataDir := fs.String("data-dir", "", "data directory (default: directory of talon.exe)")
	_ = fs.Parse(args)
	if *dataDir == "" {
		*dataDir = defaultDataDir()
	}
	fmt.Printf("talon %s (protocol %d)\n", protocol.Version, protocol.Protocol)
	fmt.Printf("platform: %s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Printf("capabilities: %v\n", executor.Caps())

	probe := filepath.Join(*dataDir, ".talon-write-test")
	if err := os.MkdirAll(*dataDir, 0o755); err != nil {
		fmt.Printf("data-dir: NOT WRITABLE (%v)\n", err)
		return
	}
	if err := os.WriteFile(probe, []byte("ok"), 0o600); err != nil {
		fmt.Printf("data-dir: NOT WRITABLE (%v)\n", err)
		return
	}
	_ = os.Remove(probe)
	fmt.Printf("data-dir: writable (%s)\n", *dataDir)

	// An unconfigured node is a supported state now: point the operator at the
	// tray entry instead of failing the diagnostic.
	values, cfgErr := config.Load(*dataDir)
	if cfgErr != nil {
		fmt.Printf("[!] 无法读取 config.toml：%v\n    config.toml: %s\n", cfgErr, config.Path(*dataDir))
	} else if strings.TrimSpace(values.Hub) == "" || strings.TrimSpace(values.Token) == "" {
		fmt.Printf("[!] 尚未配置 Hub：请在托盘图标右键 → 打开节点设置，填入 Hub 地址与配对码/令牌\n    config.toml: %s\n", config.Path(*dataDir))
	}
	mirrorLine, mirrorWarning := config.UpdateMirrorDoctor(values.UpdateMirror)
	if mirrorWarning != "" {
		fmt.Println(mirrorWarning)
	}
	fmt.Println(mirrorLine)

	info := executor.Collect()
	fmt.Printf("hostname: %s, cpus: %d, memory: %d/%d bytes, volumes: %d, processes: %d\n",
		info.Hostname, info.CPU.Cores, info.Mem.UsedBytes, info.Mem.TotalBytes,
		len(info.Disk), len(info.Processes))
}

func defaultDataDir() string {
	if exe, err := os.Executable(); err == nil {
		return filepath.Dir(exe)
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "."
}

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}
