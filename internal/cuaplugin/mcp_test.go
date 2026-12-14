package cuaplugin

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func toolCalls(state fakeState, tool string) []fakeCall {
	var out []fakeCall
	for _, call := range state.Calls {
		if call.Method == "tools/call" && call.Tool == tool {
			out = append(out, call)
		}
	}
	return out
}

func methodCalls(state fakeState, method string) []fakeCall {
	var out []fakeCall
	for _, call := range state.Calls {
		if call.Method == method {
			out = append(out, call)
		}
	}
	return out
}

func requireOnlySession(t *testing.T, state fakeState, session string) {
	t.Helper()
	for _, call := range state.Calls {
		if call.Method != "tools/call" {
			continue
		}
		if call.Session != session {
			t.Fatalf("tools/call %q carried session %q, want fixed %q (all calls: %+v)",
				call.Tool, call.Session, session, state.Calls)
		}
	}
}

// Covers: handshake success, structuredContent parsing, fixed session id on
// every tools/call, end_session before stdin close.
func TestMCPHandshakeFixedSessionAndCloseOrder(t *testing.T) {
	sc := baseScenario()
	sc["mcp_banner"] = "cua-driver 0.52.0 banner that is not JSON"
	m, scenario := newTestManager(t, sc)

	tree, err := m.Tree(context.Background(), TreeRequest{Window: "HBuilder X"})
	if err != nil {
		t.Fatalf("tree over MCP: %v", err)
	}
	if len(tree.Elements) != 3 || tree.Elements[0].Label != "重新获取" ||
		tree.SnapshotID == "" || !strings.HasPrefix(tree.Elements[0].Token, tree.SnapshotID+":") {
		t.Fatalf("structuredContent elements = %+v (snapshot %q)", tree.Elements, tree.SnapshotID)
	}
	blob := strings.Join(treeElementLabels(tree.Elements), ",")
	if strings.Contains(blob, "RAW MARKDOWN") {
		t.Fatal("content[0].text markdown leaked into elements")
	}

	click, err := m.Click(context.Background(), ClickRequest{Window: "HBuilder X", Element: "重新获取"})
	if err != nil {
		t.Fatalf("click over MCP: %v", err)
	}
	if click.Element.Label != "重新获取" || click.Retried {
		t.Fatalf("click = %+v", click)
	}

	state := readFakeState(t, scenario)
	if state.Processes != 1 {
		t.Fatalf("processes = %d, want 1 long-lived child", state.Processes)
	}
	if state.StartCalls != 1 || len(state.StartSessions) != 1 || state.StartSessions[0] != "talon-test" {
		t.Fatalf("start_session = %d %+v, want one talon-test", state.StartCalls, state.StartSessions)
	}
	if len(methodCalls(state, "initialize")) != 1 {
		t.Fatalf("initialize calls = %+v", methodCalls(state, "initialize"))
	}
	if len(methodCalls(state, "notifications/initialized")) != 1 {
		t.Fatalf("initialized notification calls = %+v", methodCalls(state, "notifications/initialized"))
	}
	requireOnlySession(t, state, "talon-test")

	if err := m.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	state = readFakeState(t, scenario)
	if state.EndCalls != 1 {
		t.Fatalf("end_session calls = %d, want 1", state.EndCalls)
	}
	if state.EOFCount != 1 {
		t.Fatalf("eof count = %d, want 1", state.EOFCount)
	}
	endIndex, eofIndex := -1, -1
	for i, event := range state.Events {
		switch event {
		case "end_session":
			endIndex = i
		case "eof":
			eofIndex = i
		}
	}
	if endIndex < 0 || eofIndex < 0 || endIndex > eofIndex {
		t.Fatalf("events = %+v, want end_session before stdin EOF", state.Events)
	}
}

func treeElementLabels(elements []Element) []string {
	out := make([]string, 0, len(elements))
	for _, element := range elements {
		out = append(out, element.Label)
	}
	return out
}

// Covers: initialize timeout -> CUA_TIMEOUT; the next non-lifecycle call
// rebuilds and re-declares the same session id.
func TestMCPInitializeTimeoutReturnsCUATimeoutAndRebuilds(t *testing.T) {
	sc := baseScenario()
	sc["mcp_initialize_sleep_ms"] = 2000
	m, scenario := newTestManager(t, sc)

	_, err := m.Tree(context.Background(), TreeRequest{Window: "HBuilder X", TimeoutMS: 800})
	var pluginErr *Error
	if !errors.As(err, &pluginErr) || pluginErr.Code != CodeTimeout {
		t.Fatalf("first tree err = %v, want CUA_TIMEOUT", err)
	}
	state := readFakeState(t, scenario)
	if state.Processes != 1 || state.StartCalls != 0 {
		t.Fatalf("after initialize timeout: processes=%d start_calls=%d, want 1/0",
			state.Processes, state.StartCalls)
	}

	tree, err := m.Tree(context.Background(), TreeRequest{Window: "HBuilder X", TimeoutMS: 2000})
	if err != nil {
		t.Fatalf("rebuilt tree: %v", err)
	}
	if len(tree.Elements) != 3 {
		t.Fatalf("rebuilt elements = %+v", tree.Elements)
	}
	state = readFakeState(t, scenario)
	if state.Processes != 2 {
		t.Fatalf("processes = %d, want one rebuild", state.Processes)
	}
	if state.StartCalls != 1 || len(state.StartSessions) != 1 || state.StartSessions[0] != "talon-test" {
		t.Fatalf("start_session after rebuild = %d %+v", state.StartCalls, state.StartSessions)
	}
	requireOnlySession(t, state, "talon-test")
}

