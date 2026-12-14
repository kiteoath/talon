package mcp

// Tool catalog: names, descriptions and inputSchema objects from MCP.md §3.

// Tool is one entry of tools/list.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Required    []string       `json:"-"`
}

func objectSchema(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	out := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func boolProp(desc string, def bool) map[string]any {
	return map[string]any{"type": "boolean", "description": desc, "default": def}
}

func hostProp() map[string]any {
	return strProp("节点 id，省略为 local")
}

func builtinTools() []*Tool {
	return []*Tool{
		{
			Name:        "talon_nodes",
			Description: "列出 Talon 名下的节点（过滤 status=rejected），并在 structuredContent.summary 给出在线数摘要。",
			InputSchema: objectSchema(nil),
		},
		{
			Name:        "talon_sys_info",
			Description: "读取指定节点的系统信息（CPU、内存、磁盘、进程数）。",
			InputSchema: objectSchema(map[string]any{"host": hostProp()}),
		},
		{
			Name:        "talon_exec",
			Description: "在指定节点执行命令。默认同步等待结果；async=true 立即返回 exec_id，用 talon_exec_log 增量拉输出。",
			InputSchema: objectSchema(map[string]any{
				"host":    hostProp(),
				"command": strProp("命令本体；Windows 上就是 PowerShell 代码，不要再包一层 powershell -Command"),
				"timeout_ms": map[string]any{
					"type": "integer", "minimum": 0, "maximum": 3600000, "default": 30000,
					"description": "执行超时（毫秒）；0 表示不设超时（仅 async=true 或 pty=true 时有意义）",
				},
				"cwd":   strProp("工作目录"),
				"pty":   boolProp("使用 PTY 交互式会话", false),
				"async": boolProp("立即返回 exec_id，输出用 talon_exec_log 拉取", false),
			}, "command"),
		},
		{
			Name:        "talon_exec_log",
			Description: "增量读取一次执行（尤其是 async/pty 会话）的输出。offset 是起始 seq（含），next_offset 用于下次轮询。",
			InputSchema: objectSchema(map[string]any{
				"host":    hostProp(),
				"exec_id": strProp("talon_exec 返回的 exec_id"),
				"offset": map[string]any{
					"type": "integer", "minimum": 0, "default": 0,
					"description": "起始 seq（含），通常传上一次的 next_offset",
				},
			}, "exec_id"),
		},
		{
			Name:        "talon_fs_list",
			Description: "列出节点上的目录内容。",
			InputSchema: objectSchema(map[string]any{
				"host": hostProp(),
				"path": strProp("目录路径"),
			}, "path"),
		},
		{
			Name:        "talon_fs_read",
			Description: "读取节点上的文件片段。hub 以 base64 传输，解码后的文本放在 structuredContent.content。",
			InputSchema: objectSchema(map[string]any{
				"host": hostProp(),
				"path": strProp("文件路径"),
				"offset": map[string]any{
					"type": "integer", "minimum": 0, "default": 0, "description": "起始字节",
				},
				"limit": map[string]any{
					"type": "integer", "minimum": 0, "description": "最多读取字节数；0 或省略用 hub 默认值",
				},
			}, "path"),
		},
		{
			Name:        "talon_fs_write",
			Description: "写入节点上的文件。大文件用 append=true 分块续写。",
			InputSchema: objectSchema(map[string]any{
				"host":    hostProp(),
				"path":    strProp("文件路径"),
				"content": strProp("文件内容"),
				"encoding": map[string]any{
					"type": "string", "enum": []string{"utf8", "base64"}, "default": "utf8",
					"description": "content 的编码",
				},
				"append": boolProp("追加而不是覆盖", false),
				"mkdirs": boolProp("自动创建父目录", false),
			}, "path", "content"),
		},
		{
			Name:        "talon_screenshot",
			Description: "截取节点桌面，返回 MCP image content，并附一条尺寸/字节数的文本。",
			InputSchema: objectSchema(map[string]any{
				"host": hostProp(),
				"format": map[string]any{
					"type": "string", "enum": []string{"png", "jpeg"}, "default": "png",
					"description": "图片格式",
				},
				"max_width": map[string]any{
					"type": "integer", "minimum": 0, "default": 0, "description": "等比缩放到该宽度；0 表示原始尺寸",
				},
				"quality": map[string]any{
					"type": "integer", "minimum": 1, "maximum": 100, "default": 80,
					"description": "jpeg 质量（1–100，仅 jpeg 有效）",
				},
			}),
		},
		{
			Name:        "talon_computer",
			Description: "在节点桌面上执行鼠标/键盘动作：click、type、key、scroll、drag。",
			InputSchema: objectSchema(map[string]any{
				"host":      hostProp(),
				"action":    strProp("动作：click / type / key / scroll / drag"),
				"x":         map[string]any{"type": "integer", "description": "虚拟桌面绝对 X 坐标"},
				"y":         map[string]any{"type": "integer", "description": "虚拟桌面绝对 Y 坐标"},
				"text":      strProp("type 动作要输入的文本"),
				"key":       strProp("key 动作的按键或组合键，例如 ctrl+a"),
				"direction": strProp("scroll 方向：up / down"),
				"amount":    map[string]any{"type": "integer", "description": "scroll 滚动格数"},
				"to_x":      map[string]any{"type": "integer", "description": "drag 终点 X 坐标"},
				"to_y":      map[string]any{"type": "integer", "description": "drag 终点 Y 坐标"},
			}, "action"),
		},
		{
			Name:        "talon_browser",
			Description: "在节点的浏览器里按 DOM 操作页面（连已有调试端口，不走屏幕坐标）。",
			InputSchema: objectSchema(map[string]any{
				"host": hostProp(),
				"action": map[string]any{
					"type":        "string",
					"enum":        []string{"tabs", "open", "navigate", "snapshot", "screenshot", "evaluate", "act"},
					"description": "动作：tabs / open / navigate / snapshot / screenshot / evaluate / act",
				},
				"url":        strProp("open / navigate 必填：要导航到的 URL"),
				"expression": strProp("evaluate 必填：要执行的 JavaScript 表达式"),
				"kind": map[string]any{
					"type": "string", "enum": []string{"click", "type"},
					"description": "act 必填：click / type",
				},
				"ref":       strProp("act 必填：snapshot 返回的 nodes[].ref"),
				"text":      strProp("act + kind=type 必填：要输入的文本"),
				"endpoint":  strProp("调试端口地址，默认 http://127.0.0.1:9222"),
				"target_id": strProp("目标 id，默认第一个 page"),
				"format": map[string]any{
					"type": "string", "enum": []string{"png", "jpeg"}, "default": "png",
					"description": "screenshot 图片格式",
				},
				"quality": map[string]any{
					"type": "integer", "minimum": 1, "maximum": 100,
					"description": "screenshot + jpeg 的质量（1–100）",
				},
				"max_chars": map[string]any{
					"type": "integer", "minimum": 0,
					"description": "snapshot 文本截断长度",
				},
			}, "action"),
		},
		{
			Name:        "talon_process",
			Description: "管理节点上的后台进程。action=start/list/log/kill；进程按 --session 隔离。",
			InputSchema: objectSchema(map[string]any{
				"host": hostProp(),
				"action": map[string]any{
					"type": "string", "enum": []string{"start", "list", "log", "kill"},
					"description": "start 需要 command；log/kill 需要 process_id；list 无必填",
				},
				"command":    strProp("start 要执行的命令"),
				"cwd":        strProp("start 的工作目录"),
				"process_id": strProp("log/kill 的进程 id"),
				"offset": map[string]any{
					"type": "integer", "minimum": 0, "default": 0, "description": "log 的起始字节偏移",
				},
			}, "action"),
		},
		{
			Name:        "talon_notify",
			Description: "在节点上弹出系统通知。",
			InputSchema: objectSchema(map[string]any{
				"host":  hostProp(),
				"title": strProp("通知标题"),
				"body":  strProp("通知正文"),
				"type":  strProp("通知类型（可选）：short / long / silent"),
			}, "title", "body"),
		},
	}
}
