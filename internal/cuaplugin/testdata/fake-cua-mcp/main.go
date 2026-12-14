// Command fake-cua-mcp is a contract-test double for `cua-driver mcp`.
//
// It implements the same line-delimited JSON-RPC 2.0 stdio transport Talon
// speaks (initialize -> notifications/initialized -> tools/call), keeps the
// per-process snapshot and session state alive for the lifetime of the child,
// and persists counters to <scenario>.state.json so tests can assert what the
// client actually sent across process restarts.
//
// Scenario keys used by the MCP tests (all other keys match fake-cua-driver):
//
//	mcp_banner                  non-JSON stdout line emitted before JSON-RPC
//	mcp_exit_on_start           exit immediately after start (no handshake)
//	mcp_initialize_sleep_ms     delay initialize before responding
//	mcp_initialize_sleep_times  how many processes sleep (default 1)
//	mcp_initialize_error        return a JSON-RPC error for initialize
//	mcp_crash_tool              exit without responding on this tool
//	mcp_crash_times             how many crashes across processes (default 1)
//	mcp_sleep_tool              execute this tool, then stall before responding
//	mcp_sleep_ms                stall duration (default 2000)
//	mcp_sleep_times             how many stalls across processes (default 1)
//
// It is testdata: it is never built into Talon.
package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Scenario struct {
	Version       string           `json:"version"`
	ManifestError string           `json:"manifest_error"`
	Status        string           `json:"status"`
	Windows       []Window         `json:"windows"`
	Trees         map[string]*Tree `json:"trees"`
	DefaultTree   *Tree            `json:"default_tree"`
	ClickMode     string           `json:"click_mode"`
	CallSleepMS   int              `json:"call_sleep_ms"`

	MCPBanner               string `json:"mcp_banner"`
	MCPExitOnStart          bool   `json:"mcp_exit_on_start"`
	MCPInitializeSleepMS    int    `json:"mcp_initialize_sleep_ms"`
	MCPInitializeSleepTimes int    `json:"mcp_initialize_sleep_times"`
	MCPInitializeError      string `json:"mcp_initialize_error"`
	MCPCrashTool            string `json:"mcp_crash_tool"`
	MCPCrashTimes           int    `json:"mcp_crash_times"`
	MCPSleepTool            string `json:"mcp_sleep_tool"`
	MCPSleepMS              int    `json:"mcp_sleep_ms"`
	MCPSleepTimes           int    `json:"mcp_sleep_times"`
}

type Window struct {
	PID        int    `json:"pid"`
	WindowID   int64  `json:"window_id"`
	Title      string `json:"title"`
	IsOnScreen bool   `json:"is_on_screen"`
	Minimized  bool   `json:"minimized"`
	ZIndex     int    `json:"z_index"`
}

type Tree struct {
	Elements  []Element `json:"elements"`
	Truncated bool      `json:"truncated"`
}

type Element struct {
	Index   int            `json:"index"`
	Role    string         `json:"role"`
	Label   string         `json:"label"`
	Value   string         `json:"value"`
	Frame   map[string]any `json:"frame"`
	Actions []string       `json:"actions"`
}

type CallRecord struct {
	Process int    `json:"process"`
	Method  string `json:"method"`
	Tool    string `json:"tool,omitempty"`
	Session string `json:"session,omitempty"`
}

type State struct {
	Snapshot    int      `json:"snapshot"`
	TreeCalls   int      `json:"tree_calls"`
	ClickCalls  int      `json:"click_calls"`
	ClickTokens []string `json:"click_tokens"`

	Processes     int          `json:"mcp_processes"`
	StartCalls    int          `json:"start_session_calls"`
	EndCalls      int          `json:"end_session_calls"`
	StartSessions []string     `json:"start_session_ids"`
	Calls         []CallRecord `json:"mcp_calls"`

	CrashCount       int `json:"mcp_crash_count"`
	SleepCount       int `json:"mcp_sleep_count"`
	InitializeSleeps int `json:"mcp_initialize_sleeps"`

	Events   []string `json:"events"`
	EOFCount int      `json:"eof_count"`
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

var (
	scenarioPath string
	stateMu      = make(chan struct{}, 1)
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "fake-cua-mcp: missing subcommand")
		os.Exit(2)
	}
	scenarioPath = strings.TrimSpace(os.Getenv("FAKE_CUA_SCENARIO"))
	sc := loadScenario()
	switch os.Args[1] {
	case "manifest":
		manifest(sc)
	case "status":
		status(sc)
	case "call":
		call(sc)
	case "mcp":
		mcp(sc)
	case "stop":
		fmt.Println("Cua Driver daemon stopped")
	case "serve":
		fmt.Println("fake cua-driver serving")
		time.Sleep(30 * time.Second)
	case "autostart":
		fmt.Println("fake autostart: " + strings.Join(os.Args[2:], " "))
	case "check-update":
		fmt.Println(`{"current":"` + version(sc) + `","latest":"` + version(sc) + `","update_available":false}`)
	case "list-tools", "describe", "doctor":
		fmt.Println(`{"fake":true}`)
	default:
		fmt.Fprintf(os.Stderr, "fake-cua-mcp: unknown subcommand %q\n", os.Args[1])
		os.Exit(2)
	}
}

