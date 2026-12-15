package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"time"

	"talon/internal/config"
	"talon/internal/cuaplugin"
)

// cuaUITimeout bounds every settings-window call into the cua-driver plugin.
// The plugin has its own shorter probe/timeout values; this outer deadline is
// the last-resort guard so a hung helper process cannot freeze the window.
const cuaUITimeout = 30 * time.Second

// CuaStatus backs the 插件 page. It flattens cuaplugin.Status into the fields the
// settings window needs and never reports an error: failures are explained in
// Message / AutostartNote instead of breaking the binding call.
type CuaStatus struct {
	Installed     bool   `json:"installed"`
	Path          string `json:"path"`
	Version       string `json:"version"`
	Daemon        string `json:"daemon"`        // running | stopped | unhealthy | unknown
	Autostart     bool   `json:"autostart"`     // 是否随系统登录启动
	AutostartNote string `json:"autostartNote"` // 失败原因或无法判定的原文；成功时为空
	Message       string `json:"message"`       // 人话补充（未安装时给安装提示）
}

// cuaManager builds one Manager from config.toml for a single UI call. The
// optional `cua.driver_path` key wins over the plugin directory and PATH,
// matching the CLI and executor probe order.
func (c *Core) cuaManager() *cuaplugin.Manager {
	values, _ := config.Load(c.DataDir)
	return cuaplugin.NewManager(cuaplugin.Options{
		DataDir:    c.DataDir,
		DriverPath: strings.TrimSpace(values.CUADriverPath),
		Timeout:    cuaUITimeout,
	})
}

func (c *Core) cuaContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), cuaUITimeout)
}

// GetCuaStatus probes the driver and reports installation, daemon and autostart
// state. Both probes share the same 30-second deadline.
func (c *Core) GetCuaStatus() CuaStatus {
	ctx, cancel := c.cuaContext()
	defer cancel()
	return c.cuaStatus(ctx, c.cuaManager())
}

// cuaStatus is the shared status builder. SetCuaAutostart reuses it after the
// enable/disable call so the page receives one consistent snapshot.
func (c *Core) cuaStatus(ctx context.Context, manager *cuaplugin.Manager) CuaStatus {
	st := manager.Status(ctx)
	out := CuaStatus{
		Installed: st.Installed,
		Path:      st.Path,
		Version:   st.Version,
		Daemon:    normalizeCUADaemon(st.Daemon),
	}
	if !out.Installed {
		out.Message = c.cuaInstallHint()
		if detail := cuaErrorHint(st.Error); detail != "" {
			out.Message += " 原因：" + detail
		}
		return out
	}

	out.Message = cuaDaemonMessage(out.Daemon)
	if detail := cuaErrorHint(st.Error); detail != "" {
		out.Message += " " + detail
	}

	raw, err := manager.Autostart(ctx, "status")
	switch {
	case err != nil:
		// A failed status query must not hide the rest of the page. Keep the
		// switch off and surface the driver's reason in plain Chinese.
		out.AutostartNote = cuaErrorText(err)
	case strings.TrimSpace(raw) == "":
		out.AutostartNote = "cua-driver 未返回开机自启状态。"
	default:
		out.Autostart, out.AutostartNote = parseCUAAutostart(raw)
	}
	return out
}

// StartCuaDaemon starts the detached `cua-driver serve` process. StartDaemon
// already polls until the daemon reports running (or its own timeout fires), so
// a successful result needs no second probe.
func (c *Core) StartCuaDaemon() ActionResult {
	ctx, cancel := c.cuaContext()
	defer cancel()
	if err := c.cuaManager().StartDaemon(ctx); err != nil {
		return ActionResult{Message: "启动 cua-driver 后台服务失败：" + cuaErrorText(err)}
	}
	return ActionResult{OK: true, Message: "cua-driver 后台服务已启动。"}
}

// StopCuaDaemon asks the driver to stop and waits briefly for status to agree.
func (c *Core) StopCuaDaemon() ActionResult {
	ctx, cancel := c.cuaContext()
	defer cancel()
	if err := c.cuaManager().StopDaemon(ctx); err != nil {
		return ActionResult{Message: "停止 cua-driver 后台服务失败：" + cuaErrorText(err)}
	}
	return ActionResult{OK: true, Message: "cua-driver 后台服务已停止。"}
}

