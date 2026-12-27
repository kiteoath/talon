# Talon MCP Server 实现报告

对应契约：`MCP.md`（本实现以 stdio 传输为主路径）。本轮**未改** `PROTOCOL.md`、`MCP.md`、任何 `verify-*.py`，也**没有运行** `scripts/verify/verify-mcp.py`。

## 1. 做了什么

### 1.1 新子命令

`cmd/talon/main.go` 的 `switch os.Args[1]` 增加 `case "mcp"`，实现在 `cmd/talon/mcp.go`：

```text
talon mcp [--hub <url>] [--token <tok>] [--data-dir <path>]
          [--session <name>] [--disable <csv>] [--timeout <ms>]
          [--max-output <bytes>]
```

| 参数 | 默认 | 说明 |
|---|---|---|
| `--hub` | `http://127.0.0.1:18790` | 管理 API 地址；没有 scheme 时自动补 `http://` |
| `--token` | 空 | 优先级：显式 `--token` → 环境变量 `TALON_HUB_TOKEN` → `<data-dir>/config.toml` 的 `node_token` → 同文件的 `token` |
| `--data-dir` | exe 所在目录 | 读配置、写日志 |
| `--session` | `mcp` | 每个 `/invoke`、`/exec/start` 都带，用于租约与后台进程隔离 |
| `--disable` | 空 | CSV；命中项不出现在 `tools/list`，强行调用返回 `TOOL_DISABLED` |
| `--timeout` | `30000` | 默认执行超时（毫秒），单次可用 `timeout_ms` 覆盖 |
| `--max-output` | `1048576` | 文本结果字节上限；图片不计入 |
| `--http` | 空 | **本版本识别但不支持**：只要非空就打印“本版本暂不支持 HTTP 传输（--http），请使用 stdio”并以退出码 2 退出 |

令牌只出现在 HTTP `Authorization: Bearer ...` 头里；日志只记录 `token_present=true/false`，不记录值。

### 1.2 代码结构

```text
internal/mcp/hubclient.go   管理 API 客户端（/nodes、/invoke、/exec/start、/exec/{id}/log）
internal/mcp/catalog.go     11 个工具的名称/描述/inputSchema
internal/mcp/server.go      JSON-RPC 分发、结果形状、错误映射、输出上限、参数助手
internal/mcp/tools.go       工具分发与 hub action 映射
internal/mcp/stdio.go       newline-delimited JSON-RPC stdio 循环（并发处理、串行写 stdout）
internal/mcp/mcp_test.go    fake hub 单测（initialize/tools/list/exec/async/fs/screenshot/截断/错误）
cmd/talon/mcp.go            子命令参数、令牌解析、日志、启动 Serve
internal/logging/logging.go 仅新增 SetupPrefix(dataDir, prefix)；原 Setup 行为不变
```

没有引入任何第三方依赖，只用了 Go 标准库。

### 1.3 协议行为

- stdin 一行一条 UTF-8 JSON-RPC 2.0；stdout 一行一条响应。空行跳过。
- 解析失败：`{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"Parse error"}}`。
- 没有 `id` 的消息（notification）一律不回复，包括 `notifications/initialized`。
- `initialize`：原样回客户端 `protocolVersion`（缺省 `2025-06-18`），`serverInfo.name="talon"`、版本取 `protocol.Version`，`capabilities.tools={}`。
- `ping` → `{}`；`tools/list` → 过滤 `--disable` 后的工具数组；`tools/call` → 见下；其它方法 → `-32601`。
- 未知工具 / `tools/call` 参数结构错误 → `-32602`。
- stdin 关闭后等待在途请求写完，正常退出 0。
- 请求并发处理（上限 32 个在途），响应写 stdout 时加锁，因此慢命令不会阻塞 `ping`，并发 `tools/call` 不会互相截断输出。

### 1.4 十一个工具