func version(sc Scenario) string {
	if strings.TrimSpace(sc.Version) == "" {
		return "0.52.0"
	}
	return sc.Version
}

func loadScenario() Scenario {
	var sc Scenario
	if scenarioPath == "" {
		return sc
	}
	data, err := os.ReadFile(scenarioPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fake-cua-mcp: cannot read scenario: %v\n", err)
		os.Exit(2)
	}
	if err := json.Unmarshal(data, &sc); err != nil {
		fmt.Fprintf(os.Stderr, "fake-cua-mcp: invalid scenario: %v\n", err)
		os.Exit(2)
	}
	return sc
}

func manifest(sc Scenario) {
	if sc.ManifestError != "" {
		fmt.Fprintln(os.Stderr, "fake manifest failure: "+sc.ManifestError)
		os.Exit(1)
	}
	exe, _ := os.Executable()
	encodeLine(map[string]any{
		"binary_path":    exe,
		"binary_version": version(sc),
		"schema_version": "1",
		"subcommands": []any{
			map[string]any{"name": "mcp"},
			map[string]any{"name": "call"},
			map[string]any{"name": "status"},
		},
	})
}

func status(sc Scenario) {
	switch strings.ToLower(strings.TrimSpace(sc.Status)) {
	case "stopped", "not running":
		fmt.Fprintln(os.Stderr, "Cua Driver daemon is not running")
		os.Exit(1)
	case "unhealthy":
		fmt.Fprintln(os.Stderr, "Cua Driver daemon is unhealthy")
		os.Exit(1)
	case "error":
		fmt.Fprintln(os.Stderr, "connect to named pipe: access denied")
		os.Exit(1)
	default:
		fmt.Println("Cua Driver daemon is running")
	}
}

// ------------------------------------------------------------------ one-shot CLI

func call(sc Scenario) {
	if len(os.Args) < 4 {
		fmt.Fprintln(os.Stderr, "fake-cua-mcp: call requires <tool> <json>")
		os.Exit(2)
	}
	if sc.CallSleepMS > 0 {
		fmt.Fprintln(os.Stderr, "fake-cua-mcp: sleeping before call")
		time.Sleep(time.Duration(sc.CallSleepMS) * time.Millisecond)
	}
	tool := os.Args[2]
	var args map[string]any
	if err := json.Unmarshal([]byte(os.Args[3]), &args); err != nil {
		encodeLine(toolResult(nil, "invalid JSON arguments: "+err.Error(), "invalid_arguments", err.Error()))
		os.Exit(1)
	}
	state := loadState()
	structured, text, code, message := runTool(sc, &state, tool, args)
	saveState(&state)
	if code != "" {
		encodeLine(toolResult(nil, message, code, message))
		os.Exit(1)
	}
	encodeLine(toolResult(structured, text, "", ""))
}

// ------------------------------------------------------------------ MCP stdio

