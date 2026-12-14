package main

import (
	"context"
	"sync/atomic"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"talon/internal/audit"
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
	// unsaved is set by the frontend whenever a connection/config draft exists.
	// beforeClose turns it into a native confirmation instead of silently
	// dropping the edits.
	unsaved atomic.Bool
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

// SetUnsavedDraft is called by the shell whenever draftCache becomes non-empty
// or empty. beforeClose reads it to decide whether to ask before closing.
func (a *App) SetUnsavedDraft(dirty bool) { a.unsaved.Store(dirty) }

// beforeClose is the Wails OnBeforeClose hook. Returning true prevents the
// close. A dialog failure lets the window close rather than trapping the user.
func (a *App) beforeClose(ctx context.Context) bool {
	if !a.unsaved.Load() {
		return false
	}
	result, err := runtime.MessageDialog(ctx, runtime.MessageDialogOptions{
		Type:    runtime.QuestionDialog,
		Title:   "未保存的改动",
		Message: "有未保存的改动，确定关闭？",
		Buttons: []string{"取消", "确定关闭"},
		// Windows ignores custom labels and returns "Yes"/"No"; making No the
		// default keeps Enter from discarding edits. GTK/macOS use the labels.
		DefaultButton: "No",
		CancelButton:  "取消",
	})
	if err != nil {
		return false
	}
	return !closeRequestConfirmed(result)
}

// closeRequestConfirmed normalises the platform-specific dialog results. The
// Windows backend ignores custom button labels and returns "Yes"/"No", while
// GTK/macOS return the label configured above.
func closeRequestConfirmed(result string) bool {
	switch result {
	case "确定关闭", "Yes", "yes", "OK", "Ok":
		return true
	default:
		return false
	}
}

// --- overview / connection -------------------------------------------------

func (a *App) GetOverview() ui.Overview { return a.core.GetOverview() }

func (a *App) GetConnection() ui.Connection { return a.core.GetConnection() }

func (a *App) SaveConnection(hub, token, name string) ui.SaveResult {
	return a.core.SaveConnection(hub, token, name)
}

func (a *App) SaveNodeTags(tags []string) ui.SaveResult {
	return a.core.SaveNodeTags(tags)
}

func (a *App) SaveConnectionOptions(hubProxy, tlsMode, tlsPin string, autoReconnect bool) ui.ConnectionOptionsResult {
	return a.core.SaveConnectionOptions(hubProxy, tlsMode, tlsPin, autoReconnect)
}

func (a *App) TestConnection(hub, token string) ui.TestResult {
	return a.core.TestConnection(hub, token)
}

func (a *App) PairWithCode(hub, code, name string) ui.PairResult {
	return a.core.PairWithCode(hub, code, name)
}

// --- capabilities / startup ------------------------------------------------

func (a *App) GetCapabilities() []ui.Capability { return a.core.GetCapabilities() }

func (a *App) GetCapabilityPolicy() ui.CapabilityPolicy { return a.core.GetCapabilityPolicy() }

func (a *App) SetCapabilityEnabled(name string, enabled bool) ui.CapabilityPolicy {
	return a.core.SetCapabilityEnabled(name, enabled)
}

func (a *App) SaveShellPolicy(allowlist, denylist []string) ui.CapabilityPolicy {
	return a.core.SaveShellPolicy(allowlist, denylist)
}

func (a *App) SaveFsAllowPaths(paths []string) ui.CapabilityPolicy {
	return a.core.SaveFsAllowPaths(paths)
}

func (a *App) SaveExecPolicy(timeoutSeconds int, allowElevated bool) ui.CapabilityPolicy {
	return a.core.SaveExecPolicy(timeoutSeconds, allowElevated)
}

func (a *App) GetStartup() ui.StartupInfo { return a.core.GetStartup() }

func (a *App) SetAutostart(enabled bool) ui.StartupInfo {
	return a.core.SetAutostart(enabled)
}

func (a *App) SetStartMinimized(enabled bool) ui.StartupInfo {
	return a.core.SetStartMinimized(enabled)
}

func (a *App) SaveStartupPolicy(crashRestart bool, idlePauseMinutes int, startupDelaySeconds int) ui.StartupInfo {
	return a.core.SaveStartupPolicy(crashRestart, idlePauseMinutes, startupDelaySeconds)
}

// --- service control -------------------------------------------------------

func (a *App) GetServiceStatus() ui.ServiceStatus { return a.core.GetServiceStatus() }

func (a *App) RestartService() ui.ActionResult { return a.core.RestartService() }

func (a *App) StopService() ui.ActionResult { return a.core.StopService() }

// --- version / logs --------------------------------------------------------

func (a *App) GetVersion() ui.VersionInfo { return a.core.GetVersion() }

func (a *App) GetLogs() ui.LogInfo { return a.core.GetLogs() }

func (a *App) OpenLogFolder() ui.ActionResult { return a.core.OpenLogFolder() }

func (a *App) ExportLogs() ui.ExportResult { return a.core.ExportLogs() }

func (a *App) ClearLogs() ui.ActionResult { return a.core.ClearLogs() }

func (a *App) OpenExportsFolder() ui.ActionResult { return a.core.OpenExportsFolder() }

func (a *App) GetAuditLog(limit int) []audit.Entry { return a.core.GetAuditLog(limit) }

func (a *App) ExportAuditCSV() ui.ExportResult { return a.core.ExportAuditCSV() }

func (a *App) OpenDataFolder() ui.ActionResult { return a.core.OpenDataFolder() }

func (a *App) GetUninstallInfo() ui.UninstallInfo { return a.core.GetUninstallInfo() }

func (a *App) RunUninstall(keepConfig bool) ui.ActionResult { return a.core.RunUninstall(keepConfig) }

// --- updates ---------------------------------------------------------------

func (a *App) CheckUpdate() ui.UpdateInfo { return a.core.CheckUpdate() }

func (a *App) ApplyUpdate(confirm bool) ui.UpdateResult { return a.core.ApplyUpdate(confirm) }

func (a *App) GetUpdateOptions() ui.UpdateOptionsInfo { return a.core.GetUpdateOptions() }

func (a *App) SaveUpdateOptions(autoCheckUpdate bool, channel string) ui.UpdateOptionsInfo {
	return a.core.SaveUpdateOptions(autoCheckUpdate, channel)
}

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