// Covers: a dropped transport on a read-only tool rebuilds once, replays
// start_session with the SAME id, and replays get_window_state once.
func TestMCPReadOnlyReplayRebuildsAndReplaysStartSession(t *testing.T) {
	sc := baseScenario()
	sc["mcp_crash_tool"] = "get_window_state"
	sc["mcp_crash_times"] = 1
	m, scenario := newTestManager(t, sc)

	tree, err := m.Tree(context.Background(), TreeRequest{Window: "HBuilder X"})
	if err != nil {
		t.Fatalf("tree after read-only reconnect: %v", err)
	}
	if len(tree.Elements) != 3 {
		t.Fatalf("elements = %+v", tree.Elements)
	}

	state := readFakeState(t, scenario)
	if state.Processes != 2 {
		t.Fatalf("processes = %d, want one rebuild", state.Processes)
	}
	if state.StartCalls != 2 || len(state.StartSessions) != 2 {
		t.Fatalf("start_session replays = %d %+v, want 2", state.StartCalls, state.StartSessions)
	}
	if state.StartSessions[0] != "talon-test" || state.StartSessions[1] != "talon-test" {
		t.Fatalf("session id changed across rebuild: %+v", state.StartSessions)
	}
	gets := toolCalls(state, "get_window_state")
	if len(gets) != 2 {
		t.Fatalf("get_window_state calls = %d, want crash + one replay", len(gets))
	}
	if gets[0].Process == gets[1].Process {
		t.Fatalf("replay did not use a rebuilt process: %+v", gets)
	}
	if state.TreeCalls != 2 {
		t.Fatalf("tree calls = %d, want 2", state.TreeCalls)
	}
	requireOnlySession(t, state, "talon-test")
}

// Covers: read-only replay is attempted at most once; a second failure is
// CUA_UNAVAILABLE with no third process.
func TestMCPReadOnlyReplayOnlyOnce(t *testing.T) {
	sc := baseScenario()
	sc["mcp_crash_tool"] = "get_window_state"
	sc["mcp_crash_times"] = 2
	m, scenario := newTestManager(t, sc)

	_, err := m.Tree(context.Background(), TreeRequest{Window: "HBuilder X"})
	var pluginErr *Error
	if !errors.As(err, &pluginErr) || pluginErr.Code != CodeUnavailable {
		t.Fatalf("tree err = %v, want CUA_UNAVAILABLE", err)
	}
	state := readFakeState(t, scenario)
	if state.Processes != 2 {
		t.Fatalf("processes = %d, want exactly one rebuild", state.Processes)
	}
	if state.StartCalls != 2 || len(state.StartSessions) != 2 {
		t.Fatalf("start_session calls = %d %+v, want 2", state.StartCalls, state.StartSessions)
	}
	if gets := toolCalls(state, "get_window_state"); len(gets) != 2 {
		t.Fatalf("get_window_state attempts = %d, want original + one replay", len(gets))
	}
}

// Covers: a write action is NEVER replayed after a transport failure, even
// though the response was lost and the action may have run.
func TestMCPWriteActionNeverReplayed(t *testing.T) {
	sc := baseScenario()
	sc["mcp_crash_tool"] = "click"
	sc["mcp_crash_times"] = 1
	m, scenario := newTestManager(t, sc)

	if _, err := m.Tree(context.Background(), TreeRequest{Window: "HBuilder X"}); err != nil {
		t.Fatalf("initial tree: %v", err)
	}

	_, err := m.Click(context.Background(), ClickRequest{Window: "HBuilder X", Element: "重新获取"})
	var pluginErr *Error
	if !errors.As(err, &pluginErr) || pluginErr.Code != CodeUnavailable {
		t.Fatalf("click err = %v, want CUA_UNAVAILABLE", err)
	}
	if !strings.Contains(pluginErr.Detail, "not replayed") {
		t.Fatalf("detail = %q, want explicit not-replayed outcome", pluginErr.Detail)
	}

	state := readFakeState(t, scenario)
	if state.ClickCalls != 1 {
		t.Fatalf("click calls = %d, want exactly 1 (no replay)", state.ClickCalls)
	}
	if len(toolCalls(state, "click")) != 1 {
		t.Fatalf("click MCP requests = %+v, want exactly 1", toolCalls(state, "click"))
	}
	if state.Processes != 1 || state.StartCalls != 1 {
		t.Fatalf("write failure rebuilt the transport: processes=%d start=%d",
			state.Processes, state.StartCalls)
	}

	// A later read rebuilds the transport (and re-declares the session), but
	// the click is still never resent.
	if _, err := m.Tree(context.Background(), TreeRequest{Window: "HBuilder X"}); err != nil {
		t.Fatalf("tree after click disconnect: %v", err)
	}
	state = readFakeState(t, scenario)
	if state.Processes != 2 || state.StartCalls != 2 {
		t.Fatalf("rebuild after click: processes=%d start=%d, want 2/2",
			state.Processes, state.StartCalls)
	}
	if state.ClickCalls != 1 || len(toolCalls(state, "click")) != 1 {
		t.Fatalf("click was replayed after rebuild: %+v", state.Calls)
	}
	if state.StartSessions[0] != state.StartSessions[1] {
		t.Fatalf("session id changed on rebuild: %+v", state.StartSessions)
	}
}