func mcp(sc Scenario) {
	state := loadState()
	state.Processes++
	process := state.Processes
	state.Events = append(state.Events, fmt.Sprintf("process:%d", process))
	saveState(&state)

	if sc.MCPBanner != "" {
		fmt.Println(sc.MCPBanner)
	}
	if sc.MCPExitOnStart {
		os.Exit(3)
	}

	activeSession := ""
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if line[0] != '{' {
			fmt.Fprintf(os.Stderr, "fake-cua-mcp: ignoring non-JSON stdin line %q\n", line)
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			writeRPCError(req.ID, -32700, "parse error")
			continue
		}
		switch req.Method {
		case "initialize":
			record(&state, process, req.Method, "", "")
			saveState(&state)
			sleepInitialize(&sc, &state)
			if sc.MCPInitializeError != "" {
				writeRPCError(req.ID, -32603, sc.MCPInitializeError)
				continue
			}
			writeRPCResult(req.ID, map[string]any{
				"protocolVersion": "2025-06-18",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "fake-cua-mcp", "version": version(sc)},
			})
		case "notifications/initialized":
			record(&state, process, req.Method, "", "")
			saveState(&state)
		case "notifications/cancelled":
			record(&state, process, req.Method, "", "")
			saveState(&state)
		case "ping":
			writeRPCResult(req.ID, map[string]any{})
		case "tools/list":
			writeRPCResult(req.ID, map[string]any{"tools": []any{}})
		case "tools/call":
			handleToolCall(sc, &state, process, &activeSession, req)
		default:
			writeRPCError(req.ID, -32601, "method not found: "+req.Method)
		}
	}
	// stdin closed by the client: this is the EOF event the close-order test
	// looks for.
	state.Events = append(state.Events, "eof")
	state.EOFCount++
	saveState(&state)
}

func handleToolCall(sc Scenario, state *State, process int, activeSession *string, req rpcRequest) {
	var params struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		writeRPCError(req.ID, -32602, "invalid tools/call params")
		return
	}
	session := stringArg(params.Arguments, "session")
	record(state, process, "tools/call", params.Name, session)
	saveState(state)

	switch params.Name {
	case "start_session":
		if session == "" {
			writeRPCResult(req.ID, toolResult(nil, "start_session requires session", "session_required", "start_session requires session"))
			return
		}
		*activeSession = session
		state.StartCalls++
		state.StartSessions = append(state.StartSessions, session)
		saveState(state)
		writeRPCResult(req.ID, toolResult(map[string]any{"ok": true, "session": session},
			"session started: "+session, "", ""))
		return
	case "end_session":
		state.EndCalls++
		state.Events = append(state.Events, "end_session")
		*activeSession = ""
		saveState(state)
		writeRPCResult(req.ID, toolResult(map[string]any{"ok": true}, "session ended", "", ""))
		return
	}

	// Every ordinary tool call must carry the fixed session declared by
	// start_session. After a transport rebuild the old process is gone, so a
	// client that forgets to replay start_session gets a hard error here.
	if *activeSession == "" || session != *activeSession {
		saveState(state)
		writeRPCResult(req.ID, toolResult(nil,
			fmt.Sprintf("session_required: got %q, active %q", session, *activeSession),
			"session_required",
			fmt.Sprintf("session_required: got %q, active %q", session, *activeSession)))
		return
	}

	structured, text, code, message := runTool(sc, state, params.Name, params.Arguments)
	saveState(state)

	if crashTool(sc, state, params.Name) {
		os.Exit(7)
	}
	stallTool(sc, state, params.Name)

	if code != "" {
		writeRPCResult(req.ID, toolResult(structured, message, code, message))
		return
	}
	writeRPCResult(req.ID, toolResult(structured, text, "", ""))
}

func record(state *State, process int, method, tool, session string) {
	state.Calls = append(state.Calls, CallRecord{
		Process: process,
		Method:  method,
		Tool:    tool,
		Session: session,
	})
}

func sleepInitialize(sc *Scenario, state *State) {
	if sc.MCPInitializeSleepMS <= 0 {
		return
	}
	times := sc.MCPInitializeSleepTimes
	if times <= 0 {
		times = 1
	}
	if state.InitializeSleeps >= times {
		return
	}
	state.InitializeSleeps++
	saveState(state)
	time.Sleep(time.Duration(sc.MCPInitializeSleepMS) * time.Millisecond)
}

func crashTool(sc Scenario, state *State, tool string) bool {
	if sc.MCPCrashTool == "" || tool != sc.MCPCrashTool {
		return false
	}
	times := sc.MCPCrashTimes
	if times <= 0 {
		times = 1
	}
	if state.CrashCount >= times {
		return false
	}
	state.CrashCount++
	saveState(state)
	return true
}

func stallTool(sc Scenario, state *State, tool string) {
	if sc.MCPSleepTool == "" || tool != sc.MCPSleepTool {
		return
	}
	times := sc.MCPSleepTimes
	if times <= 0 {
		times = 1
	}
	if state.SleepCount >= times {
		return
	}
	state.SleepCount++
	saveState(state)
	delay := sc.MCPSleepMS
	if delay <= 0 {
		delay = 2000
	}
	time.Sleep(time.Duration(delay) * time.Millisecond)
}

