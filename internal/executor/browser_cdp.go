package executor

// browser.cdp —— 通过浏览器调试端口按 DOM 操作页面。
//
// 只提供七个原语：targets / navigate / snapshot / evaluate / click / type /
// screenshot。batch、wait、hover、drag、select 这类编排不在这里实现，调用方
// 用这七个原语组合即可。
//
// 每次调用都重新发现目标、新建一条页面级 WebSocket、做完即关；不跨调用保存
// target id、连接或 ref。snapshot 返回的 ref 是 backendDOMNodeId，只在当前
// 页面生命周期内有效。

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	navigateLoadTimeout     = 15 * time.Second
	defaultSnapshotMaxChars = 8000
)

type browserCDPParams struct {
	Op         string          `json:"op"`
	Endpoint   string          `json:"endpoint"`
	TargetID   string          `json:"target_id"`
	URL        string          `json:"url"`
	Expression string          `json:"expression"`
	Ref        json.RawMessage `json:"ref"`
	Text       string          `json:"text"`
	MaxChars   int             `json:"max_chars"`
	Format     string          `json:"format"`
	Quality    int             `json:"quality"`

	// launch / ensure / cookies 专用。
	Executable string   `json:"executable"`
	ProfileDir string   `json:"profile_dir"`
	Port       int      `json:"port"`
	Headless   *bool    `json:"headless"`
	Runtime    string   `json:"runtime"`
	URLs       []string `json:"urls"`
}

type browserTarget struct {
	ID    string `json:"id"`
	URL   string `json:"url"`
	Title string `json:"title"`
	Type  string `json:"type"`
}

type browserTargetsResult struct {
	Op      string          `json:"op"`
	Targets []browserTarget `json:"targets"`
}

type browserNavigateResult struct {
	Op       string `json:"op"`
	URL      string `json:"url"`
	Title    string `json:"title"`
	TargetID string `json:"target_id"`
}

type browserSnapshotNode struct {
	Ref   int64  `json:"ref,omitempty"`
	Role  string `json:"role"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

type browserSnapshotResult struct {
	Op        string                `json:"op"`
	URL       string                `json:"url"`
	Title     string                `json:"title"`
	Nodes     []browserSnapshotNode `json:"nodes"`
	Text      string                `json:"text"`
	Truncated bool                  `json:"truncated"`
}

type browserEvaluateResult struct {
	Op    string `json:"op"`
	Value any    `json:"value"`
	Type  string `json:"type"`
}

type browserClickResult struct {
	Op  string  `json:"op"`
	Ref int64   `json:"ref"`
	X   float64 `json:"x"`
	Y   float64 `json:"y"`
}

type browserTypeResult struct {
	Op      string `json:"op"`
	Ref     int64  `json:"ref"`
	TextLen int    `json:"text_len"`
}

type browserScreenshotResult struct {
	Op     string `json:"op"`
	Format string `json:"format"`
	Data   string `json:"data"`
}

type browserCookie struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain"`
	Path     string  `json:"path"`
	Expires  float64 `json:"expires"`
	HTTPOnly bool    `json:"httpOnly"`
	Secure   bool    `json:"secure"`
}

type browserCookiesResult struct {
	Op      string          `json:"op"`
	Cookies []browserCookie `json:"cookies"`
}

type browserPDFResult struct {
	Op    string `json:"op"`
	Data  string `json:"data"`
	Bytes int    `json:"bytes"`
}

