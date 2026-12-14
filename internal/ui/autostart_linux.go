//go:build linux

package ui

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"talon/internal/config"
)

const (
	linuxUnitName    = "talon-node.service"
	linuxDesktopName = "talon-node.desktop"
	cronMarker       = "# talon-autostart"
	profileBegin     = "# >>> talon autostart >>>"
	profileEnd       = "# <<< talon autostart <<<"
)

// autostartEnv is the complete outside world used by the Linux autostart
// probe and writers. Tests replace every field with fakes; production fills it
// from realAutostartEnv. The optional Write/Read helpers default to the os
// package so callers only interested in detection can leave them nil.
type autostartEnv struct {
	Run          func(name string, args ...string) (stdout string, err error)
	RunWithInput func(input, name string, args ...string) (stdout string, err error)
	Exists       func(path string) bool
	Getenv       func(key string) string
	Home         string
	EUID         int
	Now          func() time.Time

	Writable  func(path string) bool
	ReadFile  func(path string) ([]byte, error)
	WriteFile func(path string, data []byte, perm os.FileMode) error
	MkdirAll  func(path string, perm os.FileMode) error
	Remove    func(path string) error
}

type autostartCandidate struct {
	Kind      string
	Label     string
	Available bool
	Reason    string
	Note      string
}

// platformAutostartStatus probes the host on every call. Supported is left
// exactly as detection decided: the UI must be able to disable the switch.
func (c *Core) platformAutostartStatus(expected string) StartupInfo {
	values, _ := config.Load(c.DataDir)
	return linuxAutostartStatusWithPolicy(realAutostartEnv(), expected, linuxAutostartPolicyFromValues(values))
}

func (c *Core) platformSetAutostart(enabled bool, expected string) error {
	values, _ := config.Load(c.DataDir)
	return setLinuxAutostartWithPolicy(realAutostartEnv(), enabled, expected,
		linuxAutostartPolicyFromValues(values))
}

// autostartPolicy carries the startup policy into the Linux autostart writers.
// systemd units encode crash_restart as Restart=on-failure and startup delay as
// ExecStartPre=/bin/sleep; mechanisms without a supervisor (XDG/cron/profile)
// cannot distinguish exit codes and pass --delay to the node instead.
type linuxAutostartPolicy struct {
	CrashRestart bool
	DelaySeconds int
}

func linuxAutostartPolicyFromValues(values config.Values) linuxAutostartPolicy {
	return linuxAutostartPolicy{
		CrashRestart: values.CrashRestart,
		DelaySeconds: config.NormalizeStartupDelaySeconds(values.StartupDelaySeconds),
	}
}

func (c *Core) platformCrashRestartSupport(info StartupInfo) (bool, string) {
	switch info.Mechanism {
	case "systemd-user", "systemd-system":
		if info.Supported {
			return true, "支持：systemd 单元使用 Restart=on-failure，非 0 退出自动重启，正常退出（0）不重启。"
		}
	case "none", "":
		return false, "不支持：未检测到可用的 systemd 自启机制，当前平台无法区分退出码。"
	default:
		label := info.MechanismLabel
		if strings.TrimSpace(label) == "" {
			label = info.Mechanism
		}
		return false, "不支持：当前自启机制（" + label + "）无法区分退出码；需要 systemd 单元。"
	}
	return false, "不支持：当前平台无法区分退出码。"
}

// detectAutostart returns one candidate per mechanism, highest priority first.
// A synthetic "none" candidate is appended only when nothing is available.
func detectAutostart(env autostartEnv) []autostartCandidate {
	candidates := []autostartCandidate{
		detectSystemdUser(env),
		detectSystemdSystem(env),
		detectXDGAutostart(env),
		detectCron(env),
		detectProfile(env),
	}
	for _, c := range candidates {
		if c.Available {
			return candidates
		}
	}
	return append(candidates, autostartCandidate{
		Kind:   "none",
		Label:  "不支持",
		Reason: "未检测到可用的开机自启机制",
	})
}