// Covers: timeout -> CUA_TIMEOUT and suspect connection; the next non-lifecycle
// call rebuilds before running and re-sends start_session.
func TestMCPTimeoutMarksSuspectAndRebuildsBeforeNextCall(t *testing.T) {
	sc := baseScenario()
	sc["mcp_sleep_tool"] = "get_window_state"
	sc["mcp_sleep_ms"] = 2000
	m, scenario := newTestManager(t, sc)

	_, err := m.Tree(context.Background(), TreeRequest{Window: "HBuilder X", TimeoutMS: 800})
	var pluginErr *Error
	if !errors.As(err, &pluginErr) || pluginErr.Code != CodeTimeout {
		t.Fatalf("first tree err = %v, want CUA_TIMEOUT", err)
	}
	state := readFakeState(t, scenario)
	if state.Processes != 1 || state.StartCalls != 1 {
		t.Fatalf("timeout handshake: processes=%d start=%d, want 1/1",
			state.Processes, state.StartCalls)
	}

	start := time.Now()
	tree, err := m.Tree(context.Background(), TreeRequest{Window: "HBuilder X", TimeoutMS: 2000})
	if err != nil {
		t.Fatalf("tree after timeout: %v", err)
	}
	if len(tree.Elements) != 3 || time.Since(start) > 3*time.Second {
		t.Fatalf("second tree elements=%d elapsed=%s", len(tree.Elements), time.Since(start))
	}
	state = readFakeState(t, scenario)
	if state.Processes != 2 {
		t.Fatalf("processes = %d, want one rebuild", state.Processes)
	}
	if state.StartCalls != 2 || len(state.StartSessions) != 2 {
		t.Fatalf("start_session calls = %d %+v, want 2", state.StartCalls, state.StartSessions)
	}
	if state.StartSessions[0] != "talon-test" || state.StartSessions[1] != "talon-test" {
		t.Fatalf("session id changed after timeout rebuild: %+v", state.StartSessions)
	}
	if state.TreeCalls != 2 {
		t.Fatalf("tree calls = %d, want timed-out + retried", state.TreeCalls)
	}
	requireOnlySession(t, state, "talon-test")
}

// The MCP runtime does not require the one-shot CLI's daemon socket. When the
// status probe cannot classify the daemon ("unknown"), the MCP handshake is
// allowed to decide instead of being blocked before spawn.
func TestUnknownDaemonAllowsMCP(t *testing.T) {
	sc := baseScenario()
	sc["status"] = "error"
	m, scenario := newTestManager(t, sc)

	tree, err := m.Tree(context.Background(), TreeRequest{Window: "HBuilder X"})
	if err != nil {
		t.Fatalf("tree with unknown CLI daemon status: %v", err)
	}
	if len(tree.Elements) != 3 {
		t.Fatalf("elements = %+v", tree.Elements)
	}
	state := readFakeState(t, scenario)
	if state.Processes != 1 || state.StartCalls != 1 {
		t.Fatalf("MCP was not used: processes=%d start=%d", state.Processes, state.StartCalls)
	}
}

// Covers the documented degradation: when MCP cannot start, Tree may use one
// read-only `cua-driver call` path, but click must not (element tokens from a
// one-shot process are unusable, and write actions are never replayed).
func TestCLIFallbackIsReadOnly(t *testing.T) {
	sc := baseScenario()
	m, scenario := newTestManagerWithDriver(t, sc, fakeDriver(t))

	tree, err := m.Tree(context.Background(), TreeRequest{Window: "HBuilder X"})
	if err != nil {
		t.Fatalf("tree via read-only CLI fallback: %v", err)
	}
	if len(tree.Elements) != 3 || tree.Elements[0].Label != "重新获取" {
		t.Fatalf("fallback tree = %+v", tree.Elements)
	}

	_, err = m.Click(context.Background(), ClickRequest{Window: "HBuilder X", Element: "重新获取"})
	var pluginErr *Error
	if !errors.As(err, &pluginErr) || pluginErr.Code != CodeUnavailable {
		t.Fatalf("click err = %v, want CUA_UNAVAILABLE", err)
	}
	if !strings.Contains(strings.ToLower(pluginErr.Detail), "mcp") {
		t.Fatalf("detail = %q, want MCP unavailability", pluginErr.Detail)
	}
	if state := readFakeState(t, scenario); state.ClickCalls != 0 {
		t.Fatalf("click reached the one-shot CLI fallback: %+v", state)
	}
}
