package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"talon/internal/config"
	"talon/internal/executor"
)

// servicePIDFile is the PID file read from the data directory when the node
// (or an external supervisor) wrote one. Older nodes never write it, so the
// command-line probe below is the primary path in practice.
const servicePIDFile = "talon-node.pid"

// ServiceStatus backs the 服务状态 card on the 启动 page.
type ServiceStatus struct {
	State  string `json:"state"` // running | stopped | unknown
	PID    int    `json:"pid"`
	Since  string `json:"since"`
	Detail string `json:"detail"`
}

// serviceProcess is one running node candidate.
type serviceProcess struct {
	PID     int
	Started time.Time
	Source  string
}

// GetServiceStatus answers from a PID file first, then from a command-line
// match of `talon node --data-dir <dir>`. Anything it cannot inspect becomes
// "unknown" together with the concrete failure reason — never a guessed state.
func (c *Core) GetServiceStatus() ServiceStatus {
	exe, exeErr := c.nodeExecutable()
	if exeErr != nil {
		// A PID file does not need the node binary to be resolvable, so use it
		// before giving up. The command-line fallback still needs exe.
		pidPath := filepath.Join(c.DataDir, servicePIDFile)
		if pid, err := readServicePIDFile(pidPath); err == nil && pid > 0 && processAlive(pid) {
			started, _ := platformProcessStarted(pid)
			st := ServiceStatus{
				State:  "running",
				PID:    pid,
				Detail: "状态来自 " + pidPath + "（无法定位节点程序，未做命令行匹配）。",
			}
			if !started.IsZero() {
				st.Since = started.Local().Format("2006-01-02 15:04:05")
			}
			return st
		}
		return ServiceStatus{State: "unknown", Detail: "无法定位节点程序：" + exeErr.Error()}
	}
	probe := c.probeServiceFn
	if probe == nil {
		probe = probeNodeService
	}
	proc, found, detail, err := probe(c.DataDir, exe)
	if err != nil {
		return ServiceStatus{State: "unknown", Detail: "无法读取节点服务状态：" + err.Error()}
	}
	if !found {
		return ServiceStatus{State: "stopped", Detail: detail}
	}
	if proc.PID <= 0 {
		return ServiceStatus{State: "unknown", Detail: "探测到了节点进程，但没有拿到有效 PID。"}
	}
	st := ServiceStatus{State: "running", PID: proc.PID, Detail: detail}
	if !proc.Started.IsZero() {
		st.Since = proc.Started.Local().Format("2006-01-02 15:04:05")
	}
	return st
}

// probeNodeService is the production service probe. A PID file is trusted only
// while the PID is alive; a stale file falls through to the command-line scan.
func probeNodeService(dataDir, nodeExe string) (serviceProcess, bool, string, error) {
	pidPath := filepath.Join(dataDir, servicePIDFile)
	var pidNote string
	if pid, err := readServicePIDFile(pidPath); err != nil {
		pidNote = "PID 文件不可读：" + err.Error()
	} else if pid > 0 {
		if !processAlive(pid) {
			pidNote = fmt.Sprintf("%s 中的 PID %d 已退出", servicePIDFile, pid)
		} else {
			started, _ := platformProcessStarted(pid)
			return serviceProcess{PID: pid, Started: started, Source: servicePIDFile}, true,
				"状态来自 " + pidPath + "。", nil
		}
	}

	procs, err := platformFindNodeProcesses(nodeExe, dataDir)
	if err != nil {
		return serviceProcess{}, false, "", err
	}
	if len(procs) == 0 {
		detail := "未发现以 " + nodeExe + " 运行、且 --data-dir 指向 " + dataDir + " 的节点进程。"
		if pidNote != "" {
			detail = pidNote + "；" + detail
		}
		return serviceProcess{}, false, detail, nil
	}
	sort.Slice(procs, func(i, j int) bool { return procs[i].PID < procs[j].PID })
	proc := procs[0]
	detail := fmt.Sprintf("按命令行匹配到节点进程（PID %d）。", proc.PID)
	if len(procs) > 1 {
		detail = fmt.Sprintf("发现 %d 个匹配的节点进程，显示 PID %d。", len(procs), proc.PID)
	}
	if pidNote != "" {
		detail += " " + pidNote + "。"
	}
	return proc, true, detail, nil
}