func detectSystemdUser(env autostartEnv) autostartCandidate {
	c := autostartCandidate{Kind: "systemd-user", Label: "systemd 用户单元"}
	if _, err := env.run("systemctl", "--user", "show-environment"); err != nil {
		c.Reason = "systemctl --user 不可用"
		return c
	}
	runtimeDir := strings.TrimSpace(env.getenv("XDG_RUNTIME_DIR"))
	if runtimeDir == "" {
		c.Reason = "$XDG_RUNTIME_DIR 未设置"
		return c
	}
	if !env.exists(filepath.Join(runtimeDir, "systemd", "private")) {
		c.Reason = "systemd 用户实例未运行"
		return c
	}
	if env.Home == "" && strings.TrimSpace(env.getenv("XDG_CONFIG_HOME")) == "" {
		c.Reason = "$HOME 未设置"
		return c
	}
	c.Available = true
	user := autostartUser(env)
	if user == "" {
		c.Note = "无法确认 linger 状态，可能只在登录后启动"
		return c
	}
	out, err := env.run("loginctl", "show-user", user, "--property=Linger")
	if err == nil && strings.Contains(out, "Linger=yes") {
		c.Note = "linger 已开启"
	} else {
		c.Note = "未开启 linger，只在登录后启动"
	}
	return c
}

func detectSystemdSystem(env autostartEnv) autostartCandidate {
	c := autostartCandidate{Kind: "systemd-system", Label: "systemd 系统单元"}
	if env.EUID != 0 {
		c.Reason = "需要 root 权限"
		return c
	}
	if _, err := env.run("systemctl", "is-system-running"); err != nil {
		c.Reason = "systemctl 不可用或系统未由 systemd 管理"
		return c
	}
	c.Available = true
	c.Note = "以 root 写入 /etc/systemd/system"
	return c
}

func detectXDGAutostart(env autostartEnv) autostartCandidate {
	c := autostartCandidate{Kind: "xdg-autostart", Label: "XDG 桌面自启动"}
	if env.Home == "" && strings.TrimSpace(env.getenv("XDG_CONFIG_HOME")) == "" {
		c.Reason = "$HOME 未设置"
		return c
	}
	// 桌面证据要放宽：节点多半是 nohup / systemd 起的，进程环境里没有
	// XDG_CURRENT_DESKTOP。只看它会把「机器有桌面、只是进程不在图形会话里」
	// 误判成无桌面，白白把这一档判死。
	evidence := linuxDesktopEvidence(env)
	if evidence == "" {
		c.Reason = "未发现桌面环境（无 XDG_CURRENT_DESKTOP / DISPLAY，也没有桌面配置目录）"
		return c
	}
	dir := xdgAutostartDir(env)
	if !env.writable(dir) {
		c.Reason = dir + " 不可写"
		return c
	}
	c.Available = true
	c.Note = "桌面信号 " + evidence + "；写入 " + filepath.Join(dir, linuxDesktopName)
	return c
}

// linuxDesktopEvidence 返回第一条「这台机器有桌面」的证据，没有则返回空串。
// 判定顺序按可靠性从高到低：会话变量 → X/Wayland 显示 → 桌面配置目录。
func linuxDesktopEvidence(env autostartEnv) string {
	for _, key := range []string{"XDG_CURRENT_DESKTOP", "DISPLAY", "WAYLAND_DISPLAY"} {
		if v := strings.TrimSpace(env.getenv(key)); v != "" {
			return key + "=" + v
		}
	}
	if env.Home != "" {
		for _, rel := range []string{
			".Xauthority",
			".config/xfce4",
			".config/gnome-session",
			".config/kdeglobals",
			".config/autostart",
			".config/lxsession",
			".config/mate",
			".config/cinnamon",
		} {
			p := filepath.Join(env.Home, rel)
			if env.exists(p) {
				return p
			}
		}
	}
	return ""
}

func detectCron(env autostartEnv) autostartCandidate {
	c := autostartCandidate{Kind: "cron", Label: "cron @reboot"}
	_, err := env.run("crontab", "-l")
	if err != nil && exitCodeOf(err) != 1 {
		c.Reason = "crontab 不可用"
		return c
	}
	c.Available = true
	c.Note = "追加 @reboot 任务"
	return c
}

