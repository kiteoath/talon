//go:build linux

// StatusNotifierItem (org.kde.StatusNotifierItem) backend. Rendered natively by
// KDE Plasma, GNOME with the AppIndicator extension (Ubuntu ships and enables
// it), Cinnamon, MATE and LXQt.
package tray

import (
	"log"
	"os"
	"sync"
	"time"

	"github.com/gogpu/systray"
)

var (
	sniMu       sync.Mutex
	sniInstance *systray.SystemTray
	sniQuit     bool
)

// menuRefs keeps the mutable menu rows so the poll loop can refresh labels
// in place instead of rebuilding the exported dbusmenu tree.
type menuRefs struct {
	title     *systray.MenuItem
	status    *systray.MenuItem
	dashboard *systray.MenuItem
	openUI    *systray.MenuItem
	openLabel string
}

// runSNI blocks on the StatusNotifierItem loop until Stop is called.
func runSNI(opts Options) {
	if opts.Snapshot == nil {
		return
	}
	if addr := sessionBusAddress(); addr == "" {
		log.Printf("talon tray: no D-Bus session bus; continuing without a tray icon")
		return
	} else {
		// gogpu/systray connects through godbus, which reads this variable.
		// Fill it in when the process inherited no DBus environment (nohup,
		// systemd unit, scheduled task).
		if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
			os.Setenv("DBUS_SESSION_BUS_ADDRESS", addr)
		}
	}

	view := opts.Snapshot()
	t := systray.New()
	t.SetAppName("Talon")
	t.SetIcon(iconPNG(view.Icon()))
	t.SetTooltip(view.Tooltip())

	menu := systray.NewMenu()
	refs := &menuRefs{}
	refs.title = menu.Add(view.Title(), nil)
	refs.title.SetDisabled(true)
	refs.status = menu.Add(view.Status(), nil)
	refs.status.SetDisabled(true)
	menu.AddSeparator()

	if view.Kind == Hub && view.DashboardVisible() && opts.Actions.OnDashboard != nil {
		refs.dashboard = menu.Add("打开 Dashboard 页面", func() {
			if err := opts.Actions.OnDashboard(); err != nil {
				log.Printf("talon tray: open dashboard: %v", err)
			}
		})
	}
	if opts.Actions.OnOpenConfig != nil {
		label := view.OpenConfigLabel()
		if !view.CanOpenConfig {
			label += "（未找到 talon-ui）"
		}
		refs.openUI = menu.Add(label, func() {
			if err := opts.Actions.OnOpenConfig(); err != nil {
				log.Printf("talon tray: open config: %v", err)
			}
		})
		refs.openUI.SetDisabled(!view.CanOpenConfig)
		refs.openLabel = label
	}
	if opts.Actions.OnRestart != nil {
		menu.Add("重启节点", func() {
			if err := opts.Actions.OnRestart(); err != nil {
				log.Printf("talon tray: restart: %v", err)
			}
		})
	}
	if opts.Actions.OnLogs != nil {
		menu.Add("查看日志", func() {
			if err := opts.Actions.OnLogs(); err != nil {
				log.Printf("talon tray: open logs: %v", err)
			}
		})
	}
	menu.AddSeparator()
	if opts.Actions.OnExit != nil {
		menu.Add("退出", func() { opts.Actions.OnExit() })
	}
	t.SetMenu(menu)
	// gogpu/systray starts the SNI item in "Passive" status, which hosts render
	// as a hidden icon. Show() flips it to "Active" and emits NewStatus.
	t.Show()

	sniMu.Lock()
	sniInstance = t
	asked := sniQuit
	sniMu.Unlock()
	if asked {
		t.Remove()
		return
	}

	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				applyView(t, refs, opts.Snapshot())
			}
		}
	}()

	err := t.Run()
	close(stop)
	<-done
	if err != nil {
		log.Printf("talon tray: SNI loop ended: %v", err)
	}

	sniMu.Lock()
	sniInstance = nil
	sniMu.Unlock()
}

// applyView refreshes icon, tooltip and the dynamic menu rows.
func applyView(t *systray.SystemTray, refs *menuRefs, v View) {
	t.SetIcon(iconPNG(v.Icon()))
	t.SetTooltip(v.Tooltip())
	if refs.title != nil {
		refs.title.SetLabel(v.Title())
	}
	if refs.status != nil {
		refs.status.SetLabel(v.Status())
	}
	// The hub label stays as created; only the node menu follows the
	// unconfigured -> connecting transition.
	if refs.openUI != nil && v.Kind != Hub {
		label := v.OpenConfigLabel()
		if !v.CanOpenConfig {
			label += "（未找到 talon-ui）"
		}
		if label != refs.openLabel {
			refs.openUI.SetLabel(label)
			refs.openLabel = label
		}
	}
	if refs.openUI != nil {
		refs.openUI.SetDisabled(!v.CanOpenConfig)
	}
}

// stopSNI asks the SNI loop to exit.
func stopSNI() {
	sniMu.Lock()
	sniQuit = true
	inst := sniInstance
	sniMu.Unlock()
	if inst != nil {
		inst.Remove()
	}
}
