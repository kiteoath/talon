// Command fake-cua-driver is a contract-test double for cua-driver. It
// implements only manifest, status and call (plus harmless pass-throughs) and
// reads its scenario from the JSON file named by FAKE_CUA_SCENARIO.
//
// It is testdata: it is never built into Talon.
package main

import (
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

type State struct {
	Snapshot    int      `json:"snapshot"`
	TreeCalls   int      `json:"tree_calls"`
	ClickCalls  int      `json:"click_calls"`
	ClickTokens []string `json:"click_tokens"`
}

const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

var scenarioPath string

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "fake-cua-driver: missing subcommand")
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
	case "stop":
		fmt.Println("Cua Driver daemon stopped")
	case "serve":
		// Tests do not need a long-running fake daemon; stay alive briefly so
		// a manual experiment can observe detached startup.
		fmt.Println("fake cua-driver serving")
		time.Sleep(30 * time.Second)
	case "autostart":
		fmt.Println("fake autostart: " + strings.Join(os.Args[2:], " "))
	case "check-update":
		fmt.Println(`{"current":"` + version(sc) + `","latest":"` + version(sc) + `","update_available":false}`)
	case "list-tools", "describe", "doctor":
		fmt.Println(`{"fake":true}`)
	default:
		fmt.Fprintf(os.Stderr, "fake-cua-driver: unknown subcommand %q\n", os.Args[1])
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
		fmt.Fprintf(os.Stderr, "fake-cua-driver: cannot read scenario: %v\n", err)
		os.Exit(2)
	}
	if err := json.Unmarshal(data, &sc); err != nil {
		fmt.Fprintf(os.Stderr, "fake-cua-driver: invalid scenario: %v\n", err)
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
	out := map[string]any{
		"binary_path":    exe,
		"binary_version": version(sc),
		"schema_version": "1",
		"subcommands": []any{
			map[string]any{"name": "call"},
			map[string]any{"name": "status"},
			map[string]any{"name": "serve"},
		},
	}
	encode(out)
}

func status(sc Scenario) {
	switch strings.ToLower(strings.TrimSpace(sc.Status)) {
	case "stopped", "not running":
		fmt.Fprintln(os.Stderr, "Cua Driver daemon is not running")
		os.Exit(1)
	case "unhealthy":
		fmt.Fprintln(os.Stderr, "Cua Driver daemon is unhealthy")
		os.Exit(1)
	default:
		fmt.Println("Cua Driver daemon is running")
	}
}

func call(sc Scenario) {
	if len(os.Args) < 4 {
		fmt.Fprintln(os.Stderr, "fake-cua-driver: call requires <tool> <json>")
		os.Exit(2)
	}
	if sc.CallSleepMS > 0 {
		fmt.Fprintln(os.Stderr, "fake-cua-driver: sleeping before call")
		time.Sleep(time.Duration(sc.CallSleepMS) * time.Millisecond)
	}
	tool := os.Args[2]
	var args map[string]any
	if err := json.Unmarshal([]byte(os.Args[3]), &args); err != nil {
		fail("invalid_arguments", "invalid JSON arguments: "+err.Error())
	}
	state := loadState()
	switch tool {
	case "list_windows":
		listWindows(sc, state, args)
	case "list_apps":
		listApps(sc, state)
	case "debug_window_info":
		debugWindowInfo(sc, state, args)
	case "get_window_state":
		getWindowState(sc, state, args)
	case "click":
		click(sc, state, args)
	default:
		fail("unknown_tool", "unknown tool "+tool)
	}
	_ = state
}

func listWindows(sc Scenario, _ State, args map[string]any) {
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
	emit(map[string]any{"windows": windows}, fmt.Sprintf("%d windows", len(windows)), "")
}

func listApps(sc Scenario, _ State) {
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
	emit(map[string]any{"apps": apps}, fmt.Sprintf("%d apps", len(apps)), "")
}

func debugWindowInfo(sc Scenario, _ State, args map[string]any) {
	pid := intArg(args, "pid")
	var windows []any
	for _, win := range sc.Windows {
		if pid > 0 && win.PID != pid {
			continue
		}
		windows = append(windows, windowMap(win))
	}
	emit(map[string]any{"pid": pid, "windows": windows}, "debug window info", "")
}

func getWindowState(sc Scenario, state State, args map[string]any) {
	pid := intArg(args, "pid")
	wid := int64Arg(args, "window_id")
	key := fmt.Sprintf("%d:%d", pid, wid)
	tree := sc.Trees[key]
	if tree == nil {
		tree = sc.DefaultTree
	}
	if tree == nil {
		fail("window_target_not_found", fmt.Sprintf("no fake tree for %s", key))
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
	image := ""
	if boolArg(args, "include_screenshot") {
		image = tinyPNG
	}
	if outPath := stringArg(args, "screenshot_out_file"); outPath != "" {
		if err := writeTinyPNG(outPath); err == nil {
			structured["screenshot_file_path"] = outPath
		}
	}
	saveState(state)
	emit(structured, "snapshot_id: "+sid+"\nRAW MARKDOWN SHOULD NOT LEAK [1]", image)
}

func click(sc Scenario, state State, args map[string]any) {
	token := stringArg(args, "element_token")
	state.ClickCalls++
	state.ClickTokens = append(state.ClickTokens, token)
	mode := strings.ToLower(strings.TrimSpace(sc.ClickMode))
	saveState(state)
	if mode == "stale_always" || (mode == "stale_once" && state.ClickCalls == 1) {
		fail("stale_element_token", "stale_element_token: snapshot was replaced")
	}
	if mode == "invalidated_once" && state.ClickCalls == 1 {
		emit(map[string]any{
			"path":                     "ax",
			"effect":                   "confirmed",
			"verified":                 true,
			"invalidated_snapshot_ids": []string{fmt.Sprintf("s%08x", state.Snapshot)},
		}, "clicked "+token, "")
		return
	}
	emit(map[string]any{
		"path":     "ax",
		"effect":   "confirmed",
		"verified": true,
	}, "clicked "+token, "")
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

func emit(structured map[string]any, text, image string) {
	content := []any{map[string]any{"type": "text", "text": text}}
	if image != "" {
		content = append(content, map[string]any{
			"type":     "image",
			"data":     image,
			"mimeType": "image/png",
		})
	}
	encode(map[string]any{
		"content":           content,
		"structuredContent": structured,
		"isError":           false,
	})
}

func fail(code, message string) {
	encode(map[string]any{
		"content":           []any{map[string]any{"type": "text", "text": message}},
		"structuredContent": map[string]any{"code": code, "message": message},
		"isError":           true,
	})
	os.Exit(1)
}

func encode(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(os.Stderr, "fake-cua-driver: encode: %v\n", err)
		os.Exit(2)
	}
}

func statePath() string {
	if scenarioPath == "" {
		return filepath.Join(os.TempDir(), "fake-cua-driver.state.json")
	}
	return scenarioPath + ".state.json"
}

func loadState() State {
	var state State
	data, err := os.ReadFile(statePath())
	if err == nil {
		_ = json.Unmarshal(data, &state)
	}
	return state
}

func saveState(state State) {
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

func boolArg(args map[string]any, key string) bool {
	v, _ := args[key].(bool)
	return v
}
