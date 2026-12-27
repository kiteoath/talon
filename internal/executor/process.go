package executor

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

// 后台进程托管（路线图 ⑧b）。
//
// 与 shell.exec 不同，process.start 只负责把进程拉起来并登记，随后立刻
// 返回；输出持续写入每个进程自己的 1 MiB 环形缓冲，直到 node 重启或记录
// 被 LRU 淘汰。executor.Run 的签名保持不变：这些 action 仍然只通过
// (Result, error) 与上层交互。
const (
	maxManagedProcesses    = 32
	maxExitedProcesses     = 64
	maxProcessLogBytes     = 1 << 20 // 每进程环形缓冲
	defaultProcessLogLimit = 64 << 10
)

// ProcessStartParams is the parameter object for process.start.
type ProcessStartParams struct {
	Command string            `json:"command"`
	Cwd     string            `json:"cwd"`
	Env     map[string]string `json:"env"`
	Session string            `json:"session"`
	Name    string            `json:"name"`
}

// ProcessStartResult is returned immediately after the process is started.
type ProcessStartResult struct {
	ProcessID string `json:"process_id"`
	PID       int    `json:"pid"`
	StartedAt int64  `json:"started_at"`
	Name      string `json:"name"`
}

// ProcessInfo is one row of process.list.
type ProcessInfo struct {
	ProcessID string `json:"process_id"`
	PID       int    `json:"pid"`
	Name      string `json:"name"`
	Command   string `json:"command"`
	StartedAt int64  `json:"started_at"`
	Running   bool   `json:"running"`
	ExitCode  *int   `json:"exit_code"`
	LogBytes  int64  `json:"log_bytes"`
}

// ProcessListResult is the process.list response body.
type ProcessListResult struct {
	Processes []ProcessInfo `json:"processes"`
}

// ProcessLogChunk is one buffered output frame.
type ProcessLogChunk struct {
	Seq    int    `json:"seq"`
	Stream string `json:"stream"`
	Data   string `json:"data"` // base64
}

// ProcessLogResult is the process.log response body.
type ProcessLogResult struct {
	ProcessID  string            `json:"process_id"`
	Chunks     []ProcessLogChunk `json:"chunks"`
	NextOffset int64             `json:"next_offset"`
	Running    bool              `json:"running"`
	ExitCode   *int              `json:"exit_code"`
	Truncated  bool              `json:"truncated"`
}

// ProcessKillResult is the process.kill response body.
type ProcessKillResult struct {
	OK            bool `json:"ok"`
	AlreadyExited bool `json:"already_exited"`
}

// ProcessLogParams is the parameter object for process.log.
type ProcessLogParams struct {
	ProcessID  string `json:"process_id"`
	Session    string `json:"session"`
	Offset     int64  `json:"offset"`
	LimitBytes int64  `json:"limit_bytes"`
}

// ProcessKillParams is the parameter object for process.kill.
type ProcessKillParams struct {
	ProcessID string `json:"process_id"`
	Session   string `json:"session"`
	Signal    string `json:"signal"`
}

// processChunk is one retained write. Start is the absolute byte offset of
// Data[0] since the process started, so clients can page with a byte cursor
// even after the head of the ring buffer has been dropped.
type processChunk struct {
	seq    int
	stream string
	data   []byte
	start  int64
}

type managedProcess struct {
	id        string
	name      string
	command   string
	session   string
	pid       int
	startedAt time.Time

	cmd  *exec.Cmd
	plat *platformProc
	done chan struct{}

	// shellCommand() 在 Windows 上输出系统 ANSI 字节；每个流持有独立的
	// 流式解码器，写到环形缓冲前先转成 UTF-8。
	stdoutDec *streamDecoder
	stderrDec *streamDecoder

	mu       sync.Mutex
	running  bool
	exitCode int
	log      []processChunk
	logBase  int64 // absolute offset of log[0].data[0]
	logTotal int64 // absolute offset just past the newest byte
	nextSeq  int
}