// browserCDP 是 executor.Run 的分发入口。
func browserCDP(ctx context.Context, raw json.RawMessage) (any, error) {
	var p browserCDPParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, cdpBadParams("invalid params: %v", err)
		}
	}
	p.Op = strings.ToLower(strings.TrimSpace(p.Op))
	p.Endpoint = strings.TrimSpace(p.Endpoint)
	if p.Endpoint == "" {
		p.Endpoint = cdpDefaultEndpoint
	}
	p.Endpoint = strings.TrimRight(p.Endpoint, "/")

	switch p.Op {
	case "targets":
		return browserCDPTargets(ctx, p)
	case "navigate":
		return browserCDPNavigate(ctx, p)
	case "snapshot":
		return browserCDPSnapshot(ctx, p)
	case "evaluate":
		return browserCDPEvaluate(ctx, p)
	case "click":
		return browserCDPClick(ctx, p)
	case "type":
		return browserCDPType(ctx, p)
	case "screenshot":
		return browserCDPScreenshot(ctx, p)
	case "launch":
		return browserCDPLaunch(ctx, p)
	case "ensure":
		return EnsureBrowserRuntime(ctx, p.Runtime)
	case "cookies":
		return browserCDPCookies(ctx, p)
	case "pdf":
		return browserCDPPDF(ctx, p)
	default:
		return nil, cdpBadParams(
			"unknown op %q (want targets|navigate|snapshot|evaluate|click|type|screenshot|launch|ensure|cookies|pdf)", p.Op)
	}
}

// ---------------------------------------------------------------- targets

func browserCDPTargets(ctx context.Context, p browserCDPParams) (any, error) {
	targets, err := cdpListTargets(ctx, p.Endpoint)
	if err != nil {
		return nil, err
	}
	// 和 /json/list 保持一致：把页面、service worker、iframe 等都列出来，
	// type 字段让调用方自己挑。真正连接时才会强制 type == "page"。
	out := browserTargetsResult{Op: "targets", Targets: make([]browserTarget, 0, len(targets))}
	for _, t := range targets {
		out.Targets = append(out.Targets, browserTarget{
			ID: t.ID, URL: t.URL, Title: t.Title, Type: t.Type,
		})
	}
	return out, nil
}

// ---------------------------------------------------------------- navigate

func browserCDPNavigate(ctx context.Context, p browserCDPParams) (any, error) {
	if strings.TrimSpace(p.URL) == "" {
		return nil, cdpBadParams("url is required for navigate")
	}

	session, err := openCDPSession(ctx, p.Endpoint, p.TargetID)
	if err != nil {
		return nil, err
	}
	defer session.close()
	client := session.client
	targetID := session.target.ID

	if _, err := client.call(ctx, "Page.enable", nil); err != nil {
		return nil, err
	}
	// Page.enable 期间可能已经有别的事件进来；只关心这次导航之后的 load。
	client.clearEvents()

	raw, err := client.call(ctx, "Page.navigate", map[string]any{"url": p.URL})
	if err != nil {
		return nil, err
	}
	var nav struct {
		ErrorText string `json:"errorText"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &nav); err != nil {
			return nil, cdpErrorf(cdpCodeError, "Page.navigate: invalid result: %v", err)
		}
	}
	if nav.ErrorText != "" {
		return nil, cdpErrorf(cdpCodeError, "Page.navigate: %s", nav.ErrorText)
	}

	loaded, waitErr := client.waitEvent(ctx, "Page.loadEventFired", navigateLoadTimeout)
	if !loaded {
		// 慢站 / 事件丢失 / 连接已坏：不把整次调用判失败。为了继续读
		// title 和当前 URL，需要换一条新连接（超时后的 WS 连接已不可用）。
		_ = waitErr
		client.close()
		fresh, ferr := openCDPSession(ctx, p.Endpoint, p.TargetID)
		if ferr != nil {
			// 连探测都失败时仍然返回请求的 URL：调用方至少知道导航发给了谁。
			return browserNavigateResult{Op: "navigate", URL: p.URL, Title: "", TargetID: targetID}, nil
		}
		defer fresh.close()
		session = fresh
		client = fresh.client
	}

	title := cdpEvalString(ctx, client, "document.title")
	// 重定向后的真实 URL 优先；取不到就退回请求的 URL。
	pageURL := p.URL
	if u := cdpFrameURL(ctx, client); u != "" {
		pageURL = u
	}
	return browserNavigateResult{
		Op:       "navigate",
		URL:      pageURL,
		Title:    title,
		TargetID: targetID,
	}, nil
}

func cdpFrameURL(ctx context.Context, c *cdpClient) string {
	raw, err := c.call(ctx, "Page.getFrameTree", nil)
	if err != nil {
		return ""
	}
	var res struct {
		FrameTree struct {
			Frame struct {
				URL string `json:"url"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return ""
	}
	return res.FrameTree.Frame.URL
}