func detectProfile(env autostartEnv) autostartCandidate {
	c := autostartCandidate{Kind: "profile", Label: "Shell 登录脚本（兜底）"}
	if env.Home == "" {
		c.Reason = "$HOME 未设置"
		return c
	}
	path := filepath.Join(env.Home, ".profile")
	if !env.writable(path) {
		c.Reason = path + " 不可写"
		return c
	}
	c.Available = true
	c.Note = "兜底方式，只在交互式登录的 shell 里生效"
	return c
}

func selectAutostart(candidates []autostartCandidate) autostartCandidate {
	for _, c := range candidates {
		if c.Available {
			return c
		}
	}
	return autostartCandidate{Kind: "none", Label: "不支持", Reason: "未检测到可用的开机自启机制"}
}

func formatAutostartDetected(candidates []autostartCandidate) string {
	parts := make([]string, 0, len(candidates))
	for _, c := range candidates {
		if c.Kind == "none" {
			continue
		}
		value, detail := "no", c.Reason
		if c.Available {
			value, detail = "yes", c.Note
		}
		if detail == "" {
			parts = append(parts, c.Kind+"="+value)
			continue
		}
		parts = append(parts, c.Kind+"="+value+"("+detail+")")
	}
	return strings.Join(parts, "; ")
}

func unsupportedAutostartMessage(candidates []autostartCandidate) string {
	var reasons []string
	for _, c := range candidates {
		if c.Kind == "none" || c.Reason == "" {
			continue
		}
		reasons = append(reasons, c.Kind+"："+c.Reason)
	}
	msg := "未找到可用的开机自启机制"
	if len(reasons) > 0 {
		msg += "（" + strings.Join(reasons, "；") + "）"
	}
	return msg + "。"
}

func linuxAutostartStatus(env autostartEnv, expected string) StartupInfo {
	return linuxAutostartStatusWithPolicy(env, expected, linuxAutostartPolicy{CrashRestart: true})
}

func linuxAutostartStatusWithPolicy(env autostartEnv, expected string, policy linuxAutostartPolicy) StartupInfo {
	candidates := detectAutostart(env)
	selected := selectAutostart(candidates)
	info := StartupInfo{
		Supported:      selected.Available,
		Mechanism:      selected.Kind,
		MechanismLabel: selected.Label,
		Detected:       formatAutostartDetected(candidates),
	}
	if !selected.Available {
		info.Message = unsupportedAutostartMessage(candidates)
		return info
	}

	var notes []string
	if selected.Kind == "systemd-user" {
		switch {
		case strings.Contains(selected.Note, "未开启 linger"):
			notes = append(notes, "未开启 linger，只在登录后启动；执行 "+lingerHint(autostartUser(env))+" 可让节点开机即启动")
		case strings.Contains(selected.Note, "无法确认 linger"):
			notes = append(notes, "无法确认 linger 状态；未开启 linger 时只在登录后启动")
		}
	}
	if selected.Kind == "profile" {
		notes = append(notes, "这是兜底方式，只在交互式登录的 shell 里生效")
	}
	info.Message = strings.Join(notes, "；")

	// systemd puts the delay in ExecStartPre and keeps ExecStart as the base
	// command; other mechanisms append --delay to the node command itself.
	effective := expected
	if selected.Kind != "systemd-user" && selected.Kind != "systemd-system" {
		effective = appendDelayArg(expected, policy.DelaySeconds)
	}
	info.ExpectedCommand = effective
	command, enabled := readAutostartState(env, selected.Kind)
	info.AutostartCommand = command
	info.AutostartEnabled = enabled
	info.AutostartMatches = enabled && commandMatches(command, effective)
	return info
}