// StopService terminates the node process only. Autostart entries and
// config.toml are left untouched; the stop is verified by polling the same
// status probe, so a failed kill is reported as a failure.
func (c *Core) StopService() ActionResult {
	c.mu.Lock()
	defer c.mu.Unlock()

	status := c.GetServiceStatus()
	switch status.State {
	case "stopped":
		return ActionResult{OK: true, Message: "节点服务已经停止。"}
	case "unknown":
		return ActionResult{Message: "无法确定节点服务状态，未执行停止：" + status.Detail}
	}
	exe, err := c.nodeExecutable()
	if err != nil {
		return ActionResult{Message: "无法定位节点程序：" + err.Error()}
	}

	stop := c.stopServiceFn
	if stop == nil {
		stop = func(proc serviceProcess) error {
			return stopNodeService(c.DataDir, exe, proc)
		}
	}
	if err := stop(serviceProcess{PID: status.PID}); err != nil {
		return ActionResult{Message: "停止节点服务失败：" + err.Error()}
	}

	timeout := c.stopTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		if st := c.GetServiceStatus(); st.State == "stopped" {
			return ActionResult{
				OK:      true,
				Message: fmt.Sprintf("节点服务已停止（PID %d）。停止后 Hub 会显示此节点离线，重启后自动恢复。", status.PID),
			}
		}
		if time.Now().After(deadline) {
			return ActionResult{
				Message: fmt.Sprintf("已向 PID %d 发出停止命令，但 %s 内状态仍未变为 stopped。", status.PID, timeout),
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// RestartService spawns `<exe> restart --data-dir <dir>` outside this process
// tree, reusing the CLI's process management instead of reimplementing it. The
// frontend polls GetServiceStatus until the node is running again.
func (c *Core) RestartService() ActionResult {
	c.mu.Lock()
	defer c.mu.Unlock()

	values, err := config.Load(c.DataDir)
	if err != nil {
		return ActionResult{Message: "读取 config.toml 失败：" + err.Error()}
	}
	if strings.TrimSpace(values.Hub) == "" || strings.TrimSpace(values.Token) == "" {
		return ActionResult{Message: "节点还没有配置 Hub 地址和令牌，无法重启。请先在「连接」页完成配置。"}
	}
	exe, err := c.nodeExecutable()
	if err != nil {
		return ActionResult{Message: "无法定位节点程序：" + err.Error()}
	}
	start := c.startServiceFn
	if start == nil {
		start = executor.StartDetached
	}
	args := []string{"restart", "--data-dir", c.DataDir}
	pid, err := start(exe, args, filepath.Dir(exe), serviceEnv())
	if err != nil {
		return ActionResult{Message: "启动重启命令失败：" + err.Error()}
	}
	if pid > 0 {
		return ActionResult{OK: true, Message: fmt.Sprintf("已发出重启命令（PID %d），正在等待节点恢复…", pid)}
	}
	return ActionResult{OK: true, Message: "已发出重启命令，正在等待节点恢复…"}
}

// stopNodeService kills the PID reported by the probe. When no PID is known it
// falls back to the command-line scan, matching the same exe and data dir.
func stopNodeService(dataDir, nodeExe string, proc serviceProcess) error {
	pid := proc.PID
	if pid <= 0 {
		procs, err := platformFindNodeProcesses(nodeExe, dataDir)
		if err != nil {
			return err
		}
		if len(procs) == 0 {
			return nil
		}
		pid = procs[0].PID
	}

	// Re-check the command line before killing anything. A stale PID file may
	// have been reused by an unrelated process; killing that would be worse
	// than reporting a failure.
	args, err := platformProcessArgs(pid)
	if err != nil {
		if !processAlive(pid) {
			return nil
		}
		return fmt.Errorf("无法确认 PID %d 是本机节点进程：%v", pid, err)
	}
	if !matchesNodeArgs(args, nodeExe, dataDir) {
		procs, findErr := platformFindNodeProcesses(nodeExe, dataDir)
		if findErr != nil {
			return findErr
		}
		if len(procs) == 0 {
			// The PID file was stale and the real node is already gone.
			return nil
		}
		pid = procs[0].PID
	}
	return platformTerminateProcess(pid)
}

// serviceEnv makes sure the detached restart helper does not inherit a stale
// wait PID or a one-time pairing code from the UI's environment.
func serviceEnv() []string {
	src := os.Environ()
	out := make([]string, 0, len(src))
	for _, kv := range src {
		name, _, _ := strings.Cut(kv, "=")
		switch {
		case strings.EqualFold(name, "TALON_RESTART_WAIT_PID"):
			continue
		case strings.EqualFold(name, "TALON_PAIR_CODE"):
			continue
		}
		out = append(out, kv)
	}
	return out
}

// readServicePIDFile parses the first line of a PID file. A missing file is
// not an error: it simply returns 0 so the command-line probe can run.
func readServicePIDFile(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	line := strings.TrimSpace(string(data))
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	if line == "" {
		return 0, fmt.Errorf("%s 是空的", filepath.Base(path))
	}
	pid, err := strconv.Atoi(line)
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("%s 的内容不是有效 PID：%q", filepath.Base(path), line)
	}
	return pid, nil
}

// matchesNodeArgs reports whether args describe `exe node --data-dir <dir>`.
// When --data-dir is omitted, `talon node` defaults to the executable's dir.
func matchesNodeArgs(args []string, exe, dataDir string) bool {
	if len(args) < 2 {
		return false
	}
	if !samePath(args[0], exe) {
		return false
	}
	if !strings.EqualFold(args[1], "node") {
		return false
	}
	dir := ""
	for i := 2; i < len(args); i++ {
		switch {
		case args[i] == "--data-dir":
			if i+1 < len(args) {
				dir = args[i+1]
			}
			i = len(args)
		case strings.HasPrefix(args[i], "--data-dir="):
			dir = strings.TrimPrefix(args[i], "--data-dir=")
			i = len(args)
		}
	}
	if dir == "" {
		dir = filepath.Dir(exe)
	}
	return samePath(dir, dataDir)
}

func samePath(a, b string) bool {
	a = filepath.Clean(strings.TrimSpace(a))
	b = filepath.Clean(strings.TrimSpace(b))
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// splitCommandLine splits a Windows command line into arguments. It follows
// the common CreateProcess rules closely enough for `talon node` paths:
// double quotes group, and a doubled quote inside quotes is a literal quote.
func splitCommandLine(raw string) []string {
	var out []string
	var b strings.Builder
	inQuotes := false
	started := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch c {
		case '\\':
			// Backslashes are literal unless they directly escape a quote.
			n := 0
			for i < len(raw) && raw[i] == '\\' {
				n++
				i++
			}
			if i < len(raw) && raw[i] == '"' {
				b.WriteString(strings.Repeat(`\`, n/2))
				if n%2 == 1 {
					b.WriteByte('"')
					started = true
				} else {
					// Let the quote be processed normally below.
					i--
				}
			} else {
				b.WriteString(strings.Repeat(`\`, n))
				started = true
				i--
			}
		case '"':
			if inQuotes && i+1 < len(raw) && raw[i+1] == '"' {
				b.WriteByte('"')
				i++
			} else {
				inQuotes = !inQuotes
			}
			started = true
		case ' ', '\t':
			if inQuotes {
				b.WriteByte(c)
			} else if started {
				out = append(out, b.String())
				b.Reset()
				started = false
			}
		default:
			b.WriteByte(c)
			started = true
		}
	}
	if started {
		out = append(out, b.String())
	}
	return out
}