func cdpEvalString(ctx context.Context, c *cdpClient, expression string) string {
	value, _, err := cdpRuntimeEvaluate(ctx, c, expression)
	if err != nil {
		return ""
	}
	s, _ := value.(string)
	return s
}

// ---------------------------------------------------------------- snapshot

type axValue struct {
	Type  string `json:"type"`
	Value any    `json:"value"`
}

type axNode struct {
	NodeID string `json:"nodeId"`
	// 子树是否整体被辅助功能树忽略。ignored 的节点经常还带 childIds，
	// 所以不能简单丢掉整棵子树，只能丢掉这一行。
	Ignored          bool     `json:"ignored"`
	Role             axValue  `json:"role"`
	Name             axValue  `json:"name"`
	Value            axValue  `json:"value"`
	BackendDOMNodeID float64  `json:"backendDOMNodeId"`
	ChildIDs         []string `json:"childIds"`
	ParentID         string   `json:"parentId"`
}

type axTree struct {
	Nodes []axNode `json:"nodes"`
}

func browserCDPSnapshot(ctx context.Context, p browserCDPParams) (any, error) {
	session, err := openCDPSession(ctx, p.Endpoint, p.TargetID)
	if err != nil {
		return nil, err
	}
	defer session.close()

	// 快照的 url 用 /json/list 里的目标信息：它不依赖 Runtime 是否可用，
	// 且不会因为一次 evaluate 失败而丢字段。title 优先从页面取，取不到
	// 时退回目标元数据（例如页面还没执行完、Runtime 域被禁用）。
	title := cdpEvalString(ctx, session.client, "document.title")
	if title == "" {
		title = session.target.Title
	}

	raw, err := session.client.call(ctx, "Accessibility.getFullAXTree", nil)
	if err != nil {
		return nil, err
	}
	var tree axTree
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &tree); err != nil {
			return nil, cdpErrorf(cdpCodeError, "Accessibility.getFullAXTree: invalid result: %v", err)
		}
	}
	nodes, text, truncated := flattenAXTree(tree.Nodes, p.MaxChars)
	return browserSnapshotResult{
		Op:        "snapshot",
		URL:       session.target.URL,
		Title:     title,
		Nodes:     nodes,
		Text:      text,
		Truncated: truncated,
	}, nil
}

func cdpRoleKept(role string) bool {
	switch role {
	case "", "generic", "none", "InlineTextBox":
		return false
	}
	return true
}

func axBackendRef(v float64) int64 {
	if v <= 0 || v > float64(math.MaxInt64) {
		return 0
	}
	return int64(v)
}

func axString(v axValue) string {
	return cdpAnyString(v.Value)
}

func cdpAnyString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	default:
		if b, err := json.Marshal(x); err == nil {
			return string(b)
		}
		return fmt.Sprint(x)
	}
}

func axTextLine(depth int, role, name string, ref int64) string {
	var b strings.Builder
	for i := 0; i < depth; i++ {
		b.WriteString("  ")
	}
	b.WriteString(role)
	if name != "" {
		b.WriteByte(' ')
		b.WriteString(strconv.Quote(name))
	}
	if ref > 0 {
		fmt.Fprintf(&b, " [ref=%d]", ref)
	}
	return b.String()
}