func newProcessID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("p_%d", time.Now().UnixNano())
	}
	return "p_" + hex.EncodeToString(b[:])
}

func (p *managedProcess) isRunning() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running
}

func (p *managedProcess) snapshot() ProcessInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	var code *int
	if !p.running {
		v := p.exitCode
		code = &v
	}
	return ProcessInfo{
		ProcessID: p.id,
		PID:       p.pid,
		Name:      p.name,
		Command:   p.command,
		StartedAt: p.startedAt.Unix(),
		Running:   p.running,
		ExitCode:  code,
		LogBytes:  p.logTotal - p.logBase,
	}
}

// appendOutput stores one write and trims the head until the buffer is back
// within its 1 MiB budget. The absolute offset (logTotal) never decreases.
func (p *managedProcess) appendOutput(stream string, data []byte) {
	if len(data) == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	p.nextSeq++
	ch := processChunk{
		seq:    p.nextSeq,
		stream: stream,
		data:   append([]byte(nil), data...),
		start:  p.logTotal,
	}
	p.logTotal += int64(len(data))
	p.log = append(p.log, ch)

	overflow := p.logTotal - p.logBase - maxProcessLogBytes
	for overflow > 0 && len(p.log) > 0 {
		first := &p.log[0]
		n := int64(len(first.data))
		if n <= overflow {
			p.logBase += n
			overflow -= n
			p.log = p.log[1:]
			continue
		}
		cut := int(overflow)
		first.data = append([]byte(nil), first.data[cut:]...)
		first.start += int64(cut)
		p.logBase += int64(cut)
		overflow = 0
	}
}