func readAutostartState(env autostartEnv, kind string) (string, bool) {
	switch kind {
	case "systemd-user":
		dir := systemdUserDir(env)
		command := readExecStart(env, filepath.Join(dir, linuxUnitName))
		enabled := command != "" && env.exists(filepath.Join(dir, "default.target.wants", linuxUnitName))
		return command, enabled
	case "systemd-system":
		const dir = "/etc/systemd/system"
		command := readExecStart(env, filepath.Join(dir, linuxUnitName))
		enabled := command != "" && (env.exists(filepath.Join(dir, "multi-user.target.wants", linuxUnitName)) ||
			env.exists(filepath.Join(dir, "default.target.wants", linuxUnitName)))
		return command, enabled
	case "xdg-autostart":
		data, err := env.readFile(filepath.Join(xdgAutostartDir(env), linuxDesktopName))
		if err != nil {
			return "", false
		}
		command := desktopExec(string(data))
		return command, command != ""
	case "cron":
		content, err := readCrontab(env)
		if err != nil {
			return "", false
		}
		command, ok := cronCommand(content)
		return command, ok
	case "profile":
		data, err := env.readFile(filepath.Join(env.Home, ".profile"))
		if err != nil {
			return "", false
		}
		command, ok := profileCommand(string(data))
		return command, ok
	}
	return "", false
}

func setLinuxAutostart(env autostartEnv, enabled bool, command string) error {
	return setLinuxAutostartWithPolicy(env, enabled, command, linuxAutostartPolicy{CrashRestart: true})
}

func setLinuxAutostartWithPolicy(env autostartEnv, enabled bool, command string, policy linuxAutostartPolicy) error {
	candidates := detectAutostart(env)
	selected := selectAutostart(candidates)
	if !selected.Available {
		return errors.New(strings.TrimSuffix(unsupportedAutostartMessage(candidates), "。"))
	}
	switch selected.Kind {
	case "systemd-user", "systemd-system":
		return setSystemdAutostartWithPolicy(env, selected.Kind, enabled, command, policy)
	case "xdg-autostart":
		return setXDGAutostart(env, enabled, appendDelayArg(command, policy.DelaySeconds))
	case "cron":
		return setCronAutostart(env, enabled, appendDelayArg(command, policy.DelaySeconds))
	case "profile":
		return setProfileAutostart(env, enabled, appendDelayArg(command, policy.DelaySeconds))
	}
	return fmt.Errorf("不支持的自启机制 %q", selected.Kind)
}

func setSystemdAutostart(env autostartEnv, kind string, enabled bool, command string) error {
	return setSystemdAutostartWithPolicy(env, kind, enabled, command,
		linuxAutostartPolicy{CrashRestart: true})
}

func setSystemdAutostartWithPolicy(env autostartEnv, kind string, enabled bool, command string, policy linuxAutostartPolicy) error {
	user := kind == "systemd-user"
	dir := "/etc/systemd/system"
	if user {
		dir = systemdUserDir(env)
	}
	unitPath := filepath.Join(dir, linuxUnitName)
	systemctl := func(args ...string) (string, error) {
		if user {
			args = append([]string{"--user"}, args...)
		}
		return env.run("systemctl", args...)
	}
	if enabled {
		wantedBy := "multi-user.target"
		if user {
			wantedBy = "default.target"
		}
		if _, err := writeIfChanged(env, unitPath, []byte(systemdUnitContentWithPolicy(command, wantedBy, policy)), 0o644); err != nil {
			return fmt.Errorf("写入 systemd 单元失败：%w", err)
		}
		if _, err := systemctl("daemon-reload"); err != nil {
			return fmt.Errorf("systemctl daemon-reload 失败：%w", err)
		}
		args := []string{"enable"}
		if user {
			args = append(args, "--now")
		}
		args = append(args, linuxUnitName)
		if _, err := systemctl(args...); err != nil {
			return fmt.Errorf("启用 systemd 单元失败：%w", err)
		}
		return nil
	}

	// Best effort: the unit may not have been enabled yet.
	_, _ = systemctl("disable", "--now", linuxUnitName)
	if err := env.remove(unitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("删除 systemd 单元失败：%w", err)
	}
	if _, err := systemctl("daemon-reload"); err != nil {
		return fmt.Errorf("systemctl daemon-reload 失败：%w", err)
	}
	return nil
}

