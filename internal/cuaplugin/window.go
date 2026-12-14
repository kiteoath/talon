package cuaplugin

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// TreeRequest is the parsed `computer.act {"action":"tree"}` payload.
type TreeRequest struct {
	Window         string
	Query          string
	MaxElements    int
	WithScreenshot bool
	TimeoutMS      int
}

// ClickRequest is the parsed element-addressed `computer.act {"action":"click"}`
// payload.
type ClickRequest struct {
	Window       string
	Element      string
	ElementIndex *int
	SnapshotID   string
	Match        string
	Role         string
	TimeoutMS    int
}

// TreeResult is the compact tree returned to protocol callers. It never
// contains cua-driver's raw markdown or screenshot bytes.
type TreeResult struct {
	Window         WindowInfo `json:"window"`
	SnapshotID     string     `json:"snapshot_id"`
	Truncated      bool       `json:"truncated"`
	Elements       []Element  `json:"elements"`
	ScreenshotPath string     `json:"screenshot_path,omitempty"`
}

// ClickResult reports which element was clicked and whether the automatic
// stale-token retry ran.
type ClickResult struct {
	Window   WindowInfo `json:"window"`
	Element  Element    `json:"element"`
	Retried  bool       `json:"retried"`
	Path     string     `json:"path,omitempty"`
	Effect   string     `json:"effect,omitempty"`
	Verified *bool      `json:"verified,omitempty"`
}

type cacheKey struct {
	PID      int
	WindowID int64
}

type snapshot struct {
	SnapshotID     string
	Window         WindowInfo
	Elements       []Element
	Truncated      bool
	Created        time.Time
	Query          string
	MaxElements    int
	WithScreenshot bool
	ScreenshotPath string
	Stale          bool
}

func (s *snapshot) treeResult(withScreenshot bool) *TreeResult {
	out := &TreeResult{
		Window:     s.Window,
		SnapshotID: s.SnapshotID,
		Truncated:  s.Truncated,
		Elements:   append([]Element(nil), s.Elements...),
	}
	if withScreenshot {
		out.ScreenshotPath = s.ScreenshotPath
	}
	return out
}

// Tree resolves the window, reads one elements-only snapshot and trims the
// response. The latest snapshot is cached per (pid, window_id).
func (m *Manager) Tree(ctx context.Context, req TreeRequest) (*TreeResult, error) {
	if err := m.ensureEnabled(); err != nil {
		return nil, err
	}
	info, err := m.ready(ctx)
	if err != nil {
		return nil, err
	}
	win, err := m.resolveWindow(ctx, info, req.Window, req.TimeoutMS)
	if err != nil {
		return nil, err
	}
	maxElements := normalizeMaxElements(req.MaxElements)
	if cached := m.cacheForTree(win, req.Query, maxElements, req.WithScreenshot); cached != nil {
		return cached.treeResult(req.WithScreenshot), nil
	}
	snap, err := m.takeSnapshot(ctx, info, win, req.Query, maxElements, req.WithScreenshot, req.TimeoutMS)
	if err != nil {
		return nil, err
	}
	return snap.treeResult(req.WithScreenshot), nil
}

