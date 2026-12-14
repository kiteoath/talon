//go:build windows

package tray

import (
	"log"
	"sync"
	"syscall"
	"time"

	"github.com/energye/systray"

	trayassets "talon/assets/tray"
)

var (
	stateMu       sync.Mutex
	trayStarted   bool
	trayRunning   bool
	trayQuitAsked bool
	trayThreadID  uint32
	trayLoopDone  chan struct{}
)

// Run blocks on the Windows message loop until Stop is called or the shell
// closes the icon. It is always called on the process's main goroutine; the
// business logic runs in its own goroutine.
//
// If Explorer is unavailable (Session 0, services) Run returns immediately
// instead of creating an icon. The caller must continue running the business
// logic in that case.
func Run(opts Options) {
	if opts.Snapshot == nil {
		return
	}
	if Disabled() {
		log.Printf("talon tray: TALON_NO_TRAY is set; continuing without a tray icon")
		return
	}
	if !shellWindowAvailable() {
		log.Printf("talon tray: Windows shell is unavailable; continuing without a tray icon")
		return
	}

	done := make(chan struct{})
	loopDone := make(chan struct{})
	var closeOnce sync.Once

	stateMu.Lock()
	trayRunning = true
	trayThreadID = currentThreadID()
	trayLoopDone = loopDone
	asked := trayQuitAsked
	stateMu.Unlock()
	if asked {
		go quitFallback(loopDone)
	}

	systray.Run(
		func() { onReady(opts, done) },
		func() { closeOnce.Do(func() { close(done) }) },
	)
	close(loopDone)
	// If the message loop returned without WM_DESTROY (GetMessage failure), the
	// refresh goroutine must still stop.
	closeOnce.Do(func() { close(done) })

	stateMu.Lock()
	trayStarted = false
	trayRunning = false
	trayLoopDone = nil
	stateMu.Unlock()
}

// Stop asks the tray event loop to exit. It is safe to call before Run has
// created the icon, from any goroutine, and more than once. It never exits the
// process: the caller still owns the business shutdown path.
func Stop() {
	stateMu.Lock()
	trayQuitAsked = true
	started := trayStarted
	running := trayRunning
	loopDone := trayLoopDone
	stateMu.Unlock()

	if started {
		systray.Quit()
	}
	if running && loopDone != nil {
		go quitFallback(loopDone)
	}
}

// quitFallback is the safety net for a partially initialized systray. When
// CreateWindowEx or Shell_NotifyIcon fails, systray.Run still enters
// GetMessage, so systray.Quit (which posts WM_CLOSE to a zero window) cannot
// end it. Posting WM_QUIT to the event-loop thread ends that loop without
// calling os.Exit and without touching the already-finished business cleanup.
func quitFallback(loopDone <-chan struct{}) {
	select {
	case <-loopDone:
		return
	case <-time.After(3 * time.Second):
	}

	stateMu.Lock()
	running := trayRunning
	threadID := trayThreadID
	stateMu.Unlock()
	if !running || threadID == 0 {
		return
	}
	user32 := syscall.NewLazyDLL("user32.dll")
	_, _, _ = user32.NewProc("PostThreadMessageW").Call(uintptr(threadID), 0x0012, 0, 0) // WM_QUIT
}

func currentThreadID() uint32 {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	id, _, _ := kernel32.NewProc("GetCurrentThreadId").Call()
	return uint32(id)
}

type menuRefs struct {
	title  *systray.MenuItem
	status *systray.MenuItem

	openConfig *systray.MenuItem
	restart    *systray.MenuItem
	dashboard  *systray.MenuItem
	logs       *systray.MenuItem
	exit       *systray.MenuItem

	icon      Icon
	tooltip   string
	titleTxt  string
	statusTxt string
	configTxt string
}