func setXDGAutostart(env autostartEnv, enabled bool, command string) error {
	path := filepath.Join(xdgAutostartDir(env), linuxDesktopName)
	if enabled {
		if _, err := writeIfChanged(env, path, []byte(desktopEntryContent(command)), 0o644); err != nil {
			return fmt.Errorf("写入 XDG 自启动文件失败：%w", err)
		}
		return nil
	}
	if err := env.remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("删除 XDG 自启动文件失败：%w", err)
	}
	return nil
}

func setCronAutostart(env autostartEnv, enabled bool, command string) error {
	current, err := readCrontab(env)
	if err != nil {
		return err
	}
	var next string
	var changed bool
	if enabled {
		next, changed = upsertCronBlock(current, command)
	} else {
		next, changed = removeCronBlock(current)
	}
	if !changed {
		return nil
	}
	if _, err := env.runInput(next, "crontab", "-"); err != nil {
		return fmt.Errorf("写回 crontab 失败：%w", err)
	}
	return nil
}

func setProfileAutostart(env autostartEnv, enabled bool, command string) error {
	path := filepath.Join(env.Home, ".profile")
	current := ""
	data, err := env.readFile(path)
	if err == nil {
		current = string(data)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("读取 ~/.profile 失败：%w", err)
	}

	var next string
	var changed bool
	if enabled {
		next, changed = upsertProfileBlock(current, command)
	} else {
		next, changed = removeProfileBlock(current)
	}
	if !changed {
		return nil
	}
	if err := env.mkdirAll(env.Home, 0o755); err != nil {
		return fmt.Errorf("创建主目录失败：%w", err)
	}
	if err := env.writeFile(path, []byte(next), 0o644); err != nil {
		return fmt.Errorf("写入 ~/.profile 失败：%w", err)
	}
	return nil
}

// ------------------------------------------------------------------ files

func systemdUserDir(env autostartEnv) string {
	base := strings.TrimSpace(env.getenv("XDG_CONFIG_HOME"))
	if base == "" {
		base = filepath.Join(env.Home, ".config")
	}
	return filepath.Join(base, "systemd", "user")
}

func xdgAutostartDir(env autostartEnv) string {
	base := strings.TrimSpace(env.getenv("XDG_CONFIG_HOME"))
	if base == "" {
		base = filepath.Join(env.Home, ".config")
	}
	return filepath.Join(base, "autostart")
}

func systemdUnitContent(command, wantedBy string) string {
	return systemdUnitContentWithPolicy(command, wantedBy, linuxAutostartPolicy{CrashRestart: true})
}

func systemdUnitContentWithPolicy(command, wantedBy string, policy linuxAutostartPolicy) string {
	restart := "no"
	if policy.CrashRestart {
		restart = "on-failure"
	}
	delayLine := ""
	if delay := policy.DelaySeconds; delay > 0 {
		delayLine = fmt.Sprintf("ExecStartPre=/bin/sleep %d\n", delay)
	}
	return fmt.Sprintf(`[Unit]
Description=Talon Node
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=%s
%sRestart=%s
RestartSec=5

[Install]
WantedBy=%s
`, command, delayLine, restart, wantedBy)
}