// Click implements the required order: cached snapshot_id+element_index,
// otherwise a fresh query read; unique match only, then a single stale retry.
func (m *Manager) Click(ctx context.Context, req ClickRequest) (*ClickResult, error) {
	if err := m.ensureEnabled(); err != nil {
		return nil, err
	}
	info, err := m.ready(ctx)
	if err != nil {
		return nil, err
	}
	win, err := m.resolveWindow(ctx, info, req.Window, req.TimeoutMS)
	if err != nil {
		return nil, err
	}

	match := strings.ToLower(strings.TrimSpace(req.Match))
	if match == "" {
		match = "exact"
	}
	if match != "exact" && match != "contains" {
		return nil, fmt.Errorf("match must be exact or contains (got %q)", req.Match)
	}

	var snap *snapshot
	if strings.TrimSpace(req.SnapshotID) != "" && req.ElementIndex != nil {
		if cached := m.snapshotByID(req.SnapshotID, win); cached != nil {
			snap = cached
		}
	}
	if snap == nil {
		maxElements := normalizeMaxElements(0)
		snap, err = m.takeSnapshot(ctx, info, win, strings.TrimSpace(req.Element), maxElements, false, req.TimeoutMS)
		if err != nil {
			return nil, err
		}
	}

	matches := matchElements(snap.Elements, req, match)
	if len(matches) == 0 {
		diagnosticSnap := snap
		if strings.TrimSpace(snap.Query) != "" {
			if full, ferr := m.takeSnapshot(ctx, info, win, "", normalizeMaxElements(0), false, req.TimeoutMS); ferr == nil {
				diagnosticSnap = full
			}
		}
		return nil, &Error{
			Code:     CodeNotFound,
			Detail:   fmt.Sprintf("no element matched %q (match=%s, role=%q) in window %q", req.Element, match, req.Role, win.Title),
			Elements: interactiveLabels(diagnosticSnap.Elements, 20),
		}
	}
	if len(matches) > 1 {
		return nil, &Error{
			Code:       CodeAmbiguous,
			Detail:     fmt.Sprintf("%d elements matched %q; refusing to choose one", len(matches), req.Element),
			Candidates: matches,
		}
	}
	chosen := matches[0]
	if strings.TrimSpace(chosen.Token) == "" {
		return nil, pluginError(CodeUnavailable, "matched element has no element_token")
	}

	retried := false
	for attempt := 0; ; attempt++ {
		out, callErr := m.callRawWithInfo(ctx, info, req.TimeoutMS, "click", map[string]any{
			"pid":           win.PID,
			"element_token": chosen.Token,
			"session":       m.session,
		})
		if isStale(out, callErr) {
			if attempt >= 1 {
				return nil, &Error{
					Code:   CodeStale,
					Detail: fmt.Sprintf("element_token for %q is still stale after one refetch/retry", chosen.Label),
				}
			}
			retried = true
			fresh, ferr := m.takeSnapshot(ctx, info, win, strings.TrimSpace(req.Element), normalizeMaxElements(0), false, req.TimeoutMS)
			if ferr != nil {
				return nil, &Error{
					Code:   CodeStale,
					Detail: "element_token became stale and the refetch failed: " + ferr.Error(),
				}
			}
			retryMatches := matchElements(fresh.Elements, req, match)
			if len(retryMatches) != 1 {
				return nil, &Error{
					Code:   CodeStale,
					Detail: fmt.Sprintf("element_token became stale; refetched snapshot has %d matches", len(retryMatches)),
				}
			}
			chosen = retryMatches[0]
			if strings.TrimSpace(chosen.Token) == "" {
				return nil, &Error{Code: CodeStale, Detail: "refetched element has no element_token"}
			}
			continue
		}
		if callErr != nil {
			return nil, mapCallError("click", out, callErr)
		}
		result := &ClickResult{
			Window:  win,
			Element: chosen,
			Retried: retried,
		}
		if out != nil {
			result.Path = stringField(out.Payload, "path")
			result.Effect = stringField(out.Payload, "effect")
			if v, ok := lookup(out.Payload, "verified"); ok {
				if b, ok := v.(bool); ok {
					result.Verified = &b
				}
			}
		}
		return result, nil
	}
}

// ------------------------------------------------------------------ windows

type windowRecord struct {
	WindowInfo
	onScreen  bool
	minimized bool
	zIndex    int
	hasZ      bool
}

func (m *Manager) resolveWindow(ctx context.Context, info *driverInfo, spec string, timeoutMS int) (WindowInfo, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return WindowInfo{}, pluginError(CodeNotFound, "window is required")
	}
	pid := 0
	if n, err := strconv.Atoi(spec); err == nil && n > 0 {
		pid = n
	}
	windows, listErr := m.listWindows(ctx, info, pid, timeoutMS)
	if listErr != nil {
		return WindowInfo{}, listErr
	}
	if len(windows) == 0 {
		if pid > 0 {
			return WindowInfo{}, &Error{
				Code:   CodeNotFound,
				Detail: fmt.Sprintf("no window found for pid %d", pid),
			}
		}
		return WindowInfo{}, &Error{
			Code:   CodeNotFound,
			Detail: fmt.Sprintf("no window matched %q", spec),
		}
	}
	if pid > 0 {
		return chooseBestWindow(windows).WindowInfo, nil
	}

	for _, candidate := range []func(string, string) bool{
		func(a, b string) bool { return a == b },                  // exact, case-sensitive
		func(a, b string) bool { return strings.EqualFold(a, b) }, // exact, case-insensitive
		func(a, b string) bool { return strings.Contains(a, b) },  // substring, case-insensitive
	} {
		var found []windowRecord
		for _, win := range windows {
			if candidate(strings.ToLower(win.Title), strings.ToLower(spec)) || candidate(win.Title, spec) {
				found = append(found, win)
			}
		}
		if len(found) > 0 {
			return chooseBestWindow(found).WindowInfo, nil
		}
	}
	return WindowInfo{}, &Error{
		Code:   CodeNotFound,
		Detail: fmt.Sprintf("no window matched %q", spec),
	}
}