func (p *managedProcess) readLog(offset, limit int64) ([]ProcessLogChunk, int64, bool, bool, *int) {
	if limit <= 0 {
		limit = defaultProcessLogLimit
	}
	if limit > maxProcessLogBytes {
		limit = maxProcessLogBytes
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	truncated := false
	// offset 比缓冲里最早的字节还旧：从最早可用处开始，并明确告知调用方
	// 中间有一段已经丢了。offset 超过末尾则夹到末尾，避免回放旧数据。
	if offset < p.logBase {
		truncated = true
		offset = p.logBase
	}
	end := p.logTotal
	if offset > end {
		offset = end
	}
	stop := offset + limit
	if stop > end {
		stop = end
	}

	next := offset
	chunks := make([]ProcessLogChunk, 0)
	for _, ch := range p.log {
		chStart := ch.start
		chEnd := ch.start + int64(len(ch.data))
		if chEnd <= offset {
			continue
		}
		if chStart >= stop {
			break
		}
		from := int64(0)
		if offset > chStart {
			from = offset - chStart
		}
		to := int64(len(ch.data))
		if stop < chEnd {
			to = stop - chStart
		}
		chunks = append(chunks, ProcessLogChunk{
			Seq:    ch.seq,
			Stream: ch.stream,
			Data:   base64.StdEncoding.EncodeToString(ch.data[from:to]),
		})
		next = chStart + to
	}
	if len(chunks) == 0 {
		next = offset
	}

	var code *int
	if !p.running {
		v := p.exitCode
		code = &v
	}
	return chunks, next, truncated, p.running, code
}

func (p *managedProcess) wait() {
	err := p.cmd.Wait()
	// Wait 返回时管道复制已经结束：冲掉解码器里可能残留的截断字节。
	if p.stdoutDec != nil {
		p.appendOutput("stdout", p.stdoutDec.Flush())
	}
	if p.stderrDec != nil {
		p.appendOutput("stderr", p.stderrDec.Flush())
	}
	code := processExitCode(p.cmd.ProcessState, err)
	p.mu.Lock()
	p.running = false
	p.exitCode = code
	p.mu.Unlock()

	// 主进程退出后，Job Object 里若还有后代也一并清掉：关闭句柄会触发
	// KILL_ON_JOB_CLOSE。先释放句柄再关闭 done，kill 的等待者看到 done
	// 时进程树已经处理完。
	p.plat.release()
	close(p.done)
	processRegistry.processExited(p.id)
}

// ------------------------------------------------------------------ manager

type processManager struct {
	mu    sync.Mutex
	procs map[string]*managedProcess
	order []string // creation order; oldest first
}

var processRegistry = &processManager{procs: make(map[string]*managedProcess)}

func (m *processManager) start(p ProcessStartParams) (*ProcessStartResult, error) {
	if strings.TrimSpace(p.Command) == "" {
		return nil, errors.New("invalid params: command is required")
	}
	session := p.Session
	if session == "" {
		session = "default"
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = strings.TrimSpace(p.Command)
	}
	if name == "" {
		name = "process"
	}
	if r := []rune(name); len(r) > 80 {
		name = string(r[:80])
	}

	nameExe, args := shellCommand(p.Command)
	cmd := exec.Command(nameExe, args...)
	cmd.Dir = p.Cwd
	if len(p.Env) > 0 {
		cmd.Env = processEnv(p.Env)
	}
	prepareProcessCommand(cmd)

	m.mu.Lock()
	defer m.mu.Unlock()

	m.pruneExitedLocked()
	active := 0
	for _, proc := range m.procs {
		if proc.isRunning() {
			active++
		}
	}
	if active >= maxManagedProcesses {
		return nil, errors.New("TOO_MANY_PROCESSES")
	}

	now := time.Now()
	cp := systemANSICodePage()
	stdoutDec := newANSIDecoder(cp)
	stderrDec := newANSIDecoder(cp)
	proc := &managedProcess{
		id:        newProcessID(),
		name:      name,
		command:   p.Command,
		session:   session,
		startedAt: now,
		cmd:       cmd,
		done:      make(chan struct{}),
		running:   true,
		stdoutDec: stdoutDec,
		stderrDec: stderrDec,
	}
	// 先挂 writer 再 Start：进程一启动的输出也不能丢。
	cmd.Stdout = processOutputWriter{proc: proc, stream: "stdout", dec: stdoutDec}
	cmd.Stderr = processOutputWriter{proc: proc, stream: "stderr", dec: stderrDec}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("process.start: %w", err)
	}
	plat, err := attachProcessToPlatform(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("process.start: %w", err)
	}
	proc.pid = cmd.Process.Pid
	proc.plat = plat

	m.procs[proc.id] = proc
	m.order = append(m.order, proc.id)
	m.pruneExitedLocked()

	go proc.wait()
	return &ProcessStartResult{
		ProcessID: proc.id,
		PID:       proc.pid,
		StartedAt: now.Unix(),
		Name:      name,
	}, nil
}

type processOutputWriter struct {
	proc   *managedProcess
	stream string
	dec    *streamDecoder
}

func (w processOutputWriter) Write(p []byte) (int, error) {
	if len(p) > 0 {
		data := p
		if w.dec != nil {
			data = w.dec.Write(p)
		}
		if len(data) > 0 {
			w.proc.appendOutput(w.stream, data)
		}
	}
	return len(p), nil
}

func (m *processManager) pruneExitedLocked() {
	exited := 0
	for _, id := range m.order {
		if proc := m.procs[id]; proc != nil && !proc.isRunning() {
			exited++
		}
	}
	if exited <= maxExitedProcesses {
		return
	}
	keep := m.order[:0]
	for _, id := range m.order {
		proc := m.procs[id]
		if proc == nil {
			continue
		}
		if !proc.isRunning() && exited > maxExitedProcesses {
			exited--
			delete(m.procs, id)
			continue
		}
		keep = append(keep, id)
	}
	m.order = keep
}

func (m *processManager) processExited(id string) {
	m.mu.Lock()
	m.pruneExitedLocked()
	m.mu.Unlock()
}