func desktopEntryContent(command string) string {
	return fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=Talon Node
Comment=Talon node autostart
Exec=%s
Terminal=false
X-GNOME-Autostart-enabled=true
`, command)
}

func readExecStart(env autostartEnv, path string) string {
	data, err := env.readFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ExecStart=") {
			return strings.TrimSpace(strings.TrimPrefix(line, "ExecStart="))
		}
	}
	return ""
}

func desktopExec(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Exec=") {
			return strings.TrimSpace(strings.TrimPrefix(line, "Exec="))
		}
	}
	return ""
}

func writeIfChanged(env autostartEnv, path string, data []byte, perm os.FileMode) (bool, error) {
	old, err := env.readFile(path)
	if err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := env.mkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	if err := env.writeFile(path, data, perm); err != nil {
		return false, err
	}
	return true, nil
}

// ------------------------------------------------------------------ cron

func readCrontab(env autostartEnv) (string, error) {
	out, err := env.run("crontab", "-l")
	if err != nil {
		// Exit code 1 means "no crontab for this user", which is still a
		// writable cron environment.
		if exitCodeOf(err) == 1 {
			return out, nil
		}
		return "", fmt.Errorf("读取 crontab 失败：%w", err)
	}
	return out, nil
}

func upsertCronBlock(content, command string) (string, bool) {
	base, _ := removeCronBlock(content)
	lines := normalizedTextLines(base)
	lines = append(lines, cronMarker, "@reboot "+command)
	next := joinTextLines(lines)
	return next, next != content
}

func removeCronBlock(content string) (string, bool) {
	lines := normalizedTextLines(content)
	out := make([]string, 0, len(lines))
	removed := false
	for i := 0; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != cronMarker {
			out = append(out, lines[i])
			continue
		}
		removed = true
		if i+1 < len(lines) {
			if _, ok := cronRebootCommand(lines[i+1]); ok {
				i++
			}
		}
	}
	return joinTextLines(out), removed
}

func cronCommand(content string) (string, bool) {
	lines := normalizedTextLines(content)
	for i, line := range lines {
		if strings.TrimSpace(line) != cronMarker || i+1 >= len(lines) {
			continue
		}
		if command, ok := cronRebootCommand(lines[i+1]); ok && command != "" {
			return command, true
		}
	}
	return "", false
}

// cronRebootCommand recognizes only the exact @reboot directive written by
// this package. It returns ("", true) for a bare @reboot without a command.
func cronRebootCommand(line string) (string, bool) {
	line = strings.TrimSpace(line)
	if line == "@reboot" {
		return "", true
	}
	if strings.HasPrefix(line, "@reboot ") {
		return strings.TrimSpace(strings.TrimPrefix(line, "@reboot ")), true
	}
	return "", false
}

// ------------------------------------------------------------------ profile

func upsertProfileBlock(content, command string) (string, bool) {
	base, _ := removeProfileBlock(content)
	block := profileBegin + "\n" + profileRunLine(command) + "\n" + profileEnd
	var next string
	switch {
	case base == "":
		next = block + "\n"
	case strings.HasSuffix(base, "\n"):
		next = base + block + "\n"
	default:
		next = base + "\n" + block + "\n"
	}
	return next, next != content
}

func removeProfileBlock(content string) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	inBlock := false
	removed := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inBlock && trimmed == profileBegin {
			inBlock = true
			removed = true
			continue
		}
		if inBlock {
			if trimmed == profileEnd {
				inBlock = false
			}
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n"), removed
}

func profileRunLine(command string) string {
	return "nohup " + command + " >/dev/null 2>&1 &"
}

func profileCommand(content string) (string, bool) {
	lines := strings.Split(content, "\n")
	inBlock := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inBlock {
			if trimmed == profileBegin {
				inBlock = true
			}
			continue
		}
		if trimmed == profileEnd {
			break
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if command := stripProfileRunLine(trimmed); command != "" {
			return command, true
		}
	}
	return "", false
}

func stripProfileRunLine(line string) string {
	line = strings.TrimSpace(strings.TrimPrefix(line, "nohup "))
	for _, suffix := range []string{" >/dev/null 2>&1 &", " >/dev/null 2>&1", " &"} {
		if strings.HasSuffix(line, suffix) {
			return strings.TrimSpace(strings.TrimSuffix(line, suffix))
		}
	}
	return line
}

// ------------------------------------------------------------------ helpers

func autostartUser(env autostartEnv) string {
	for _, key := range []string{"USER", "LOGNAME"} {
		if value := strings.TrimSpace(env.getenv(key)); value != "" {
			return value
		}
	}
	if out, err := env.run("id", "-un"); err == nil {
		return strings.TrimSpace(out)
	}
	return ""
}

func lingerHint(user string) string {
	if user == "" {
		return "loginctl enable-linger <user>"
	}
	return "loginctl enable-linger " + user
}

func commandMatches(got, want string) bool {
	return strings.TrimSpace(got) == strings.TrimSpace(want)
}

func normalizedTextLines(content string) []string {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	content = strings.TrimRight(content, "\n")
	if strings.TrimSpace(content) == "" {
		return nil
	}
	return strings.Split(content, "\n")
}

func joinTextLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

type exitCoder interface {
	ExitCode() int
}

func exitCodeOf(err error) int {
	var coded exitCoder
	if errors.As(err, &coded) {
		return coded.ExitCode()
	}
	return -1
}

func (env autostartEnv) getenv(key string) string {
	if env.Getenv == nil {
		return ""
	}
	return env.Getenv(key)
}

func (env autostartEnv) exists(path string) bool {
	if env.Exists != nil {
		return env.Exists(path)
	}
	_, err := os.Stat(path)
	return err == nil
}

func (env autostartEnv) writable(path string) bool {
	if env.Writable != nil {
		return env.Writable(path)
	}
	// Test environments often only provide Exists. Treat an existing path or
	// an existing ancestor as writable; production always sets Writable.
	for current := path; ; current = filepath.Dir(current) {
		if env.exists(current) {
			return true
		}
		parent := filepath.Dir(current)
		if parent == current {
			return false
		}
	}
}

func (env autostartEnv) run(name string, args ...string) (string, error) {
	if env.Run == nil {
		return "", errors.New("命令执行器未配置")
	}
	return env.Run(name, args...)
}

func (env autostartEnv) runInput(input, name string, args ...string) (string, error) {
	if env.RunWithInput != nil {
		return env.RunWithInput(input, name, args...)
	}
	return "", errors.New("命令执行器未配置")
}

func (env autostartEnv) readFile(path string) ([]byte, error) {
	if env.ReadFile != nil {
		return env.ReadFile(path)
	}
	return os.ReadFile(path)
}

func (env autostartEnv) writeFile(path string, data []byte, perm os.FileMode) error {
	if env.WriteFile != nil {
		return env.WriteFile(path, data, perm)
	}
	return os.WriteFile(path, data, perm)
}

func (env autostartEnv) mkdirAll(path string, perm os.FileMode) error {
	if env.MkdirAll != nil {
		return env.MkdirAll(path, perm)
	}
	return os.MkdirAll(path, perm)
}

func (env autostartEnv) remove(path string) error {
	if env.Remove != nil {
		return env.Remove(path)
	}
	return os.Remove(path)
}

func realAutostartEnv() autostartEnv {
	home, _ := os.UserHomeDir()
	if home == "" {
		home = os.Getenv("HOME")
	}
	return autostartEnv{
		Run:          realRun,
		RunWithInput: realRunInput,
		Exists: func(path string) bool {
			_, err := os.Stat(path)
			return err == nil
		},
		Getenv:   os.Getenv,
		Home:     home,
		EUID:     os.Geteuid(),
		Now:      time.Now,
		Writable: realWritable,
		ReadFile: os.ReadFile,
		WriteFile: func(path string, data []byte, perm os.FileMode) error {
			return os.WriteFile(path, data, perm)
		},
		MkdirAll: os.MkdirAll,
		Remove:   os.Remove,
	}
}

func realRun(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			return string(out), fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exitErr.Stderr)))
		}
	}
	return string(out), err
}

func realRunInput(input, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			return string(out), fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exitErr.Stderr)))
		}
	}
	return string(out), err
}

// realWritable reports whether this process may write path. If path does not
// exist yet, the nearest existing ancestor is checked, because the writers
// create missing directories themselves. syscall.Access is stdlib on Linux and
// accounts for the real UID/GID instead of guessing from mode bits.
func realWritable(path string) bool {
	for current := path; ; current = filepath.Dir(current) {
		if _, err := os.Stat(current); err == nil {
			return syscall.Access(current, 2 /* W_OK */) == nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return false
		}
	}
}