// flattenAXTree 把 getFullAXTree 的父子结构压成扁平列表，同时生成缩进文本。
//
// 过滤掉的节点（ignored / generic / none / InlineTextBox）不会带走它的
// 子树：子节点提升到最近的保留祖先下面，否则表单标签、按钮文字这类经常
// 挂在 generic 容器里的内容会整片消失。
func flattenAXTree(nodes []axNode, maxChars int) ([]browserSnapshotNode, string, bool) {
	out := make([]browserSnapshotNode, 0, len(nodes))
	lines := make([]string, 0, len(nodes))
	if len(nodes) == 0 {
		return out, "", false
	}

	byID := make(map[string]int, len(nodes))
	for i := range nodes {
		id := nodes[i].NodeID
		if id == "" {
			continue
		}
		if _, exists := byID[id]; !exists {
			byID[id] = i
		}
	}
	hasParent := make(map[string]bool, len(nodes))
	for i := range nodes {
		for _, child := range nodes[i].ChildIDs {
			hasParent[child] = true
		}
		if nodes[i].ParentID != "" {
			hasParent[nodes[i].NodeID] = true
		}
	}

	visited := make(map[string]bool, len(nodes))
	var walk func(idx, depth int)
	walk = func(idx, depth int) {
		node := nodes[idx]
		if node.NodeID != "" {
			if visited[node.NodeID] {
				return
			}
			visited[node.NodeID] = true
		}

		role := axString(node.Role)
		nextDepth := depth
		if !node.Ignored && cdpRoleKept(role) {
			ref := axBackendRef(node.BackendDOMNodeID)
			sn := browserSnapshotNode{
				Ref:   ref,
				Role:  role,
				Name:  axString(node.Name),
				Value: axString(node.Value),
			}
			out = append(out, sn)
			lines = append(lines, axTextLine(depth, sn.Role, sn.Name, ref))
			nextDepth = depth + 1
		}
		for _, childID := range node.ChildIDs {
			if childIdx, ok := byID[childID]; ok {
				walk(childIdx, nextDepth)
			}
		}
	}

	// 先走没有父节点的根；再兜底走一遍没被访问到的节点，防止服务端给了
	// 不完整的 childIds 时整棵子树丢失。
	for i := range nodes {
		id := nodes[i].NodeID
		if id == "" || hasParent[id] {
			continue
		}
		walk(i, 0)
	}
	for i := range nodes {
		if id := nodes[i].NodeID; id != "" && visited[id] {
			continue
		}
		walk(i, 0)
	}

	text := strings.Join(lines, "\n")
	if maxChars <= 0 {
		maxChars = defaultSnapshotMaxChars
	}
	if utf8.RuneCountInString(text) > maxChars {
		// 按 rune 截断，避免把中文/emoji 切一半变成非法 UTF-8。
		text = string([]rune(text)[:maxChars])
		return out, text, true
	}
	return out, text, false
}

// ---------------------------------------------------------------- evaluate

func browserCDPEvaluate(ctx context.Context, p browserCDPParams) (any, error) {
	if strings.TrimSpace(p.Expression) == "" {
		return nil, cdpBadParams("expression is required for evaluate")
	}
	session, err := openCDPSession(ctx, p.Endpoint, p.TargetID)
	if err != nil {
		return nil, err
	}
	defer session.close()

	value, typ, err := cdpRuntimeEvaluate(ctx, session.client, p.Expression)
	if err != nil {
		return nil, err
	}
	return browserEvaluateResult{Op: "evaluate", Value: value, Type: typ}, nil
}