func chooseBestWindow(windows []windowRecord) windowRecord {
	best := windows[0]
	for _, win := range windows[1:] {
		if win.onScreen != best.onScreen {
			if win.onScreen {
				best = win
			}
			continue
		}
		if win.minimized != best.minimized {
			if !win.minimized {
				best = win
			}
			continue
		}
		if win.hasZ && best.hasZ && win.zIndex > best.zIndex {
			best = win
		}
	}
	return best
}

func (m *Manager) listWindows(ctx context.Context, info *driverInfo, pid int, timeoutMS int) ([]windowRecord, error) {
	args := map[string]any{"session": m.session}
	if pid > 0 {
		args["pid"] = pid
	}
	var firstErr error
	if out, err := m.callRawWithInfo(ctx, info, timeoutMS, "list_windows", args); err != nil {
		firstErr = mapCallError("list_windows", out, err)
		// A timeout marks the MCP transport suspect; do not mask it by
		// immediately rebuilding via the list_apps fallback in the same call.
		// The next call performs the single rebuild.
		var pluginErr *Error
		if errors.As(firstErr, &pluginErr) && pluginErr.Code == CodeTimeout {
			return nil, firstErr
		}
	} else {
		if windows := collectWindowRecords(out.Payload); len(windows) > 0 {
			return windows, nil
		}
	}

	// v0.52 documents list_windows as the window source, but list_apps can
	// still expose windows on some builds and is the task's named fallback.
	if out, err := m.callRawWithInfo(ctx, info, timeoutMS, "list_apps", map[string]any{"session": m.session}); err == nil {
		if windows := collectWindowRecords(out.Payload); len(windows) > 0 {
			return windows, nil
		}
	}
	if pid > 0 {
		if out, err := m.callRawWithInfo(ctx, info, timeoutMS, "debug_window_info", map[string]any{
			"pid": pid, "session": m.session,
		}); err == nil {
			if windows := collectWindowRecords(out.Payload); len(windows) > 0 {
				return windows, nil
			}
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return nil, nil
}

func collectWindowRecords(v any) []windowRecord {
	var out []windowRecord
	seen := make(map[string]bool)
	var walk func(any)
	walk = func(node any) {
		switch n := node.(type) {
		case map[string]any:
			if wid, ok := intValue(n["window_id"]); ok {
				pid, _ := intValue(n["pid"])
				title := stringField(n, "title", "name")
				key := fmt.Sprintf("%d:%d", pid, wid)
				if !seen[key] {
					seen[key] = true
					rec := windowRecord{
						WindowInfo: WindowInfo{PID: pid, WindowID: int64(wid), Title: title},
						onScreen:   boolField(n, "is_on_screen", "on_screen"),
						minimized:  boolField(n, "minimized"),
					}
					if z, ok := intValue(n["z_index"]); ok {
						rec.zIndex, rec.hasZ = z, true
					}
					out = append(out, rec)
				}
			}
			for _, child := range n {
				walk(child)
			}
		case []any:
			for _, child := range n {
				walk(child)
			}
		}
	}
	walk(v)
	return out
}

// ------------------------------------------------------------------ snapshot

func normalizeMaxElements(n int) int {
	if n <= 0 {
		return 250
	}
	if n > 5000 {
		return 5000
	}
	return n
}

func (m *Manager) takeSnapshot(ctx context.Context, info *driverInfo, win WindowInfo, query string, maxElements int, withScreenshot bool, timeoutMS int) (*snapshot, error) {
	args := map[string]any{
		"pid":                        win.PID,
		"window_id":                  win.WindowID,
		"tree_format":                "elements",
		"max_elements":               maxElements,
		"include_accessibility_tree": true,
		"include_screenshot":         withScreenshot,
		"session":                    m.session,
	}
	if strings.TrimSpace(query) != "" {
		args["query"] = query
	}
	var shotPath string
	if withScreenshot {
		shotPath = m.screenshotPath(win, "")
		args["screenshot_out_file"] = shotPath
	}
	out, err := m.callRawWithInfo(ctx, info, timeoutMS, "get_window_state", args)
	if err != nil {
		return nil, mapCallError("get_window_state", out, err)
	}
	snap, err := parseSnapshot(out, win, query, maxElements, withScreenshot)
	if err != nil {
		return nil, pluginError(CodeUnavailable, "cannot parse get_window_state: "+err.Error())
	}
	if withScreenshot {
		snap.ScreenshotPath = firstNonEmpty(
			stringField(out.Payload, "screenshot_file_path", "screenshot_path"),
			shotPath,
		)
		if !fileExists(snap.ScreenshotPath) && len(out.Images) > 0 {
			path := shotPath
			if path == "" {
				path = m.screenshotPath(win, snap.SnapshotID)
			}
			if werr := writeBase64Image(path, out.Images[0]); werr == nil {
				snap.ScreenshotPath = path
			}
		}
		if !fileExists(snap.ScreenshotPath) {
			snap.ScreenshotPath = ""
		}
	}
	m.storeSnapshot(snap)
	return snap, nil
}

func parseSnapshot(out *callOutput, win WindowInfo, query string, maxElements int, withScreenshot bool) (*snapshot, error) {
	if out == nil || out.Payload == nil {
		return nil, fmt.Errorf("empty structured content")
	}
	payload := out.Payload
	elementsRaw, ok := lookup(payload, "elements", "items")
	if !ok {
		// If the payload itself is an array wrapper from parseCallOutput.
		if items, ok := payload["items"].([]any); ok {
			elementsRaw = items
		}
	}
	list, _ := elementsRaw.([]any)
	elements := make([]Element, 0, len(list))
	snapshotID := firstNonEmpty(
		stringField(payload, "snapshot_id", "snapshotId"),
		stringField(out.All, "snapshot_id", "snapshotId"),
	)
	for i, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		element := parseElement(m, i+1, snapshotID)
		if snapshotID == "" && strings.Contains(element.Token, ":") {
			snapshotID = element.Token[:strings.LastIndex(element.Token, ":")]
		}
		if element.Token == "" && snapshotID != "" {
			element.Token = fmt.Sprintf("%s:%d", snapshotID, element.Index)
		}
		elements = append(elements, element)
	}
	if snapshotID == "" {
		return nil, fmt.Errorf("response has no snapshot_id")
	}
	truncated := boolField(payload, "truncated")
	if complete, ok := payload["elements_complete"].(bool); ok && !complete {
		truncated = true
	}
	title := stringField(payload, "window_title", "windowTitle")
	if title != "" {
		win.Title = title
	}
	return &snapshot{
		SnapshotID:     snapshotID,
		Window:         win,
		Elements:       elements,
		Truncated:      truncated,
		Created:        time.Now(),
		Query:          query,
		MaxElements:    maxElements,
		WithScreenshot: withScreenshot,
	}, nil
}

func parseElement(m map[string]any, fallbackIndex int, snapshotID string) Element {
	index := fallbackIndex
	if n, ok := intValue(m["element_index"]); ok {
		index = n
	} else if n, ok := intValue(m["index"]); ok {
		index = n
	}
	element := Element{
		Index: index,
		Token: firstNonEmpty(stringField(m, "element_token", "token")),
		Role:  stringField(m, "role", "control_type"),
		Label: stringField(m, "label", "name"),
		Value: stringField(m, "value"),
	}
	if frame, ok := lookup(m, "frame", "bounds"); ok {
		element.Frame = parseFrame(frame)
	}
	if actions, ok := lookup(m, "actions"); ok {
		switch a := actions.(type) {
		case []any:
			for _, value := range a {
				if s := stringValue(value); s != "" {
					element.Actions = append(element.Actions, s)
				}
			}
		case []string:
			element.Actions = append(element.Actions, a...)
		case string:
			for _, part := range strings.FieldsFunc(a, func(r rune) bool { return r == ',' || r == '|' }) {
				if part = strings.TrimSpace(part); part != "" {
					element.Actions = append(element.Actions, part)
				}
			}
		}
	}
	if element.Token == "" && snapshotID != "" {
		element.Token = fmt.Sprintf("%s:%d", snapshotID, element.Index)
	}
	return element
}

func parseFrame(v any) *Frame {
	m, ok := v.(map[string]any)
	if !ok {
		// Some platform builds expose frame as [x, y, w, h].
		if list, ok := v.([]any); ok && len(list) >= 4 {
			x, _ := intValue(list[0])
			y, _ := intValue(list[1])
			w, _ := intValue(list[2])
			h, _ := intValue(list[3])
			return &Frame{X: x, Y: y, W: w, H: h}
		}
		return nil
	}
	x, _ := intValue(m["x"])
	y, _ := intValue(m["y"])
	w, okW := intValue(m["w"])
	h, okH := intValue(m["h"])
	if !okW {
		w, _ = intValue(m["width"])
	}
	if !okH {
		h, _ = intValue(m["height"])
	}
	return &Frame{X: x, Y: y, W: w, H: h}
}

func (m *Manager) cacheForTree(win WindowInfo, query string, maxElements int, withScreenshot bool) *snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := cacheKey{PID: win.PID, WindowID: win.WindowID}
	snap := m.cache[key]
	if snap == nil {
		return nil
	}
	if snap.Stale || m.expiredLocked(snap) {
		snap.Stale = true
		delete(m.cache, key)
		return nil
	}
	if snap.Query != query || snap.MaxElements != maxElements {
		return nil
	}
	if withScreenshot && (snap.ScreenshotPath == "" || !fileExists(snap.ScreenshotPath)) {
		return nil
	}
	return snap
}