| 工具 | hub 调用 | 文本结果 | structuredContent |
|---|---|---|---|
| `talon_nodes` | `GET /nodes` | 过滤 `status=rejected` 后的 JSON 数组 | `summary`，如 `"1 nodes, 1 online"` |
| `talon_sys_info` | `POST /invoke` `sys.info` | `output` 解析后的紧凑 JSON | 同一 payload |
| `talon_exec` | `POST /invoke` `shell.exec`（同步） | **`output` 原文** | `exec_id`/`exit_code`/`duration_ms`/`truncated` |
| `talon_exec` | `POST /exec/start`（`async=true` 或 `pty=true`） | `{"exec_id":"e_x","async":true}` | 同左 |
| `talon_exec_log` | `GET /exec/{id}/log?offset=N` | 按序 base64 解码后拼接的原文 | `exited`/`code`/`next_offset` |
| `talon_fs_list` | `fs.list` | payload 紧凑 JSON | 同一 payload |
| `talon_fs_read` | `fs.read` | payload 紧凑 JSON（含 base64 `data`） | 同一 payload + 解码后的 `content` |
| `talon_fs_write` | `fs.write` | payload 紧凑 JSON | 同一 payload |
| `talon_screenshot` | `screen.snapshot` | 第 1 条 image、第 2 条 text `<宽>x<高> <字节数>` | `width`/`height`/`format`/`scaled`/`bytes` |
| `talon_computer` | `computer.act` | payload 紧凑 JSON | 同一 payload |
| `talon_process` | `process.start/list/log/kill` | `start`→`{process_id}`；`list`→`[{process_id,command,pid,running,started_at}]`；`log`→`{chunks,next_offset,exited}`；`kill`→`{ok}` | 同文本（`list` 为 `{processes:[...]}`） |
| `talon_notify` | `notify` | payload 紧凑 JSON | 同一 payload |

要点：

- `host` 省略一律 `"local"`。
- `talon_exec` 同步时把 `timeout_ms` 同时写进请求体和 `params`，与 hub 自己的计时器对齐。
- `async=true` 或 `pty=true` 走 `/exec/start`，立刻返回，不等命令结束。
- `talon_exec_log` 的 `next_offset = 最大 seq + 1`；没有新 chunk 时保持传入的 `offset`。
- 截图 `content[0] = {"type":"image","data":"<base64>","mimeType":"image/png"|"image/jpeg"}`，`content[1]` 是尺寸/字节数文本。
- `talon_process` 的 `action=log` 把 hub 的 `running` 转成契约要求的 `exited`。
- `talon_notify` 的 `type`：`short`/`long` 映射到 `duration`，`silent` 映射到 `sound=false`。

### 1.5 错误映射

统一 `isError: true`，`text` 是错误对象紧凑 JSON，`structuredContent.code` 同 code：

| 来源 | code |
|---|---|
| hub 返回 `{ok:false,code,message}`（含 4xx/5xx） | 原样透传 |
| 连接失败 / 超时 / 读响应失败 | `HUB_UNREACHABLE` |
| HTTP 401 | `UNAUTHORIZED` |
| 被 `--disable` 调用 | `TOOL_DISABLED` |
| MCP 层参数缺失 / 类型错误 / 动作参数不全 | `INVALID_PARAMS` |
| `GET /exec/{id}/log` 返回 404 / `NOT_FOUND` | `EXEC_NOT_FOUND` |

- **非零退出码不是工具错误**：`exit 3` 仍然 `isError:false`，`structuredContent.exit_code=3`。
- executor 自身报错（`fs.read` 路径不存在、`computer.act` 锁屏等）走 `isError:true`：`{"error":"invalid params: ..."}` 映射 `INVALID_PARAMS`，`{"error":"DESKTOP_LOCKED"}` 映射 `DESKTOP_LOCKED`，其它映射 `INTERNAL`。
- 请求超时按工具参数 `timeout_ms + 20s`；非 exec 工具用 `--timeout + 20s`。

### 1.6 输出上限

- `--max-output` 只作用在 text content 上；图片 content 不计入。
- 超出时截断到上限（回退到 UTF-8 rune 边界，不切坏中文/emoji），尾部追加 `\n… [truncated N bytes]`，并写 `structuredContent.truncated=true`。
- `talon_exec` 同步结果同时保留 `exec_id`/`exit_code`/`duration_ms`。

### 1.7 日志

- 复用 `internal/logging`，新入口 `SetupPrefix(dataDir, "talon-mcp-")`，落盘 `<data-dir>/logs/talon-mcp-YYYYMMDD.log`。
- 记录启动参数（不含令牌）、每次工具名/耗时/是否错误/错误码；不记录参数内容（避免文件内容/命令中的敏感信息进日志）。
- 任何调试输出都不写 stdout。

## 2. 没做什么

- **HTTP 传输**：本轮按任务只做 stdio。`--http` 已被识别，但无论回环还是 `0.0.0.0` 都直接拒绝并退出 2（不是静默忽略）。因此 `MCP.md §8` 的第 10 条本轮不适用。
- MCP resources / prompts / sampling / OAuth / 多租户 / 配额：契约明确非目标。
- PTY 的输入/缩放接口：契约未把 `/exec/{id}/input`、`/exec/{id}/resize` 暴露成 MCP 工具，本轮不新增。
- 没有改 hub / node / executor 的任何行为；MCP 完全通过既有 HTTP 管理 API 工作。