// cdpRuntimeEvaluate 是 evaluate op 和内部取 title 共用的实现。
// 三个布尔参数一个都不能少：
//   - returnByValue：否则只能拿到 remote object 引用；
//   - awaitPromise：否则 async 表达式直接返回 Promise 壳；
//   - userGesture：否则点击类副作用被浏览器当成非用户手势拦下。
func cdpRuntimeEvaluate(ctx context.Context, c *cdpClient, expression string) (any, string, error) {
	raw, err := c.call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expression,
		"returnByValue": true,
		"awaitPromise":  true,
		"userGesture":   true,
	})
	if err != nil {
		return nil, "", err
	}

	var res struct {
		Result struct {
			Type        string `json:"type"`
			Value       any    `json:"value"`
			Description string `json:"description"`
		} `json:"result"`
		ExceptionDetails json.RawMessage `json:"exceptionDetails"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, "", cdpErrorf(cdpCodeError, "Runtime.evaluate: invalid result: %v", err)
		}
	}
	if len(res.ExceptionDetails) > 0 &&
		!strings.EqualFold(strings.TrimSpace(string(res.ExceptionDetails)), "null") {
		return nil, "", cdpErrorf(cdpCodeError, "Runtime.evaluate: %s",
			cdpExceptionDescription(res.ExceptionDetails))
	}
	return res.Result.Value, res.Result.Type, nil
}

func cdpExceptionDescription(raw json.RawMessage) string {
	var details struct {
		Text      string `json:"text"`
		Exception struct {
			Description string `json:"description"`
			Value       any    `json:"value"`
		} `json:"exception"`
	}
	if err := json.Unmarshal(raw, &details); err == nil {
		if s := strings.TrimSpace(details.Exception.Description); s != "" {
			return s
		}
		if s := strings.TrimSpace(details.Text); s != "" {
			return s
		}
		if details.Exception.Value != nil {
			if s := cdpAnyString(details.Exception.Value); s != "" {
				return s
			}
		}
	}
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return "JavaScript exception"
	}
	return s
}

// ---------------------------------------------------------------- click

func browserCDPClick(ctx context.Context, p browserCDPParams) (any, error) {
	ref, err := parseCDPRef(p.Ref)
	if err != nil {
		return nil, err
	}
	session, err := openCDPSession(ctx, p.Endpoint, p.TargetID)
	if err != nil {
		return nil, err
	}
	defer session.close()

	raw, err := session.client.call(ctx, "DOM.getBoxModel", map[string]any{"backendNodeId": ref})
	if err != nil {
		return nil, err
	}
	var box struct {
		Model struct {
			Content []float64 `json:"content"`
		} `json:"model"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &box); err != nil {
			return nil, cdpErrorf(cdpCodeError, "DOM.getBoxModel: invalid result: %v", err)
		}
	}
	if len(box.Model.Content) < 8 {
		return nil, cdpErrorf(cdpCodeError,
			"DOM.getBoxModel: content has %d coordinates, want 8", len(box.Model.Content))
	}

	// content 是四角坐标 [x1,y1,x2,y2,x3,y3,x4,y4]（四边形）。用外接矩形
	// 的中心，比只平均顶点更抗旋转/斜切。
	minX, maxX := box.Model.Content[0], box.Model.Content[0]
	minY, maxY := box.Model.Content[1], box.Model.Content[1]
	for i := 0; i+1 < 8; i += 2 {
		x, y := box.Model.Content[i], box.Model.Content[i+1]
		if x < minX {
			minX = x
		}
		if x > maxX {
			maxX = x
		}
		if y < minY {
			minY = y
		}
		if y > maxY {
			maxY = y
		}
	}
	cx := (minX + maxX) / 2
	cy := (minY + maxY) / 2

	// 必须走 Input 域：el.click() 产生的是 isTrusted:false 的合成事件，
	// 密码管理器、部分前端框架会直接忽略。
	for _, eventType := range []string{"mousePressed", "mouseReleased"} {
		if _, err := session.client.call(ctx, "Input.dispatchMouseEvent", map[string]any{
			"type":       eventType,
			"x":          cx,
			"y":          cy,
			"button":     "left",
			"clickCount": 1,
		}); err != nil {
			return nil, err
		}
	}
	return browserClickResult{Op: "click", Ref: ref, X: cx, Y: cy}, nil
}