func (m *Manager) snapshotByID(id string, win WindowInfo) *snapshot {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	snap := m.cache[cacheKey{PID: win.PID, WindowID: win.WindowID}]
	if snap == nil {
		return nil
	}
	if snap.Stale || m.expiredLocked(snap) {
		snap.Stale = true
		delete(m.cache, cacheKey{PID: win.PID, WindowID: win.WindowID})
		return nil
	}
	if snap.SnapshotID != id {
		return nil
	}
	return snap
}

func (m *Manager) storeSnapshot(snap *snapshot) {
	snap.Created = m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	key := cacheKey{PID: snap.Window.PID, WindowID: snap.Window.WindowID}
	if old := m.cache[key]; old != nil {
		old.Stale = true
	}
	m.cache[key] = snap
}

func (m *Manager) expiredLocked(snap *snapshot) bool {
	return m.now().Sub(snap.Created) > SnapshotTTL
}

// ------------------------------------------------------------------ matching

func matchElements(elements []Element, req ClickRequest, match string) []Element {
	if req.ElementIndex != nil {
		for _, element := range elements {
			if element.Index != *req.ElementIndex {
				continue
			}
			if req.Role != "" && !strings.EqualFold(element.Role, req.Role) {
				return nil
			}
			return []Element{element}
		}
	}
	needle := strings.TrimSpace(req.Element)
	if needle == "" {
		return nil
	}
	var out []Element
	for _, element := range elements {
		if req.Role != "" && !strings.EqualFold(element.Role, req.Role) {
			continue
		}
		label := strings.TrimSpace(element.Label)
		switch match {
		case "contains":
			if strings.Contains(strings.ToLower(label), strings.ToLower(needle)) {
				out = append(out, element)
			}
		default:
			if label == needle {
				out = append(out, element)
			}
		}
	}
	return out
}

