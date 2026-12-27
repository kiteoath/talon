// Package executor implements the capabilities that a Talon node can run.
// The same code backs remote `talon node` processes and the hub's built-in
// `local` node.
package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// ErrCapNotSupported is returned for capabilities this build does not declare.
var ErrCapNotSupported = errors.New("capability not supported")

// Chunk is one piece of streaming output.
type Chunk struct {
	Stream string // stdout | stderr
	Data   []byte
}

// Result is the outcome of a capability invocation.
type Result struct {
	ExitCode   int
	DurationMS int64
	TimedOut   bool
}

// ShellParams is the parameter object for shell.exec.
type ShellParams struct {
	Command   string            `json:"command"`
	Cwd       string            `json:"cwd"`
	Env       map[string]string `json:"env"`
	TimeoutMS int64             `json:"timeout_ms"`
	Pty       bool              `json:"pty"`
	Detach    bool              `json:"detach"`
	// Elevated requests an elevated execution context. It is only accepted
	// when the node policy sets allow_elevated = true; the policy layer
	// rejects it otherwise (the node does not silently downgrade).
	Elevated bool `json:"elevated"`
}

// ImplementedCaps lists every capability this build implements, ignoring any
// local disable policy. It backs the capability settings page, which must show
// disabled capabilities so they can be re-enabled.
func ImplementedCaps() []string {
	return composeCaps(runtime.GOOS, linuxDesktopAvailable(), linuxNotifyAvailable())
}

// Caps lists the capabilities this build advertises. Capabilities disabled by
// the active local policy are omitted: they do not participate in negotiation.
func Caps() []string {
	caps := ImplementedCaps()
	if p := ActivePolicy(); p != nil {
		return p.FilterCaps(caps)
	}
	return caps
}

// composeCaps is the platform-independent capability policy. Keeping it a pure
// function lets the degradation rules be unit tested on any host:
//
//   - Windows always advertises all ten capabilities;
//   - Linux advertises screen.snapshot + computer.act only when an X11 desktop
//     probe succeeded, and notify only when a D-Bus session bus is reachable;
//   - other platforms keep the seven core capabilities.
//
// browser.cdp 在网络那一层，不依赖桌面线程或外部命令，所以放在全平台基础
// 能力里；端点连不上是运行期错误，不影响能力声明。
func composeCaps(goos string, desktop, notifyAvailable bool) []string {
	caps := []string{"sys.info", "shell.exec", "fs.list", "fs.read", "fs.write", "process.manage", "browser.cdp"}
	switch goos {
	case "windows":
		caps = append(caps, "screen.snapshot", "computer.act", "notify")
	case "linux":
		if desktop {
			caps = append(caps, "screen.snapshot", "computer.act")
		}
		if notifyAvailable {
			caps = append(caps, "notify")
		}
	}
	return caps
}

// jsonResult 把 (value, error) 形式的能力实现收敛成统一返回：
// 成功时把 JSON 写进 sink、退出码 0；失败时原样把 error 交给上层。
func jsonResult(v any, err error, sink func(Chunk), start time.Time) (Result, error) {
	if err != nil {
		// 错误也要进输出流：hub 只把 exit code 传回来，调用方看不到原因。
		// 约定错误体是 {"error": "..."}，与成功时的业务 JSON 区分。
		//
		// 新插件错误实现了 errorFields，额外附上 code/detail/candidates；
		// 旧错误仍然只输出 {"error":"..."}，行为不变。
		body := map[string]any{"error": err.Error()}
		if detailed, ok := err.(interface{ ErrorFields() map[string]any }); ok {
			for key, value := range detailed.ErrorFields() {
				if key == "error" {
					continue
				}
				body[key] = value
			}
		}
		if payload, merr := json.Marshal(body); merr == nil && sink != nil {
			sink(Chunk{Stream: "stdout", Data: payload})
		}
		return Result{ExitCode: 1, DurationMS: elapsed(start)}, err
	}
	payload, merr := json.Marshal(v)
	if merr != nil {
		return Result{ExitCode: 1, DurationMS: elapsed(start)}, merr
	}
	if sink != nil {
		sink(Chunk{Stream: "stdout", Data: payload})
	}
	return Result{ExitCode: 0, DurationMS: elapsed(start)}, nil
}