// SetCuaAutostart toggles the driver's own login autostart entry. The returned
// status reflects the requested value once the driver accepts the change; if
// the action fails, the current (unchanged) state is returned with the failure
// in Message and AutostartNote.
func (c *Core) SetCuaAutostart(enabled bool) CuaStatus {
	ctx, cancel := c.cuaContext()
	defer cancel()
	manager := c.cuaManager()

	action := "off"
	if enabled {
		action = "on"
	}
	if _, err := manager.Autostart(ctx, action); err != nil {
		out := c.cuaStatus(ctx, manager)
		detail := "设置 cua-driver 开机自启失败：" + cuaErrorText(err)
		out.Message = detail
		out.AutostartNote = detail
		return out
	}

	out := c.cuaStatus(ctx, manager)
	out.Autostart = enabled
	out.AutostartNote = ""
	if enabled {
		out.Message = "已开启 cua-driver 后台服务开机自启。"
	} else {
		out.Message = "已关闭 cua-driver 后台服务开机自启。"
	}
	return out
}

// CheckCuaUpdate runs `cua-driver check-update --json` and compresses the
// result to one human-readable sentence. OK reports whether the check itself
// succeeded, not whether a newer version exists.
func (c *Core) CheckCuaUpdate() ActionResult {
	ctx, cancel := c.cuaContext()
	defer cancel()
	raw, err := c.cuaManager().UpdateCheck(ctx)
	if err != nil {
		return ActionResult{Message: "检查 cua-driver 更新失败：" + cuaErrorText(err)}
	}
	ok, message := summarizeCUAUpdate(raw)
	return ActionResult{OK: ok, Message: message}
}

// ------------------------------------------------------------------ helpers

func (c *Core) cuaInstallHint() string {
	pluginDir := filepath.Join(c.DataDir, "plugins", "cua")
	return fmt.Sprintf(
		"未找到可用的 cua-driver。把 cua-driver 放到 %s，或加入系统 PATH；也可以用 talon cua status 检查。",
		pluginDir)
}

func normalizeCUADaemon(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "running":
		return "running"
	case "stopped":
		return "stopped"
	case "unhealthy":
		return "unhealthy"
	default:
		return "unknown"
	}
}

func cuaDaemonMessage(daemon string) string {
	switch daemon {
	case "running":
		return "cua-driver 已安装，后台服务正在运行。"
	case "stopped":
		return "cua-driver 已安装；后台服务未运行，可点击「启动后台服务」。"
	case "unhealthy":
		return "cua-driver 已安装，但后台服务状态异常。"
	default:
		return "cua-driver 已安装，但无法确认后台服务状态。"
	}
}

// parseCUAAutostart maps the driver's free-form autostart status text onto a
// boolean. Negative phrases win ("not enabled" contains "enabled"), then the
// documented on/enabled vs off/disabled vocabulary. Anything else stays false
// and is returned verbatim so the UI can show why it could not decide.
func parseCUAAutostart(raw string) (bool, string) {
	text := strings.ToLower(strings.TrimSpace(raw))
	if text == "" {
		return false, "cua-driver 未返回开机自启状态。"
	}
	switch {
	case strings.Contains(text, "not enabled"),
		strings.Contains(text, "not on"),
		strings.Contains(text, "disabled"),
		cuaHasWord(text, "off"):
		return false, ""
	case strings.Contains(text, "enabled"), cuaHasWord(text, "on"):
		return true, ""
	default:
		return false, strings.TrimSpace(raw)
	}
}

// cuaHasWord reports whether text contains word as a standalone token (so
// "configuration" does not count as "on", but "autostart: on" does).
func cuaHasWord(text, word string) bool {
	for _, field := range strings.FieldsFunc(text, func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9')
	}) {
		if field == word {
			return true
		}
	}
	return false
}

func cuaErrorText(err error) string {
	if err == nil {
		return ""
	}
	var pluginErr *cuaplugin.Error
	if errors.As(err, &pluginErr) {
		label := cuaErrorLabel(pluginErr.Code)
		detail := strings.TrimSpace(pluginErr.Detail)
		if detail != "" && containsHan(detail) {
			if label == "" {
				return detail
			}
			return label + "：" + detail
		}
		if detail != "" {
			log.Printf("cua-driver error %s: %s", pluginErr.Code, detail)
		}
		if label != "" {
			return label
		}
		return "cua-driver 操作失败，请查看「日志与审计」。"
	}
	return cuaErrorHint(err.Error())
}