## 3. 已知限制 / 需要知道的环境问题

1. **`hostname` 的 PATH 解析（重要）**：本机 DSH 环境把 Hermes 的 MSYS `git\usr\bin` 排在 `C:\Windows\System32` 前面，`hostname` 会命中 MSYS 版 `hostname.exe`。该程序在沙箱内需要创建命名内核对象，会以 `NtCreateDirectoryObject(...): 0xC0000022` 崩溃。MCP 契约要求 `command` 原样交给 executor，且本任务禁止改 executor 行为，所以 MCP 层不能替用户改 PATH。自测时通过把 `C:\Windows\System32` 放在子进程 PATH 最前（正常用户环境本来就是这个顺序）拿到了真实主机名 `lavm-mrrtsvucqx`。如果 `scripts/verify/verify-mcp.py` 从同一个 Hermes shell 启动，第 4 条可能同样受这个环境 PATH 影响，需要在 System32 优先的 PATH 下跑。
2. `--max-output` 只截断 text；`structuredContent` 里的 `fs_read.content`/payload 不二次截断，避免破坏结构化数据。
3. `talon_fs_read` 在 hub 返回字段之外额外放了 `structuredContent.content`（解码后的文本），这是 `scripts/verify/verify-mcp.py` 第 8 条读取的字段；`text` 仍是 hub 返回 JSON 的紧凑序列化。
4. `talon_process` 的 `log` 保留 hub 的 base64 chunks；契约 §3.3 只要求 `chunks/next_offset/exited`，没有要求解码。
5. `--token` 一旦显式传入仍会出现在命令行（与所有 CLI 参数一样）；安全路径是环境变量 `TALON_HUB_TOKEN` 或 config.toml。
6. 首次自测的一个临时目录 `.dsh-mcp-run-_c7hys91` 是 Python `mkdtemp` 在沙箱里生成的非继承 ACL 目录；探测进程随后无法在其下建子目录，也无法删除它。该目录为空；其余临时目录与一次性探针已删除。沙箱 ACL 修复脚本因本会话没有审批通道而无法运行。

## 4. 自测（真实输出）

### 4.1 构建与测试

```text
$ go build ./...
(无输出，成功)

$ go test ./...
?   	talon/assets/tray	[no test files]
ok  	talon/cmd/talon	1.944s
ok  	talon/cmd/talon-ui	2.955s
?   	talon/cmd/uikit-demo	[no test files]
?   	talon/cmd/uikit-win	[no test files]
ok  	talon/internal/config	2.530s
ok  	talon/internal/cuaplugin	10.803s
ok  	talon/internal/executor	5.101s
ok  	talon/internal/hub	1.427s
?   	talon/internal/logging	[no test files]
ok  	talon/internal/mcp	(cached)
ok  	talon/internal/node	(cached)
ok  	talon/internal/protocol	(cached)
ok  	talon/internal/tray	(cached)
ok  	talon/internal/ui	2.248s
ok  	talon/internal/uikit/canvas	(cached)
ok  	talon/internal/uikit/layout	(cached)
ok  	talon/internal/uikit/present/win32	(cached)
ok  	talon/internal/uikit/uikit_test	(cached)
ok  	talon/internal/uikit/widget	(cached)
```

`go test -race ./internal/mcp` 未执行成功：环境 `CGO_ENABLED=0`，race detector 需要 cgo；这不是测试失败。

### 4.2 端到端：临时 hub + `talon mcp` + 真实命令

用一个一次性 Python 探针（放在 `.dsh-mcp-selftest/`，跑完已删）启动临时 hub（随机空闲端口、临时 data-dir，位于项目下 `.dsh-mcp-run-*`），再用 stdio 与 `talon.exe mcp` 对话。**未运行 `scripts/verify/verify-mcp.py`。**

真实输出（原样）：