// runJSON 是 jsonResult 的调用外壳：把「取参数 → 执行 → 序列化」收成一行 case。
func runJSON(fn func(json.RawMessage) (any, error), raw json.RawMessage, sink func(Chunk)) (Result, error) {
	start := time.Now()
	v, err := fn(raw)
	return jsonResult(v, err, sink, start)
}

// Run invokes action with the raw JSON parameter object. Output is delivered
// to sink in arrival order.
//
// Run is safe to call concurrently: node starts one goroutine per exec.start
// and the hub's local node starts one per /invoke. Within a single Run the sink
// is only called from one goroutine at a time (shell.exec guards stdout/stderr
// with writerSet; the other capabilities call it once), but different Runs may
// call their sinks concurrently.
func Run(ctx context.Context, action string, raw json.RawMessage, sink func(Chunk)) (Result, error) {
	// Idle pause is enforced before dispatch. sys.info is the documented wake
	// path: it is always accepted and refreshes the timestamp; every other
	// action is rejected after the configured idle window.
	now := time.Now()
	if action == "sys.info" {
		lastActivityUnixNanos.Store(now.UnixNano())
	} else if idlePauseActive(now) {
		writeExecutorError(sink, ErrIdlePaused)
		return Result{ExitCode: 1}, ErrIdlePaused
	} else {
		lastActivityUnixNanos.Store(now.UnixNano())
	}

	// Capability policy is enforced before dispatch for every implementation.
	// A per-call policy in ctx wins; otherwise the process-wide one installed
	// from config.toml (SetPolicy) applies.
	policy := policyFromContext(ctx)
	if policy == nil {
		policy = ActivePolicy()
	}
	if policy != nil {
		ctx = WithPolicy(ctx, policy)
		if err := policy.Check(action, decodeParamsMap(raw)); err != nil {
			writeExecutorError(sink, err)
			return Result{ExitCode: 1}, err
		}
	}
	switch action {
	case "sys.info":
		start := time.Now()
		info := Collect()
		payload, err := json.Marshal(info)
		if err != nil {
			return Result{ExitCode: 1, DurationMS: elapsed(start)}, err
		}
		if sink != nil {
			sink(Chunk{Stream: "stdout", Data: payload})
		}
		return Result{ExitCode: 0, DurationMS: elapsed(start)}, nil
	case "shell.exec":
		return shellExec(ctx, raw, sink)
	case "fs.list":
		return runJSON(fsList, raw, sink)
	case "fs.read":
		return runJSON(fsRead, raw, sink)
	case "fs.write":
		return runJSON(fsWrite, raw, sink)
	case "screen.snapshot":
		return runJSON(screenSnapshot, raw, sink)
	case "computer.act":
		start := time.Now()
		v, err := computerAct(ctx, raw)
		return jsonResult(v, err, sink, start)
	case "browser.cdp":
		start := time.Now()
		v, err := browserCDP(ctx, raw)
		return jsonResult(v, err, sink, start)
	case "notify":
		return runJSON(notify, raw, sink)
	case "process.start":
		return runJSON(processStart, raw, sink)
	case "process.list":
		return runJSON(processList, raw, sink)
	case "process.log":
		return runJSON(processLog, raw, sink)
	case "process.kill":
		return runJSON(processKill, raw, sink)
	default:
		return Result{ExitCode: 1}, ErrCapNotSupported
	}
}