// cuaErrorHint turns the plugin's English diagnostics into a short Chinese
// summary. The raw text is only written to the log so operators can debug it.
func cuaErrorHint(raw string) string {
	detail := strings.TrimSpace(raw)
	if detail == "" {
		return ""
	}
	if containsHan(detail) {
		return detail
	}
	log.Printf("cua-driver detail: %s", detail)
	lower := strings.ToLower(detail)
	switch {
	case strings.Contains(lower, "too old"):
		return "版本过旧，请升级 cua-driver。"
	case strings.Contains(lower, "timed out"):
		return "操作超时，请稍后重试。"
	case strings.Contains(lower, "invalid json"):
		return "返回内容格式不正确，请查看「日志与审计」。"
	case strings.Contains(lower, "not running"):
		return "后台服务未运行，请先启动后台服务。"
	case strings.Contains(lower, "unhealthy"):
		return "后台服务状态异常，请尝试重启后台服务。"
	case strings.Contains(lower, "manifest failed"), strings.Contains(lower, "unavailable"):
		return "无法读取 cua-driver 信息，请确认文件完整且可执行。"
	case strings.Contains(lower, "did not report running"), strings.Contains(lower, "still"):
		return "后台服务未能正常启动，请查看「日志与审计」。"
	}
	return "请查看「日志与审计」了解详情。"
}

func cuaErrorLabel(code string) string {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "CUA_UNAVAILABLE":
		return "cua-driver 后台服务不可用，请先启动后台服务"
	case "ELEMENT_NOT_FOUND":
		return "未找到匹配的界面元素"
	case "ELEMENT_AMBIGUOUS":
		return "匹配到多个界面元素，请补充更精确的描述"
	case "ELEMENT_STALE":
		return "界面元素已失效，请重试"
	case "CUA_TIMEOUT":
		return "cua-driver 操作超时"
	case "":
		return ""
	}
	return "cua-driver 操作失败（" + code + "）"
}

func containsHan(s string) bool {
	for _, r := range s {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

// summarizeCUAUpdate accepts the documented snake_case fields plus a few common
// aliases. It returns ok=false only when the payload cannot answer the question
// at all; an up-to-date driver is a successful check.
func summarizeCUAUpdate(raw []byte) (bool, string) {
	var payload struct {
		Current         string `json:"current"`
		Latest          string `json:"latest"`
		CurrentVersion  string `json:"current_version"`
		LatestVersion   string `json:"latest_version"`
		UpdateAvailable *bool  `json:"update_available"`
		Available       *bool  `json:"available"`
		HasUpdate       *bool  `json:"has_update"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		log.Printf("cua-driver CheckCuaUpdate returned invalid JSON: %s", cuaRawSnippet(raw))
		return false, "检查 cua-driver 更新失败：返回内容格式不正确。请重试一次；仍失败请查看「日志与审计」。"
	}
	current := cuaFirstNonEmpty(payload.Current, payload.CurrentVersion)
	latest := cuaFirstNonEmpty(payload.Latest, payload.LatestVersion)
	available, known := cuaUpdateAvailable(payload.UpdateAvailable, payload.Available, payload.HasUpdate, current, latest)
	if !known {
		log.Printf("cua-driver CheckCuaUpdate missing version fields: %s", cuaRawSnippet(raw))
		return false, "检查 cua-driver 更新失败：返回内容缺少版本信息。请重试一次；仍失败请查看「日志与审计」。"
	}
	if available {
		if current != "" && latest != "" {
			return true, fmt.Sprintf("发现 cua-driver 新版本 %s（当前 %s）。请在终端运行 cua-driver 自带升级命令，或查看其文档。", latest, current)
		}
		return true, "发现 cua-driver 新版本。请在终端运行 cua-driver 自带升级命令，或查看其文档。"
	}
	if current != "" {
		return true, fmt.Sprintf("cua-driver 已是最新版本（%s）。", current)
	}
	if latest != "" {
		return true, fmt.Sprintf("cua-driver 已是最新版本（%s）。", latest)
	}
	return true, "cua-driver 已是最新版本。"
}

func cuaUpdateAvailable(updateAvailable, available, hasUpdate *bool, current, latest string) (bool, bool) {
	for _, flag := range []*bool{updateAvailable, available, hasUpdate} {
		if flag != nil {
			return *flag, true
		}
	}
	// Older driver output may omit the boolean flag. Fall back to comparing the
	// two version strings; if they cannot be parsed, at least report a change.
	if current != "" && latest != "" {
		if cmp, ok := compareVersions(latest, current); ok {
			return cmp > 0, true
		}
		return !strings.EqualFold(current, latest), true
	}
	return false, false
}

func cuaFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func cuaRawSnippet(raw []byte) string {
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return ""
	}
	const limit = 160
	runes := []rune(text)
	if len(runes) > limit {
		text = string(runes[:limit]) + "…"
	}
	return " 原始输出：" + text
}