func onReady(opts Options, done <-chan struct{}) {
	view := opts.Snapshot()

	systray.SetIcon(iconBytes(view.Icon()))
	systray.SetTooltip(tooltipText(view.Tooltip()))

	refs := &menuRefs{
		icon:      view.Icon(),
		tooltip:   view.Tooltip(),
		titleTxt:  view.Title(),
		statusTxt: view.Status(),
	}
	refs.title = systray.AddMenuItem(refs.titleTxt, "Talon")
	refs.title.Disable()
	refs.status = systray.AddMenuItem(refs.statusTxt, "Talon status")
	refs.status.Disable()
	systray.AddSeparator()

	switch view.Kind {
	case Hub:
		if view.DashboardVisible() {
			refs.dashboard = systray.AddMenuItem("打开 Dashboard 页面", view.DashboardURL)
			refs.dashboard.Click(func() {
				runAction("open dashboard", opts.Actions.OnDashboard)
			})
		}
		// The hub management window. Same availability rule as the node
		// entry: disabled with a reason when talon-ui is missing.
		if opts.Actions.OnOpenConfig != nil {
			label := "打开管理界面"
			if !view.CanOpenConfig {
				label = "打开管理界面（未找到 talon-ui）"
			}
			refs.openConfig = systray.AddMenuItem(label, "talon-ui --role hub")
			if !view.CanOpenConfig {
				refs.openConfig.Disable()
			}
			refs.openConfig.Click(func() {
				runAction("open hub window", opts.Actions.OnOpenConfig)
			})
		}
	default:
		configLabel := view.OpenConfigLabel()
		if !view.CanOpenConfig {
			configLabel += "（未找到 talon-ui.exe）"
		}
		refs.configTxt = configLabel
		refs.openConfig = systray.AddMenuItem(configLabel, "talon-ui.exe --role node")
		if !view.CanOpenConfig {
			refs.openConfig.Disable()
		}
		refs.openConfig.Click(func() {
			runAction("open config window", opts.Actions.OnOpenConfig)
		})
		refs.restart = systray.AddMenuItem("重启节点", "由 restart 助手等待本进程退出后重新拉起")
		refs.restart.Click(func() {
			runAction("restart node", opts.Actions.OnRestart)
		})
	}

	refs.logs = systray.AddMenuItem("查看日志", "打开 <data-dir>/logs 的最新文件")
	refs.logs.Click(func() {
		runAction("open logs", opts.Actions.OnLogs)
	})

	systray.AddSeparator()
	refs.exit = systray.AddMenuItem("退出", "优雅关闭后退出进程")
	refs.exit.Click(func() {
		if opts.Actions.OnExit != nil {
			opts.Actions.OnExit()
		}
	})

	systray.SetOnClick(func(menu systray.IMenu) {
		current := opts.Snapshot()
		switch current.Kind {
		case Hub:
			if current.DashboardVisible() && opts.Actions.OnDashboard != nil {
				runAction("open dashboard", opts.Actions.OnDashboard)
				return
			}
			if current.CanOpenConfig && opts.Actions.OnOpenConfig != nil {
				runAction("open hub window", opts.Actions.OnOpenConfig)
				return
			}
		default:
			if current.CanOpenConfig && opts.Actions.OnOpenConfig != nil {
				runAction("open config window", opts.Actions.OnOpenConfig)
				return
			}
		}
		_ = menu.ShowMenu()
	})

	stateMu.Lock()
	trayStarted = true
	asked := trayQuitAsked
	stateMu.Unlock()

	if asked {
		systray.Quit()
		return
	}

	interval := 2 * time.Second
	if view.Kind == Hub {
		interval = 5 * time.Second
	}
	go refreshLoop(opts, refs, done, interval)
}

func refreshLoop(opts Options, refs *menuRefs, done <-chan struct{}, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			applyView(opts.Snapshot(), refs)
		}
	}
}

func applyView(view View, refs *menuRefs) {
	if icon := view.Icon(); icon != refs.icon {
		systray.SetIcon(iconBytes(icon))
		refs.icon = icon
	}
	if tooltip := view.Tooltip(); tooltip != refs.tooltip {
		systray.SetTooltip(tooltipText(tooltip))
		refs.tooltip = tooltip
	}
	if title := view.Title(); title != refs.titleTxt {
		refs.title.SetTitle(title)
		refs.titleTxt = title
	}
	if status := view.Status(); status != refs.statusTxt {
		refs.status.SetTitle(status)
		refs.statusTxt = status
	}
	// The hub label is fixed at creation; only the node menu follows the
	// unconfigured -> connecting transition.
	if refs.openConfig != nil && view.Kind != Hub {
		label := view.OpenConfigLabel()
		if !view.CanOpenConfig {
			label += "（未找到 talon-ui.exe）"
		}
		if label != refs.configTxt {
			refs.openConfig.SetTitle(label)
			refs.configTxt = label
		}
	}
}

func iconBytes(icon Icon) []byte {
	switch icon {
	case IconConnected:
		return trayassets.Connected
	case IconError:
		return trayassets.Error
	default:
		return trayassets.Connecting
	}
}

// tooltipText keeps the NOTIFYICONDATA tip within its 128 UTF-16 unit buffer
// (the last unit must remain NUL). Long hub URLs are cut at a rune boundary.
func tooltipText(s string) string {
	const max = 120
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max-1]) + "…"
}

func runAction(name string, fn func() error) {
	if fn == nil {
		log.Printf("talon tray: %s is unavailable", name)
		return
	}
	if err := fn(); err != nil {
		log.Printf("talon tray: %s failed: %v", name, err)
	}
}

// shellWindowAvailable distinguishes an interactive Explorer session from
// Session 0. Shell_NotifyIcon cannot add an icon without the shell, and
// systray.Run would otherwise sit in a message loop that has no icon to show.
func shellWindowAvailable() bool {
	user32 := syscall.NewLazyDLL("user32.dll")
	h, _, _ := user32.NewProc("GetShellWindow").Call()
	return h != 0
}