func (m *processManager) lookup(id, session string) *managedProcess {
	if id == "" {
		return nil
	}
	if session == "" {
		session = "default"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	proc := m.procs[id]
	if proc == nil || proc.session != session {
		// 跨 session 与不存在返回同一结果，不泄露存在性。
		return nil
	}
	return proc
}

func (m *processManager) list(session string) []ProcessInfo {
	if session == "" {
		session = "default"
	}
	m.mu.Lock()
	procs := make([]*managedProcess, 0, len(m.order))
	for _, id := range m.order {
		if proc := m.procs[id]; proc != nil && proc.session == session {
			procs = append(procs, proc)
		}
	}
	m.mu.Unlock()

	out := make([]ProcessInfo, 0, len(procs))
	for _, proc := range procs {
		out = append(out, proc.snapshot())
	}
	return out
}

func (m *processManager) kill(id, session, signal string) (bool, error) {
	proc := m.lookup(id, session)
	if proc == nil {
		return false, errors.New("process not found")
	}
	if signal == "" {
		signal = "TERM"
	}
	if signal != "TERM" && signal != "KILL" {
		return false, errors.New("invalid params: signal must be TERM or KILL")
	}

	proc.mu.Lock()
	running := proc.running
	proc.mu.Unlock()
	if !running {
		return true, nil
	}

	if err := proc.plat.terminate(signal); err != nil {
		// 自然退出与 kill 竞争：重新看一眼状态，退出了就算 already_exited。
		if !proc.isRunning() {
			return true, nil
		}
		return false, fmt.Errorf("process.kill: %w", err)
	}

	if !waitProcessDone(proc.done, 3*time.Second) && signal == "TERM" {
		// TERM 被忽略时升级到 KILL，保证 kill 有确定结果。
		_ = proc.plat.terminate("KILL")
		waitProcessDone(proc.done, 3*time.Second)
	}
	return false, nil
}

func waitProcessDone(done <-chan struct{}, timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

// ------------------------------------------------------------------ actions

func processStart(raw json.RawMessage) (any, error) {
	var p ProcessStartParams
	if err := decodeProcessParams(raw, &p); err != nil {
		return nil, err
	}
	return processRegistry.start(p)
}

func processList(raw json.RawMessage) (any, error) {
	var p struct {
		Session string `json:"session"`
	}
	if err := decodeProcessParams(raw, &p); err != nil {
		return nil, err
	}
	return ProcessListResult{Processes: processRegistry.list(p.Session)}, nil
}

func processLog(raw json.RawMessage) (any, error) {
	var p ProcessLogParams
	if err := decodeProcessParams(raw, &p); err != nil {
		return nil, err
	}
	if p.ProcessID == "" {
		return nil, errors.New("invalid params: process_id is required")
	}
	if p.Offset < 0 {
		return nil, errors.New("invalid params: offset must not be negative")
	}
	proc := processRegistry.lookup(p.ProcessID, p.Session)
	if proc == nil {
		return nil, errors.New("process not found")
	}
	chunks, next, truncated, running, code := proc.readLog(p.Offset, p.LimitBytes)
	return ProcessLogResult{
		ProcessID:  p.ProcessID,
		Chunks:     chunks,
		NextOffset: next,
		Running:    running,
		ExitCode:   code,
		Truncated:  truncated,
	}, nil
}

func processKill(raw json.RawMessage) (any, error) {
	var p ProcessKillParams
	if err := decodeProcessParams(raw, &p); err != nil {
		return nil, err
	}
	if p.ProcessID == "" {
		return nil, errors.New("invalid params: process_id is required")
	}
	already, err := processRegistry.kill(p.ProcessID, p.Session, p.Signal)
	if err != nil {
		return nil, err
	}
	return ProcessKillResult{OK: true, AlreadyExited: already}, nil
}

func decodeProcessParams(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("invalid params: %w", err)
	}
	return nil
}

// processEnv merges per-process environment overrides over the inherited
// environment, sorted for determinism. This mirrors shell.exec's behavior.
func processEnv(extra map[string]string) []string {
	env := os.Environ()
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+extra[k])
	}
	return env
}