func writeExecutorError(sink func(Chunk), err error) {
	if sink == nil {
		return
	}
	// source 让 shell.exec 的调用方能区分“命令跑了但非零退出”和
	// “命令根本没启动”（cwd 不存在、powershell 找不到等）。
	payload, merr := json.Marshal(map[string]string{"error": err.Error(), "source": "executor"})
	if merr == nil {
		sink(Chunk{Stream: "stdout", Data: payload})
	}
}

func shellExec(ctx context.Context, raw json.RawMessage, sink func(Chunk)) (Result, error) {
	var p ShellParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			werr := fmt.Errorf("invalid shell.exec params: %w", err)
			writeExecutorError(sink, werr)
			return Result{ExitCode: 1}, werr
		}
	}
	if strings.TrimSpace(p.Command) == "" && !p.Pty {
		werr := errors.New("shell.exec: command is required")
		writeExecutorError(sink, werr)
		return Result{ExitCode: 1}, werr
	}

	// PTY sessions have their own lifecycle: input arrives asynchronously and
	// the process may intentionally stay alive indefinitely (timeout_ms: 0).
	// Keeping this branch separate leaves the non-PTY path byte-for-byte the
	// same.
	if p.Pty {
		return shellExecPTY(ctx, p, sink)
	}

	runCtx := ctx
	cancel := func() {}
	timeout := p.TimeoutMS
	if timeout <= 0 {
		timeout = 30_000
	}
	// The node-side exec_timeout_seconds policy caps whichever timeout the
	// caller requested (or the 30 s default) and always wins when smaller.
	effective := policyTimeout(ctx, time.Duration(timeout)*time.Millisecond, 30*time.Second)
	if effective > 0 {
		runCtx, cancel = context.WithTimeout(ctx, effective)
	}
	defer cancel()

	name, args := shellCommand(p.Command)
	// 不用 exec.CommandContext：它只 kill 直接子进程，孙进程会脱管。
	// 进程树由下面的 processTree 负责，超时/取消时整棵树一起终止。
	cmd := exec.Command(name, args...)
	hideConsoleWindow(cmd)
	cmd.Dir = p.Cwd
	if len(p.Env) > 0 {
		env := os.Environ()
		keys := make([]string, 0, len(p.Env))
		for k := range p.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			env = append(env, k+"="+p.Env[k])
		}
		cmd.Env = env
	}

	// PowerShell 在 Windows 上按系统 ANSI 代码页输出（前置里设置的
	// [Console]::OutputEncoding=Encoding.Default），这里把字节流转回 UTF-8；
	// stdout/stderr 各自持有独立的解码器，避免两个流的多字节状态互相污染。
	cp := systemANSICodePage()
	stdoutDec := newANSIDecoder(cp)
	stderrDec := newANSIDecoder(cp)
	w := &writerSet{sink: sink}
	cmd.Stdout = namedWriter{stream: "stdout", set: w, dec: stdoutDec}
	cmd.Stderr = namedWriter{stream: "stderr", set: w, dec: stderrDec}

	// 与 exec.CommandContext 一致：ctx 在启动前已经结束时不再拉起进程。
	if runCtx.Err() != nil {
		res := Result{DurationMS: 0, ExitCode: 130}
		if runCtx.Err() == context.DeadlineExceeded {
			res.TimedOut = true
			res.ExitCode = 124
			return res, nil
		}
		return res, ctx.Err()
	}

	tree, terr := newProcessTree()
	if terr != nil {
		werr := fmt.Errorf("shell.exec: create process tree: %w", terr)
		writeExecutorError(sink, werr)
		return Result{ExitCode: 1}, werr
	}
	defer tree.close()
	tree.prepare(cmd)

	start := time.Now()
	if err := cmd.Start(); err != nil {
		res := Result{DurationMS: elapsed(start), ExitCode: 1}
		writeExecutorError(sink, err)
		return res, err
	}
	// 进程可能在 Start 与 attach 之间已经自然退出；attach 失败不能把一条
	// 本来成功的命令改判为错误。它只影响超时后能清理到多少后代，因此这里
	// 不覆盖命令本身的结果。
	_ = tree.attach(cmd)

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var err error
	select {
	case err = <-done:
	case <-runCtx.Done():
		// 先终止整棵树（含孙进程），再收 Wait 的返回值；不读 Wait 会留僵尸。
		tree.kill()
		err = <-done
	}
	// Wait 返回时管道复制已经结束：冲掉解码器里可能残留的截断字节。
	w.emit("stdout", stdoutDec.Flush())
	w.emit("stderr", stderrDec.Flush())
	res := Result{DurationMS: elapsed(start), ExitCode: 0}

	if runCtx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
		res.ExitCode = 124
		return res, nil
	}
	if ctx.Err() != nil {
		res.ExitCode = 130
		return res, ctx.Err()
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			res.ExitCode = ee.ExitCode()
			if res.ExitCode < 0 {
				res.ExitCode = 1
			}
			return res, nil
		}
		res.ExitCode = 1
		writeExecutorError(sink, err)
		return res, err
	}
	return res, nil
}