// ---------------------------------------------------------------- type

func browserCDPType(ctx context.Context, p browserCDPParams) (any, error) {
	ref, err := parseCDPRef(p.Ref)
	if err != nil {
		return nil, err
	}
	if p.Text == "" {
		return nil, cdpBadParams("text is required for type")
	}
	session, err := openCDPSession(ctx, p.Endpoint, p.TargetID)
	if err != nil {
		return nil, err
	}
	defer session.close()

	if _, err := session.client.call(ctx, "DOM.focus", map[string]any{"backendNodeId": ref}); err != nil {
		// 有些元素（例如未插入文档的节点、shadow root 内的节点）DOM.focus
		// 不接受 backendNodeId，退回 resolveNode + focus()。
		if ferr := cdpFocusViaRuntime(ctx, session.client, ref); ferr != nil {
			return nil, ferr
		}
	}

	// Input.insertText 会走浏览器的真实输入管线，触发 beforeinput/input，
	// 前端框架能感知到；直接改 el.value 不会触发这些事件。
	if _, err := session.client.call(ctx, "Input.insertText", map[string]any{"text": p.Text}); err != nil {
		return nil, err
	}
	return browserTypeResult{
		Op:      "type",
		Ref:     ref,
		TextLen: utf8.RuneCountInString(p.Text),
	}, nil
}

func cdpFocusViaRuntime(ctx context.Context, c *cdpClient, ref int64) error {
	raw, err := c.call(ctx, "DOM.resolveNode", map[string]any{"backendNodeId": ref})
	if err != nil {
		return err
	}
	var resolved struct {
		Object struct {
			ObjectID string `json:"objectId"`
		} `json:"object"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &resolved); err != nil {
			return cdpErrorf(cdpCodeError, "DOM.resolveNode: invalid result: %v", err)
		}
	}
	if resolved.Object.ObjectID == "" {
		return cdpErrorf(cdpCodeError, "DOM.resolveNode: empty objectId for ref %d", ref)
	}
	_, err = c.call(ctx, "Runtime.callFunctionOn", map[string]any{
		"objectId":            resolved.Object.ObjectID,
		"functionDeclaration": "function(){ this.focus(); }",
		"userGesture":         true,
	})
	return err
}

// ---------------------------------------------------------------- screenshot

func browserCDPScreenshot(ctx context.Context, p browserCDPParams) (any, error) {
	format := strings.ToLower(strings.TrimSpace(p.Format))
	if format == "" {
		format = "png"
	}
	params := map[string]any{"format": format}
	switch format {
	case "png":
		// PNG 不接受 quality，传了反而可能被严格实现的浏览器拒绝。
	case "jpeg":
		quality := p.Quality
		if quality == 0 {
			quality = 80
		}
		if quality < 1 || quality > 100 {
			return nil, cdpBadParams("quality must be 1-100 for jpeg, got %d", p.Quality)
		}
		params["quality"] = quality
	default:
		return nil, cdpBadParams("unsupported format %q (want png or jpeg)", p.Format)
	}

	session, err := openCDPSession(ctx, p.Endpoint, p.TargetID)
	if err != nil {
		return nil, err
	}
	defer session.close()

	raw, err := session.client.call(ctx, "Page.captureScreenshot", params)
	if err != nil {
		return nil, err
	}
	var shot struct {
		Data string `json:"data"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &shot); err != nil {
			return nil, cdpErrorf(cdpCodeError, "Page.captureScreenshot: invalid result: %v", err)
		}
	}
	return browserScreenshotResult{Op: "screenshot", Format: format, Data: shot.Data}, nil
}

// ---------------------------------------------------------------- cookies

