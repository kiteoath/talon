package main

// `talon exec` is the shell-only execution entry point: one command in, the
// remote output and exit code out. It is deliberately a thin client of the
// hub's management API and reuses internal/mcp's HTTP client instead of
// carrying a second implementation of authentication or error mapping.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"talon/internal/config"
	"talon/internal/mcp"
)

const (
	execDefaultHub     = "http://127.0.0.1:18790"
	execDefaultTimeout = 30 * time.Second
	// execRequestMargin keeps the CLI's own deadline behind the hub's timer so
	// the hub's TIMEOUT reply can still be read and reported.
	execRequestMargin = 20 * time.Second
	// execNoTimeoutMS is a sentinel for --timeout 0. The hub's /invoke applies
	// a historical 20 s default to timeout_ms<=0 (and the executor applies its
	// own 30 s default to params.timeout_ms<=0), so a literal zero cannot mean
	// "no deadline" on this endpoint. 100 years is far beyond any real command
	// and stays inside time.Duration's range.
	execNoTimeoutMS int64 = 100 * 365 * 24 * 60 * 60 * 1000
)

const execUsageText = `Usage:
  talon exec [--hub <url>] [--token <tok>] [--data-dir <path>] [--session <name>]
             [--host <id>] (--command <cmd> | --command -)
             [--cwd <path>] [--timeout 30s] [--json] [--stream]

Runs one shell.exec through the hub. The remote output is written to stdout
unchanged and the process exit code is the remote exit code. Hub errors exit 1;
missing or conflicting arguments exit 2.

  --hub <url>        hub management API URL (default http://127.0.0.1:18790)
  --token <tok>      hub token (default $TALON_HUB_TOKEN, then config.toml)
  --data-dir <path>  data directory for config.toml (default: talon.exe's dir)
  --session <name>   session sent on /invoke (default "cli")
  --host <id>        node id or name (default "local")
  --command <cmd>    command to run; "-" reads the whole command from stdin
  --cwd <path>       working directory, passed as params.cwd
  --timeout <dur>    Go duration such as 30s or 5m; 0 disables it (default 30s)
  --json             print one JSON object instead of the raw output
  --stream           stream stdout/stderr live, unframed (incompatible with --json)
`

// execResult is the one-line --json shape. A struct keeps key order stable.
type execResult struct {
	ExecID     string `json:"exec_id"`
	OK         bool   `json:"ok"`
	ExitCode   int    `json:"exit_code"`
	DurationMS int64  `json:"duration_ms"`
	Output     string `json:"output"`
}

