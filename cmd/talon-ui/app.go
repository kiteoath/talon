package main

import (
	"context"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"talon/internal/config"
	"talon/internal/executor"
	"talon/internal/ui"
)

// App is the thin binding layer between the Wails frontend and internal/ui.
// It deliberately contains no business logic: every method forwards to Core
// (node role) or Hub (hub role).
type App struct {
	core     *ui.Core
	hub      *ui.Hub
	instance *instanceLock

	ctx context.Context
}

func newApp(core *ui.Core) *App {
	// Read the profile directory once at startup so the UI process has the same
	// browser defaults as the node it configures. GetBrowserSettings refreshes
	// them after a save.
	if values, err := config.Load(core.DataDir); err == nil {
		executor.SetBrowserProfileDir(values.BrowserProfileDir)
		executor.SetBrowserProxy(values.BrowserProxy)
	}
	return &App{core: core, hub: ui.NewHub(core)}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	if a.instance != nil {
		go a.instance.watch(a.activate)
	}
}

// activate restores and focuses the window when a second instance starts.
func (a *App) activate() {
	ctx := a.ctx
	if ctx == nil {
		return
	}
	runtime.WindowUnminimise(ctx)
	runtime.WindowShow(ctx)
	focusWindow()
}

// Role reports "node" or "hub" so the stage-2 frontend can pick its navigation.
func (a *App) Role() string { return a.core.Role }

// --- overview / connection -------------------------------------------------

func (a *App) GetOverview() ui.Overview { return a.core.GetOverview() }

func (a *App) GetConnection() ui.Connection { return a.core.GetConnection() }

func (a *App) SaveConnection(hub, token, name string) ui.SaveResult {
	return a.core.SaveConnection(hub, token, name)
}

func (a *App) TestConnection(hub, token string) ui.TestResult {
	return a.core.TestConnection(hub, token)
}

func (a *App) PairWithCode(hub, code, name string) ui.PairResult {
	return a.core.PairWithCode(hub, code, name)
}

// --- capabilities / startup ------------------------------------------------

func (a *App) GetCapabilities() []ui.Capability { return a.core.GetCapabilities() }

func (a *App) GetStartup() ui.StartupInfo { return a.core.GetStartup() }

func (a *App) SetAutostart(enabled bool) ui.StartupInfo {
	return a.core.SetAutostart(enabled)
}

func (a *App) SetStartMinimized(enabled bool) ui.StartupInfo {
	return a.core.SetStartMinimized(enabled)
}

// --- version / logs --------------------------------------------------------

func (a *App) GetVersion() ui.VersionInfo { return a.core.GetVersion() }

func (a *App) GetLogs() ui.LogInfo { return a.core.GetLogs() }

func (a *App) OpenLogFolder() ui.ActionResult { return a.core.OpenLogFolder() }

func (a *App) OpenDataFolder() ui.ActionResult { return a.core.OpenDataFolder() }

// --- updates ---------------------------------------------------------------

func (a *App) CheckUpdate() ui.UpdateInfo { return a.core.CheckUpdate() }

func (a *App) ApplyUpdate(confirm bool) ui.UpdateResult { return a.core.ApplyUpdate(confirm) }

// --- browser settings ------------------------------------------------------

func (a *App) GetBrowserSettings() ui.BrowserSettings { return a.core.GetBrowserSettings() }

func (a *App) SaveBrowserSettings(executable, runtime, profileDir, proxy string) ui.BrowserSettings {
	return a.core.SaveBrowserSettings(executable, runtime, profileDir, proxy)
}

func (a *App) EnsureBrowserRuntime(runtime string) ui.ActionResult {
	return a.core.EnsureBrowserRuntime(runtime)
}

func (a *App) CheckBrowserUpdates() ui.BrowserUpdateCheck {
	return a.core.CheckBrowserUpdates()
}

// --- update source (mirror) ------------------------------------------------

func (a *App) GetUpdateMirror() ui.UpdateMirrorInfo { return a.core.GetUpdateMirror() }

func (a *App) SaveUpdateMirror(name string) ui.UpdateMirrorInfo {
	return a.core.SaveUpdateMirror(name)
}

// --- cua-driver plugin -----------------------------------------------------

func (a *App) GetCuaStatus() ui.CuaStatus { return a.core.GetCuaStatus() }

func (a *App) StartCuaDaemon() ui.ActionResult { return a.core.StartCuaDaemon() }

func (a *App) StopCuaDaemon() ui.ActionResult { return a.core.StopCuaDaemon() }

func (a *App) SetCuaAutostart(enabled bool) ui.CuaStatus { return a.core.SetCuaAutostart(enabled) }

func (a *App) CheckCuaUpdate() ui.ActionResult { return a.core.CheckCuaUpdate() }

// --- hub role --------------------------------------------------------------
//
// These forward to ui.Hub, which talks to the loopback management API. The hub
// half of the UI calls them; the node half never does. HubToken() is
// deliberately NOT bound — the config page uses HubConfig.Token/TokenMask.

func (a *App) GetHubOverview() ui.HubOverview { return a.hub.GetHubOverview() }

func (a *App) ListNodes() ui.HubNodeList { return a.hub.ListNodes() }

func (a *App) ApproveNode(id string) ui.HubActionResult { return a.hub.ApproveNode(id) }

func (a *App) RejectNode(id string) ui.HubActionResult { return a.hub.RejectNode(id) }

func (a *App) RemoveNode(id string) ui.HubActionResult { return a.hub.RemoveNode(id) }

func (a *App) GetHubConfig() ui.HubConfig { return a.hub.GetHubConfig() }

func (a *App) SaveHubConfig(cfg ui.HubConfig) ui.SaveResult { return a.hub.SaveHubConfig(cfg) }

func (a *App) ResetHubToken() ui.TokenResetResult { return a.hub.ResetToken() }

func (a *App) StartHub() ui.StartHubResult { return a.hub.StartHub() }

func (a *App) GetAudit(limit int, host, action string) ui.HubAuditList {
	return a.hub.GetAudit(limit, host, action)
}

func (a *App) PatchNodeTags(id string, tags []string) ui.HubActionResult {
	return a.hub.PatchNodeTags(id, tags)
}
