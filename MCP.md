# Talon MCP Server 契约

> 目标：让**任何** MCP 客户端（Codex CLI / Claude Code / OpenCode / dsh / Hermes）通过标准协议，
> 用同一套工具操作 Talon 名下的所有节点。本文是契约，实现可以自由发挥，字段名与语义不能改。

---

## 1. 形态

同一个二进制，子命令 `mcp`：

```bash
talon mcp                              # stdio 传输（MCP 客户端拉起的子进程）
talon mcp --http :18791                # Streamable HTTP 传输
```

| 参数 | 默认 | 说明 |
|---|---|---|
| `--hub <url>` | `http://127.0.0.1:18790` | 管理 API 地址 |
| `--token <tok>` | 从 `<data-dir>/config.toml` 的 `node_token` 读 | hub 令牌 |
| `--data-dir <path>` | exe 所在目录 | 读配置用 |
| `--session <name>` | `mcp` | 注入到 `/invoke` 的 `session`，用于租约与进程隔离 |
| `--http <addr>` | 空（stdio 模式） | 例如 `127.0.0.1:18791`；`0.0.0.0:18791` 会拒绝启动（见 §7） |
| `--disable <csv>` | 空 | 不暴露的工具名，例如 `--disable talon_computer,talon_notify` |
| `--timeout <ms>` | 30000 | 默认执行超时；单次调用可用参数覆盖 |
| `--max-output <bytes>` | 1048576 | 单次工具返回的文本上限，超出截断并标注 |

**不做**：resources、prompts、sampling、OAuth、多租户。只有 tools。

---

## 2. 协议

- MCP 版本：`2025-06-18`（`initialize` 回报同值；客户端报更低版本时回报客户端版本）
- stdio：**newline-delimited JSON-RPC 2.0**，一行一条消息，UTF-8，`\n` 结尾
- HTTP：单端点 `POST /mcp`，请求体一条 JSON-RPC 或一批，响应 `application/json`；
  客户端 `Accept: text/event-stream` 时用 SSE 逐条返回（每个 JSON-RPC 响应一个 `event: message`）
- 支持的方法：`initialize`、`notifications/initialized`、`ping`、`tools/list`、`tools/call`
- 未实现的方法 → `-32601 Method not found`
- 参数错误 → `-32602 Invalid params`
- **工具自身的失败不走 JSON-RPC error**：一律 `result.isError = true`（见 §5），否则客户端会中断会话

---

## 3. 工具集

十个工具，命名与 Hermes 插件一致。`host` 省略时默认 `local`。

| 工具 | 对应 `/invoke` action | 参数（`*` 必填） |
|---|---|---|
| `talon_nodes` | `GET /nodes` | — |
| `talon_sys_info` | `sys.info` | `host` |
| `talon_exec` | `shell.exec` | `host`, `command`*, `timeout_ms`?, `cwd`?, `pty`?, `async`? |
| `talon_exec_log` | `GET /exec/{id}/log` | `host`, `exec_id`*, `offset`? |
| `talon_fs_list` | `fs.list` | `host`, `path`* |
| `talon_fs_read` | `fs.read` | `host`, `path`*, `offset`?, `limit`? |
| `talon_fs_write` | `fs.write` | `host`, `path`*, `content`*, `encoding`?, `append`?, `mkdirs`? |
| `talon_screenshot` | `screen.snapshot` | `host`, `format`?, `max_width`?, `quality`? |
| `talon_computer` | `computer.act` | `host`, `action`*, `x`?, `y`?, `text`?, `key`?, `direction`?, `amount`?, `to_x`?, `to_y`? |
| `talon_process` | `process.manage` | `host`, `action`*, `command`?, `cwd`?, `process_id`?, `offset`? |
| `talon_notify` | `notify` | `host`, `title`*, `body`*, `type`? |

### 3.1 `talon_exec`

```json
{
  "name": "talon_exec",
  "description": "在指定节点执行命令。默认同步等待结果；async=true 立即返回 exec_id，用 talon_exec_log 增量拉输出。",
  "inputSchema": {
    "type": "object",
    "properties": {
      "host": { "type": "string", "description": "节点 id，省略为 local" },
      "command": { "type": "string", "description": "命令本体；Windows 上就是 PowerShell 代码，不要再包一层 powershell -Command" },
      "timeout_ms": { "type": "integer", "minimum": 0, "maximum": 3600000, "default": 30000 },
      "cwd": { "type": "string" },
      "pty": { "type": "boolean", "default": false },
      "async": { "type": "boolean", "default": false }
    },
    "required": ["command"]
  }
}
```

- `timeout_ms=0` 表示不设超时（仅 `async=true` 或 `pty=true` 时有意义）
- 同步返回：`{"exec_id":"e_x","exit_code":0,"duration_ms":42,"output":"...","truncated":false}`
- 异步返回：`{"exec_id":"e_x","async":true}`，输出用 `talon_exec_log` 拉

### 3.2 `talon_screenshot`

返回 MCP **image content**，不要塞进文本：

```json
{ "content": [{ "type": "image", "data": "<base64>", "mimeType": "image/png" }] }
```

- `format`: `png`(默认) / `jpeg`；`max_width`: 整数，0 表示原始；`quality`: 1–100（jpeg 有效）
- 同时在 `content` 后追加一条 `{"type":"text","text":"<宽>x<高> <字节数>"}`，方便弱模型读懂

### 3.3 `talon_process`