func shellCommand(command string) (string, []string) {
	if runtime.GOOS == "windows" {
		// Windows PowerShell 5.1 用 [Console]::OutputEncoding 解码原生进程
		// 的 stdout，也用它编码自己写到管道的输出。但旧式 ANSI 程序
		// （hostname.exe、ipconfig 等）无视控制台代码页，直接输出系统 ANSI
		// 编码（中文系统是 GBK/936）的字节：把 OutputEncoding 设成 UTF-8
		// 会把这些 GBK 字节当 UTF-8 解成 U+FFFD，字节被不可逆地毁掉。
		// 因此这里让 PowerShell 按系统 ANSI 代码页（Encoding.Default）编解码，
		// Go 侧再用 streamDecoder 转成 UTF-8。$OutputEncoding 保留 UTF-8，
		// 那是 PS 管道传给原生进程 stdin 的编码，与输出无关。
		// 输入参数不需要处理：Go 用 CreateProcessW 传参，本来就是 UTF-16，
		// 中文参数能正确送达（已实测 '中文' -eq 码点拼接 为真）。
		const ansiPrelude = "[Console]::OutputEncoding=[System.Text.Encoding]::Default; " +
			"$OutputEncoding=[System.Text.Encoding]::UTF8; "
		return "powershell.exe", []string{
			"-NoLogo", "-NoProfile", "-NonInteractive",
			"-ExecutionPolicy", "Bypass", "-Command", ansiPrelude + command,
		}
	}
	// Linux/macOS：优先 bash —— 用户写 [[ ]]、source、依赖 profile 里 PATH 的命令
	// 在 sh 下会静默失败。没有 bash 的精简镜像（Alpine 等）退回 POSIX sh。
	if _, err := exec.LookPath("bash"); err == nil {
		return "bash", []string{"-lc", command}
	}
	return "/bin/sh", []string{"-c", command}
}

type writerSet struct {
	mu   sync.Mutex
	sink func(Chunk)
}

type namedWriter struct {
	stream string
	set    *writerSet
	dec    *streamDecoder // nil 表示直通（非 Windows / 单测直接构造）
}

func (w namedWriter) Write(p []byte) (int, error) {
	if len(p) > 0 {
		data := p
		if w.dec != nil {
			data = w.dec.Write(p)
		} else {
			data = append([]byte(nil), p...)
		}
		w.set.emit(w.stream, data)
	}
	return len(p), nil
}

func (w *writerSet) emit(stream string, data []byte) {
	if w.sink == nil || len(data) == 0 {
		return
	}
	w.mu.Lock()
	w.sink(Chunk{Stream: stream, Data: data})
	w.mu.Unlock()
}

func elapsed(start time.Time) int64 {
	return time.Since(start).Milliseconds()
}