func runExec(args []string) int {
	fs := flag.NewFlagSet("exec", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	hub := fs.String("hub", execDefaultHub, "hub management API URL")
	token := fs.String("token", "", "hub token (or set TALON_HUB_TOKEN)")
	dataDir := fs.String("data-dir", "", "data directory (default: directory of talon.exe)")
	session := fs.String("session", "cli", "session sent on /invoke")
	host := fs.String("host", "local", "node id or name")
	command := fs.String("command", "", "command to run; \"-\" reads it from stdin")
	cwd := fs.String("cwd", "", "working directory for the command")
	timeout := fs.Duration("timeout", execDefaultTimeout, "execution timeout (0 disables it)")
	jsonOut := fs.Bool("json", false, "print one JSON object instead of raw output")
	stream := fs.Bool("stream", false, "stream stdout/stderr live (incompatible with --json)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(os.Stderr, execUsageText)
			return 0
		}
		fmt.Fprintf(os.Stderr, "talon exec: %v\n\n", err)
		fmt.Fprint(os.Stderr, execUsageText)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "talon exec: unexpected argument %q\n\n", fs.Arg(0))
		fmt.Fprint(os.Stderr, execUsageText)
		return 2
	}
	if *stream && *jsonOut {
		// JSON output and a bare byte stream cannot share the same stdout
		// without corrupting both, so refuse the combination up front.
		fmt.Fprintln(os.Stderr, "talon exec: --stream cannot be combined with --json")
		fmt.Fprint(os.Stderr, execUsageText)
		return 2
	}
	if *timeout < 0 {
		fmt.Fprint(os.Stderr, "talon exec: --timeout must not be negative\n\n")
		fmt.Fprint(os.Stderr, execUsageText)
		return 2
	}

	commandSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "command" {
			commandSet = true
		}
	})
	if !commandSet || *command == "" {
		fmt.Fprint(os.Stderr, "talon exec: --command is required\n\n")
		fmt.Fprint(os.Stderr, execUsageText)
		return 2
	}
	cmdText := *command
	if cmdText == "-" {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintf(os.Stderr, "talon exec: cannot read command from stdin: %v\n", err)
			return 1
		}
		cmdText = strings.TrimRight(string(data), "\r\n")
		if cmdText == "" {
			fmt.Fprint(os.Stderr, "talon exec: --command - received an empty command\n\n")
			fmt.Fprint(os.Stderr, execUsageText)
			return 2
		}
	}

	if *dataDir == "" {
		*dataDir = defaultDataDir()
	}
	values, err := config.Load(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon exec: cannot read config.toml: %v\n", err)
		return 1
	}

	// Token precedence matches `talon mcp`: explicit flag, then the environment
	// variable (keeps the token out of ps), then config.toml. A hub data
	// directory carries node_token; a node data directory carries token.
	resolvedToken := strings.TrimSpace(*token)
	if resolvedToken == "" {
		resolvedToken = strings.TrimSpace(os.Getenv("TALON_HUB_TOKEN"))
	}
	if resolvedToken == "" {
		resolvedToken = values.NodeToken
	}
	if resolvedToken == "" {
		resolvedToken = values.Token
	}

	hubURL := strings.TrimSpace(*hub)
	if hubURL == "" {
		hubURL = execDefaultHub
	}
	sessionName := strings.TrimSpace(*session)
	if sessionName == "" {
		sessionName = "cli"
	}
	hostID := strings.TrimSpace(*host)
	if hostID == "" {
		hostID = "local"
	}

	timeoutMS := execNoTimeoutMS
	if *timeout > 0 {
		timeoutMS = int64(*timeout / time.Millisecond)
		if timeoutMS <= 0 {
			timeoutMS = 1
		}
	}

	params := map[string]any{
		"command":    cmdText,
		"timeout_ms": timeoutMS,
	}
	if *cwd != "" {
		params["cwd"] = *cwd
	}
	body := map[string]any{
		"host":       hostID,
		"action":     "shell.exec",
		"params":     params,
		"session":    sessionName,
		"timeout_ms": timeoutMS,
	}

	if *stream {
		// Pure streaming: no JSON envelope, no duration line, no prefixes.
		// The function owns its request deadline and Ctrl+C handling.
		return runExecStream(hubURL, resolvedToken, body, *timeout)
	}

	ctx := context.Background()
	cancel := func() {}
	if *timeout > 0 {
		requestTimeout := *timeout + execRequestMargin
		if requestTimeout < *timeout { // saturate instead of wrapping negative
			requestTimeout = *timeout
		}
		ctx, cancel = context.WithTimeout(ctx, requestTimeout)
	}
	defer cancel()

	resp, err := mcp.NewClient(hubURL, resolvedToken).Invoke(ctx, body)
	if err != nil {
		return reportExecError(err)
	}

	output := execStringValue(resp, "output")
	exitCode := execIntValue(resp, "exit_code")
	durationMS := execInt64Value(resp, "duration_ms")
	execID := execStringValue(resp, "exec_id")
	ok, present := resp["ok"].(bool)
	if !present {
		ok = exitCode == 0
	}

	if *jsonOut {
		payload, err := json.Marshal(execResult{
			ExecID:     execID,
			OK:         ok,
			ExitCode:   exitCode,
			DurationMS: durationMS,
			Output:     output,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "talon exec: cannot encode JSON result: %v\n", err)
			return 1
		}
		payload = append(payload, '\n')
		if _, err := os.Stdout.Write(payload); err != nil {
			fmt.Fprintf(os.Stderr, "talon exec: cannot write stdout: %v\n", err)
			return 1
		}
	} else if _, err := io.WriteString(os.Stdout, output); err != nil {
		fmt.Fprintf(os.Stderr, "talon exec: cannot write stdout: %v\n", err)
		return 1
	}
	return exitCode
}

func reportExecError(err error) int {
	var hubErr *mcp.HubError
	switch {
	case errors.As(err, &hubErr):
		code := strings.TrimSpace(hubErr.Code)
		if code == "" {
			code = "INTERNAL"
		}
		message := strings.TrimSpace(hubErr.Message)
		if message == "" {
			message = "hub request failed"
		}
		fmt.Fprintf(os.Stderr, "talon exec: %s: %s\n", code, message)
	case errors.Is(err, context.DeadlineExceeded):
		fmt.Fprintln(os.Stderr, "talon exec: HUB_UNREACHABLE: request deadline exceeded")
	case errors.Is(err, context.Canceled):
		fmt.Fprintln(os.Stderr, "talon exec: HUB_UNREACHABLE: request canceled")
	default:
		fmt.Fprintf(os.Stderr, "talon exec: INTERNAL: %v\n", err)
	}
	return 1
}

// The hub encodes numbers as JSON numbers, so a plain json.Unmarshal into
// map[string]any yields float64. These helpers also accept the other numeric
// shapes tests or future transports may produce, and never panic on a
// missing key or an unexpected type.
func execStringValue(obj map[string]any, key string) string {
	s, _ := obj[key].(string)
	return s
}

func execIntValue(obj map[string]any, key string) int {
	return int(execInt64Value(obj, key))
}

func execInt64Value(obj map[string]any, key string) int64 {
	switch n := obj[key].(type) {
	case float64:
		return int64(n)
	case float32:
		return int64(n)
	case int:
		return int64(n)
	case int32:
		return int64(n)
	case int64:
		return n
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i
		}
		if f, err := n.Float64(); err == nil {
			return int64(f)
		}
	}
	return 0
}