func browserCDPCookies(ctx context.Context, p browserCDPParams) (any, error) {
	hosts, err := cdpCookieHosts(p.URLs)
	if err != nil {
		return nil, err
	}

	session, err := openCDPSession(ctx, p.Endpoint, p.TargetID)
	if err != nil {
		return nil, err
	}
	defer session.close()

	// Storage.getCookies 是浏览器级命令，页面级 ws 也能调；它能看到
	// httpOnly / secure，document.cookie 看不到。命令本身没有 urls 参数，
	// 过滤只能由调用方按 domain 做。
	raw, err := session.client.call(ctx, "Storage.getCookies", nil)
	if err != nil {
		return nil, err
	}
	var res struct {
		Cookies []browserCookie `json:"cookies"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, cdpErrorf(cdpCodeError, "Storage.getCookies: invalid result: %v", err)
		}
	}

	// 空结果必须编码成 [] 而不是 null；顺序保持 CDP 返回顺序。
	out := browserCookiesResult{
		Op:      "cookies",
		Cookies: make([]browserCookie, 0, len(res.Cookies)),
	}
	for _, c := range res.Cookies {
		if hosts == nil || cdpCookieDomainMatches(c.Domain, hosts) {
			out.Cookies = append(out.Cookies, c)
		}
	}
	return out, nil
}

// cdpCookieHosts 把 urls 参数变成用于 domain 匹配的 host 列表。nil 表示
// 调用方没有传 urls，不做过滤。
func cdpCookieHosts(urls []string) ([]string, error) {
	if len(urls) == 0 {
		return nil, nil
	}
	hosts := make([]string, 0, len(urls))
	for i, raw := range urls {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil {
			return nil, cdpBadParams("urls[%d] %q: %v", i, raw, err)
		}
		host := strings.ToLower(u.Hostname())
		if host == "" {
			return nil, cdpBadParams("urls[%d] %q has no host", i, raw)
		}
		hosts = append(hosts, host)
	}
	return hosts, nil
}

func cdpCookieDomainMatches(domain string, hosts []string) bool {
	d := strings.Trim(strings.ToLower(strings.TrimSpace(domain)), ".")
	if d == "" {
		return false
	}
	for _, h := range hosts {
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- pdf

func browserCDPPDF(ctx context.Context, p browserCDPParams) (any, error) {
	session, err := openCDPSession(ctx, p.Endpoint, p.TargetID)
	if err != nil {
		return nil, err
	}
	defer session.close()

	raw, err := session.client.call(ctx, "Page.printToPDF", nil)
	if err != nil {
		return nil, err
	}
	var res struct {
		Data string `json:"data"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, cdpErrorf(cdpCodeError, "Page.printToPDF: invalid result: %v", err)
		}
	}
	// 3 字节/4 个 base64 字符的近似长度；不为一个可能几十 MB 的 buffer
	// 再解码一遍。padding 的影响落在 1-2 字节内。
	return browserPDFResult{
		Op:    "pdf",
		Data:  res.Data,
		Bytes: len(res.Data) * 3 / 4,
	}, nil
}

// ---------------------------------------------------------------- helpers

// parseCDPRef 同时接受字符串形式和数字形式："123" / 123。JSON 字符串来自
// 调用方按 snapshot 返回值原样回传，数字来自直接拼参数的调用方。
func parseCDPRef(raw json.RawMessage) (int64, error) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return 0, cdpBadParams("ref is required for this op")
	}
	if strings.HasPrefix(s, `"`) {
		var str string
		if err := json.Unmarshal(raw, &str); err != nil {
			return 0, cdpBadParams("ref must be an integer, got %s", s)
		}
		s = strings.TrimSpace(str)
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		return n, nil
	}
	// 容忍 4242.0 / 4.242e3 这种整数值的 JSON 数字写法；非整数一律拒绝。
	if f, err := strconv.ParseFloat(s, 64); err == nil &&
		f > 0 && f == math.Trunc(f) && f <= float64(math.MaxInt64) {
		return int64(f), nil
	}
	return 0, cdpBadParams("ref must be a positive integer, got %q", strings.TrimSpace(string(raw)))
}