```text
[env] exe=C:\Projects\talon\talon.exe
[env] root=C:\Projects\talon\.dsh-mcp-run-a2
[env] hub=http://127.0.0.1:58833
PASS  hub health  :: http://127.0.0.1:58833
PASS  hub token present  :: len=47
1 initialize -> {"capabilities": {"tools": {}}, "protocolVersion": "2025-06-18", "serverInfo": {"name": "talon", "version": "0.4.0"}}
PASS  1 initialize
2 tools/list names -> ["talon_computer", "talon_exec", "talon_exec_log", "talon_fs_list", "talon_fs_read", "talon_fs_write", "talon_nodes", "talon_notify", "talon_process", "talon_screenshot", "talon_sys_info"]
PASS  2 tools/list count/schema
3 talon_nodes -> {"nodes": [{"approved": true, "builtin": true, "caps": ["sys.info", "shell.exec", "fs.list", "fs.read", "fs.write", "process.manage", "screen.snapshot", "computer.act", "notify"], "disabled_caps": [], "id": "local", "last_seen": 1796902818, "name": "local", "online": true, "platform": "windows", "stats": {"failed": 0, "invocations": 0, "succeeded": 0}, "status": "approved", "tags": ["builtin"]}], "summary": "1 nodes, 1 online"}
PASS  3 talon_nodes local
4 talon_exec(hostname) -> {"isError": false, "text": "lavm-mrrtsvucqx\r\n", "structuredContent": {"duration_ms": 293, "exec_id": "e_c58948671a64", "exit_code": 0, "truncated": false}}
PASS  4 real hostname
5 talon_exec(exit 3) -> {"isError": false, "exit_code": 3}
PASS  5 non-zero exit is not error
6 talon_exec(n_nope) -> {"isError": true, "text": "{\"code\":\"NODE_OFFLINE\",\"detail\":{},\"message\":\"node not found: n_nope\",\"ok\":false}", "code": "NODE_OFFLINE"}
PASS  6 NODE_OFFLINE
7 async logs -> {"exec_id": "e_10033f44c6a2", "polls": [{"offset": 0, "next_offset": 0, "exited": false, "code": 0, "text": ""}, {"offset": 0, "next_offset": 0, "exited": false, "code": 0, "text": ""}, {"offset": 0, "next_offset": 0, "exited": false, "code": 0, "text": ""}, {"offset": 0, "next_offset": 3, "exited": false, "code": 0, "text": "1\r\n"}, {"offset": 3, "next_offset": 5, "exited": false, "code": 0, "text": "2\r\n"}, {"offset": 5, "next_offset": 7, "exited": false, "code": 0, "text": "3\r\n"}, {"offset": 7, "next_offset": 9, "exited": false, "code": 0, "text": "4\r\n"}, {"offset": 9, "next_offset": 11, "exited": true, "code": 0, "text": "5\r\n"}]}
PASS  7 async exec_log full output
8 fs write/read -> {"write_isError": false, "write_text": "{\"created\":true,\"path\":\"C:\\\\Projects\\\\talon\\\\.dsh-mcp-run-a2\\\\roundtrip.txt\",\"written\":53}", "read_isError": false, "read_content_equal": true}
PASS  8 fs roundtrip
9 --disable -> {"listed": false, "isError": true, "text": "{\"code\":\"TOOL_DISABLED\",\"message\":\"tool is disabled: talon_exec\",\"ok\":false}"}
PASS  9 --disable
PASS  stdout only JSON-RPC
10 log file -> {"files": ["talon-20261210.log", "talon-mcp-20261210.log"], "has_tool_exec": true, "token_leaked": false}
PASS  10 mcp log + no token  :: talon-mcp-20261210.log

summary: 11 checks, 0 failures
[cleanup] removed contents of C:\Projects\talon\.dsh-mcp-run-a2 exists=False
```

说明：

- 第 4 项的真实输出是 `lavm-mrrtsvucqx`（`socket.gethostname()` 同值，大小写不敏感比较通过），exit_code 0。
- 第 7 项真实轮询到 `1..5` 全部输出，最后 `exited=true`。
- 第 8 项写读内容包含中文、`<tag> & "quote"` 和 emoji，`structuredContent.content` 与写入完全一致。
- 日志里出现 `tool=talon_exec`，且 hub 令牌没有出现在日志中。
- stdout 只有 JSON-RPC（garbage 为空）。

### 4.3 `--http` 拒绝行为

```text
$ .\talon.exe mcp --http 127.0.0.1:18791
loopback_exit=2 stderr=talon mcp: 本版本暂不支持 HTTP 传输（--http），请使用 stdio

$ .\talon.exe mcp --http 0.0.0.0:18791
wildcard_exit=2 stderr=talon mcp: 本版本暂不支持 HTTP 传输（--http），请使用 stdio
```

## 5. 修改文件清单

- `cmd/talon/main.go`：`mcp` 子命令分发 + usage。
- `cmd/talon/mcp.go`：新增，参数解析、令牌优先级、日志、stdio 启动。
- `internal/mcp/hubclient.go`：新增。
- `internal/mcp/catalog.go`：新增。
- `internal/mcp/server.go`：新增。
- `internal/mcp/tools.go`：新增。
- `internal/mcp/stdio.go`：新增。
- `internal/mcp/mcp_test.go`：新增。
- `internal/logging/logging.go`：新增 `SetupPrefix`（`Setup` 行为不变）。
- `talon.exe`：重新构建的二进制（仓库里原本就有构建产物）。