func interactiveLabels(elements []Element, limit int) []string {
	var withActions, anyLabel []string
	for _, element := range elements {
		label := strings.TrimSpace(element.Label)
		if label == "" {
			continue
		}
		if len(element.Actions) > 0 {
			withActions = append(withActions, label)
		} else {
			anyLabel = append(anyLabel, label)
		}
	}
	labels := withActions
	if len(labels) == 0 {
		labels = anyLabel
	}
	if limit > 0 && len(labels) > limit {
		labels = labels[:limit]
	}
	return labels
}

// ------------------------------------------------------------------ images

func (m *Manager) screenshotPath(win WindowInfo, snapshotID string) string {
	dir := filepath.Join(m.opts.DataDir, "cua-screenshots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	safeSnapshot := sanitizeFilePart(snapshotID)
	if safeSnapshot == "" {
		// A read's snapshot id is not parsed until after the driver returns.
		// Use a unique temporary suffix so concurrent windows/snapshots never
		// overwrite each other's PNG.
		safeSnapshot = fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return filepath.Join(dir, fmt.Sprintf("%d-%d-%s.png", win.PID, win.WindowID, safeSnapshot))
}

func sanitizeFilePart(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
		if b.Len() >= 48 {
			break
		}
	}
	return b.String()
}

func writeBase64Image(path, data string) error {
	if path == "" {
		return fmt.Errorf("empty screenshot path")
	}
	if i := strings.Index(data, ","); strings.HasPrefix(data, "data:") && i >= 0 {
		data = data[i+1:]
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}