`action` ∈ `start` / `list` / `log` / `kill`：

| action | 必填 | 返回 |
|---|---|---|
| `start` | `command` | `{"process_id":"p_x"}` |
| `list` | — | `[{"process_id","command","pid","running","started_at"}]` |
| `log` | `process_id` | `{"chunks":[...],"next_offset":N,"exited":bool}` |
| `kill` | `process_id` | `{"ok":true}` |

---

## 4. 结果形状

成功：

```json
{ "content": [{ "type": "text", "text": "<工具自己的 JSON 或纯文本>" }], "isError": false }
```

- `talon_exec` 的 `text` 就是命令输出原文（不是 JSON 包一层），附加信息放 `structuredContent`
- 其余工具 `text` 是 hub 返回 JSON 的紧凑序列化
- 超过 `--max-output` 时截断，尾部补 `\n… [truncated N bytes]`，并在 `structuredContent.truncated=true`

---

## 5. 错误

统一 `isError: true`，`text` 是 hub 错误对象：

```json
{
  "content": [{
    "type": "text",
    "text": "{\"ok\":false,\"code\":\"NODE_OFFLINE\",\"message\":\"node is offline\"}"
  }],
  "isError": true,
  "structuredContent": { "code": "NODE_OFFLINE" }
}
```

映射规则：

| 来源 | code |
|---|---|
| hub `/invoke` 返回 `{ok:false, code, message}` | 原样透传 |
| hub 不可达（连接失败/超时） | `HUB_UNREACHABLE` |
| hub 返回 401 | `UNAUTHORIZED` |
| 工具被 `--disable` 后仍被调用 | `TOOL_DISABLED` |
| 参数不合法（MCP 层已校验，但仍有余量） | `INVALID_PARAMS` |
| `exec_id` 不存在 | `EXEC_NOT_FOUND` |

---

## 6. `talon_nodes` 的返回

```json
{
  "content": [{ "type": "text", "text": "[{\"id\":\"local\",\"name\":\"local\",\"platform\":\"windows\",\"online\":true,\"status\":\"approved\",\"caps\":[...]}]" }]
}
```

- 过滤 `status=rejected` 的节点（与 UI 一致）
- 附带一行人类可读摘要到 `structuredContent.summary`，例如 `"5 nodes, 2 online"`

---

## 7. 安全

- **stdio 模式**是主路径：客户端拉起子进程，没有网络暴露面
- **`--http` 只允许回环地址**：`127.0.0.1` / `::1`。传 `0.0.0.0` 必须拒绝启动并打印原因
  （要对外就用 nginx 反代回环，不要把令牌面直接摊开）
- 令牌**不进命令行**（`ps` 可见）：优先 `--token` 从环境变量 `TALON_HUB_TOKEN` 读，其次 config.toml
- 日志写 `<data-dir>/logs/talon-mcp-YYYYMMDD.log`，**stdout 只能有 JSON-RPC**（否则客户端解析失败）
- `--disable talon_computer,talon_notify` 后这两个工具**不出现在 `tools/list`**，调用返回 `TOOL_DISABLED`

---

## 8. 验收（`scripts/verify/verify-mcp.py`）

自起临时 hub + 临时 data-dir，随机空闲端口，跑完自清理。**10 条全绿才算完成**：

1. `initialize` 返回 `protocolVersion`、`serverInfo.name == "talon"`、`capabilities.tools`
2. `tools/list` 返回 **11** 个工具（10 个能力 + `talon_exec_log`），每个都有 `inputSchema`
3. `talon_nodes` 返回至少一条 `local`，字段齐全
4. `talon_exec(host=local, command=hostname)` 的 `text` 等于本机主机名，`exit_code==0`
5. `talon_exec(host=local, command="exit 3")` → `exit_code==3` 且 `isError==false`
   （非零退出不是工具错误）
6. `talon_exec(host=n_nope)` → `isError==true`、`structuredContent.code=="NODE_OFFLINE"`
7. `async=true` 起一条慢命令 → 拿到 `exec_id` → `talon_exec_log` 轮询到 `exited==true` 且输出完整
8. `talon_fs_write` + `talon_fs_read` 往返一致（含中文与 `<`、emoji）
9. `--disable talon_exec` 后 `tools/list` 不含它，强行调用返回 `TOOL_DISABLED`
10. `--http 127.0.0.1:<port>` 起服务 → `POST /mcp` 完成 `initialize` + 一次 `tools/call`

附加（不阻塞验收，但要报告结果）：

- `--http 0.0.0.0:port` 必须拒绝启动，退出码非 0，stderr 说明原因
- stdout 严格只有 JSON-RPC：跑完 10 条后 `grep -c '^{'` 与消息数一致，没有杂行
- 并发 4 条 `talon_exec` 互不干扰

---

## 9. 非目标

- 不做 MCP resources / prompts / sampling
- 不做 OAuth / 多租户 / 配额
- 不做工具级审批弹窗（审批在 Talon 的配对/批准层）
- 不替代 hub 管理 API；MCP 只是它的一层门面

---

## 10. 工作量与分工

| 项 | 谁 |
|---|---|
| 本契约、`scripts/verify/verify-mcp.py` | 主 agent |
| `internal/mcp/` 实现、`cmd/talon` 接子命令 | dsh |
| 最终验收（亲手跑 scripts/verify/verify-mcp.py） | 主 agent |

预估：实现 2 天（stdio + HTTP + 11 个工具 + 错误映射），验收脚本半天。