// ------------------------------------------------------------------ tools

func runTool(sc Scenario, state *State, tool string, args map[string]any) (map[string]any, string, string, string) {
	switch tool {
	case "list_windows":
		return listWindows(sc, args)
	case "list_apps":
		return listApps(sc)
	case "debug_window_info":
		return debugWindowInfo(sc, args)
	case "get_window_state":
		return getWindowState(sc, state, args)
	case "click":
		return clickTool(sc, state, args)
	default:
		return nil, "", "unknown_tool", "unknown tool " + tool
	}
}

func listWindows(sc Scenario, args map[string]any) (map[string]any, string, string, string) {
	pid := intArg(args, "pid")
	var windows []any
	for _, win := range sc.Windows {
		if pid > 0 && win.PID != pid {
			continue
		}
		windows = append(windows, windowMap(win))
	}
	if windows == nil {
		windows = []any{}
	}
	return map[string]any{"windows": windows}, fmt.Sprintf("%d windows", len(windows)), "", ""
}

func listApps(sc Scenario) (map[string]any, string, string, string) {
	byPID := make(map[int][]any)
	for _, win := range sc.Windows {
		byPID[win.PID] = append(byPID[win.PID], windowMap(win))
	}
	var apps []any
	for pid, windows := range byPID {
		apps = append(apps, map[string]any{
			"pid":     pid,
			"name":    fmt.Sprintf("app-%d", pid),
			"running": true,
			"windows": windows,
		})
	}
	if apps == nil {
		apps = []any{}
	}
	return map[string]any{"apps": apps}, fmt.Sprintf("%d apps", len(apps)), "", ""
}

func debugWindowInfo(sc Scenario, args map[string]any) (map[string]any, string, string, string) {
	pid := intArg(args, "pid")
	var windows []any
	for _, win := range sc.Windows {
		if pid > 0 && win.PID != pid {
			continue
		}
		windows = append(windows, windowMap(win))
	}
	return map[string]any{"pid": pid, "windows": windows}, "debug window info", "", ""
}

func getWindowState(sc Scenario, state *State, args map[string]any) (map[string]any, string, string, string) {
	pid := intArg(args, "pid")
	wid := int64Arg(args, "window_id")
	key := fmt.Sprintf("%d:%d", pid, wid)
	tree := sc.Trees[key]
	if tree == nil {
		tree = sc.DefaultTree
	}
	if tree == nil {
		return nil, "", "window_target_not_found", fmt.Sprintf("no fake tree for %s", key)
	}
	max := intArg(args, "max_elements")
	if max <= 0 {
		max = 250
	}
	query := stringArg(args, "query")
	state.Snapshot++
	state.TreeCalls++
	sid := fmt.Sprintf("s%08x", state.Snapshot)
	previous := ""
	if state.Snapshot > 1 {
		previous = fmt.Sprintf("s%08x", state.Snapshot-1)
	}

	filtered := filterElements(tree.Elements, query)
	truncated := tree.Truncated || len(filtered) > max
	if len(filtered) > max {
		filtered = filtered[:max]
	}
	elements := make([]any, 0, len(filtered))
	for _, element := range filtered {
		frame := element.Frame
		if frame == nil {
			frame = map[string]any{"x": 0, "y": 0, "width": 0, "height": 0}
		}
		elements = append(elements, map[string]any{
			"element_index": element.Index,
			"element_token": fmt.Sprintf("%s:%d", sid, element.Index),
			"role":          element.Role,
			"label":         element.Label,
			"value":         element.Value,
			"frame":         frame,
			"actions":       element.Actions,
		})
	}
	structured := map[string]any{
		"snapshot_id":            sid,
		"elements":               elements,
		"truncated":              truncated,
		"elements_complete":      !truncated,
		"total_element_count":    len(tree.Elements),
		"returned_element_count": len(elements),
		"window_title":           windowTitle(sc, pid, wid),
		"ui_tree_revision":       state.Snapshot,
	}
	if previous != "" {
		structured["invalidated_snapshot_ids"] = []string{previous}
	}
	if outPath := stringArg(args, "screenshot_out_file"); outPath != "" {
		if err := writeTinyPNG(outPath); err == nil {
			structured["screenshot_file_path"] = outPath
		}
	}
	return structured, "snapshot_id: " + sid + "\nRAW MARKDOWN SHOULD NOT LEAK [1]", "", ""
}

func clickTool(sc Scenario, state *State, args map[string]any) (map[string]any, string, string, string) {
	token := stringArg(args, "element_token")
	state.ClickCalls++
	state.ClickTokens = append(state.ClickTokens, token)
	mode := strings.ToLower(strings.TrimSpace(sc.ClickMode))
	if mode == "stale_always" || (mode == "stale_once" && state.ClickCalls == 1) {
		return nil, "", "stale_element_token", "stale_element_token: snapshot was replaced"
	}
	if mode == "invalidated_once" && state.ClickCalls == 1 {
		return map[string]any{
			"path":                     "ax",
			"effect":                   "confirmed",
			"verified":                 true,
			"invalidated_snapshot_ids": []string{fmt.Sprintf("s%08x", state.Snapshot)},
		}, "clicked " + token, "", ""
	}
	return map[string]any{
		"path":     "ax",
		"effect":   "confirmed",
		"verified": true,
	}, "clicked " + token, "", ""
}

func filterElements(elements []Element, query string) []Element {
	query = strings.TrimSpace(query)
	if query == "" {
		return append([]Element(nil), elements...)
	}
	var terms []string
	for _, part := range strings.Split(query, "|") {
		if part = strings.ToLower(strings.TrimSpace(part)); part != "" {
			terms = append(terms, part)
		}
	}
	var out []Element
	for _, element := range elements {
		label := strings.ToLower(element.Label)
		for _, term := range terms {
			if strings.Contains(label, term) {
				out = append(out, element)
				break
			}
		}
	}
	return out
}

func windowMap(win Window) map[string]any {
	return map[string]any{
		"window_id":    win.WindowID,
		"pid":          win.PID,
		"title":        win.Title,
		"app_name":     fmt.Sprintf("app-%d", win.PID),
		"is_on_screen": win.IsOnScreen,
		"minimized":    win.Minimized,
		"z_index":      win.ZIndex,
	}
}

func windowTitle(sc Scenario, pid int, wid int64) string {
	for _, win := range sc.Windows {
		if win.PID == pid && win.WindowID == wid {
			return win.Title
		}
	}
	return ""
}

// ------------------------------------------------------------------ JSON output

func toolResult(structured map[string]any, text, code, message string) map[string]any {
	content := []any{map[string]any{"type": "text", "text": text}}
	if code != "" && text == "" {
		content[0] = map[string]any{"type": "text", "text": message}
	}
	result := map[string]any{
		"content": content,
		"isError": code != "",
	}
	if structured != nil {
		result["structuredContent"] = structured
	}
	if code != "" {
		result["structuredContent"] = map[string]any{"code": code, "message": message}
	}
	return result
}

func writeRPCResult(id json.RawMessage, result any) {
	encodeLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func writeRPCError(id json.RawMessage, code int, message string) {
	encodeLine(map[string]any{"jsonrpc": "2.0", "id": id, "error": rpcError{Code: code, Message: message}})
}

func encodeLine(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(os.Stderr, "fake-cua-mcp: encode: %v\n", err)
	}
}

// ------------------------------------------------------------------ state

func statePath() string {
	if scenarioPath == "" {
		return filepath.Join(os.TempDir(), "fake-cua-mcp.state.json")
	}
	return scenarioPath + ".state.json"
}

func lockState() {
	stateMu <- struct{}{}
}

func unlockState() {
	<-stateMu
}

func loadState() State {
	lockState()
	defer unlockState()
	var state State
	data, err := os.ReadFile(statePath())
	if err == nil {
		_ = json.Unmarshal(data, &state)
	}
	return state
}

func saveState(state *State) {
	lockState()
	defer unlockState()
	data, err := json.Marshal(state)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(statePath()), 0o755); err != nil {
		return
	}
	_ = os.WriteFile(statePath(), data, 0o644)
}

func writeTinyPNG(path string) error {
	raw, err := base64.StdEncoding.DecodeString(tinyPNG)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}

// ------------------------------------------------------------------ helpers

func stringArg(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return v
	}
	return ""
}

func intArg(args map[string]any, key string) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		n, _ := strconv.Atoi(v)
		return n
	}
	return 0
}

func int64Arg(args map[string]any, key string) int64 {
	switch v := args[key].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case string:
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	}
	return 0
}
