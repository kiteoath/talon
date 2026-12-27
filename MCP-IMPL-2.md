# Talon MCP Server 第二轮实现报告：Streamable HTTP

对应契约：`MCP.md` §2、§7。

本轮只增加 HTTP 传输。**未修改** `PROTOCOL.md`、`MCP.md`、`scripts/verify/verify-mcp.py` 或任何 `verify-*.py`，也**没有运行** `scripts/verify/verify-mcp.py`／任何 `verify-*.py`。没有引入第三方依赖（只用 `net/http` 等标准库）。

## 1. 结论

- 新增 `talon mcp --http 127.0.0.1:<port>`，单端点 `POST /mcp`，与 stdio 共用同一套 `Server.Handle` 分发、11 个工具、令牌解析和错误映射。
- JSON 响应与 SSE（`Accept: text/event-stream`）两种响应形状都已实现。
- `GET /mcp` → `405 + Allow: POST`；其它路径 → `404`。
- `--http` 只允许 `127.0.0.1` / `[::1]` / `localhost`；`0.0.0.0`、`::`、空 host 一律退出码 2，并提示改用反代。
- 请求体上限 8 MiB（超出 `413`）；解析错误 `-32700`、未知方法 `-32601`、参数错误 `-32602`，HTTP 状态均为 200。
- `SIGINT`/`SIGTERM` 触发 `http.Server.Shutdown`，超时 5 秒后强制 `Close`。
- 启动只向 stderr 打一行监听地址，stdout 在 HTTP 模式下保持空。
- 自测 13/13 通过；`go build ./...`、`go test ./...`、`go vet ./internal/mcp` 全绿。

## 2. 改动清单

| 文件 | 改动 |
|---|---|
| `internal/mcp/http.go` | **新增**。HTTP handler、批量处理、SSE 帧、8 MiB 限制、回环地址校验、`ServeHTTP` 生命周期 |
| `internal/mcp/http_test.go` | **新增**。HTTP 路由/SSE/批量/413/并发/优雅关闭/回环校验单测 |
| `cmd/talon/mcp.go` | `--http` 非空时走 `runMCPHTTP`；删掉上一轮的“暂不支持”分支；stdio 调用路径原样保留 |
| `cmd/talon/main.go` | 只在 usage 的 `talon mcp` 参数行补上 `[--http <loopback addr>]`，不涉及协议行为 |

文件行数：`http.go` 262 行、`http_test.go` 376 行、`cmd/talon/mcp.go` 140 行，均低于 800 行。

## 3. 为什么这么拆

### 3.1 直接复用 `Server.Handle`

`server.go` 里已有的签名是：

```go
func (s *Server) Handle(ctx context.Context, line []byte) *rpcResponse
```

它本身就是「一条 JSON-RPC 字节 → 一个响应（notification 返回 nil）」的纯函数，不依赖 stdio 的 reader/writer。因此 HTTP 层**一行分发逻辑都没有重写**：单条请求直接调用 `Handle`，批量只是循环调用 `Handle`。stdio 的 `Serve` 没有被修改，两个传输因此共享同一份 initialize / tools/list / tools/call / 错误映射。

HTTP 专属的只有这些：

```text
解析请求体是单条还是数组（batch）
JSON 解析失败 → -32700
批量里非 object 的元素 → -32600
notification 不产生响应（全部是 notification 时 202）
选择 application/json 还是 text/event-stream 响应
```

### 3.2 并发安全

确认过 `Server` 在 `New` 之后是只读的：

- `Config`、`Disabled`、`tools`、`byName` 只在 `New` 里写，之后只读；
- `hubclient.Client` 的 `Base`/`Token` 只读，`HTTP *http.Client` 是标准库文档保证并发安全的类型；
- 工具 handler 只修改每次调用自己 `make`/字面量创建的 map。

所以**一个 `Server` 实例服务所有 HTTP 请求**，不需要每请求新建 client。`http.Server` 本身为每个连接起 goroutine，10 并发 `tools/call` 走的是同一条已验证过的 hub 客户端路径。

### 3.3 批量与流

- 单条请求 → 响应是 object；批量 → 响应是 array（JSON 路径）。
- SSE 路径为每个 JSON-RPC 响应写一个帧，`data` 是紧凑 JSON（`json.Marshal` 不会产生裸换行），随后 `Flush`。
- 批量按请求顺序处理，读取顺序确定，便于客户端对 id。

### 3.4 生命周期

`cmd/talon/mcp.go` 先 `net.Listen`，这样：

1. 端口被占用能立刻拿到错误并写 stderr（退出码 1）；
2. 支持 `:0`，打印的是 OS 实际分配的端口；
3. 监听成功后才打印 `talon mcp: listening on ...`，探活不会误判。

随后 `signal.NotifyContext(os.Interrupt, syscall.SIGTERM)` 把 ctx 交给 `mcp.ServeHTTP`。`ServeHTTP` 里 `Shutdown` 用 5 秒超时，超时后 `Close` 兜底。监听地址在进入 `ServeHTTP` 前已由 `ValidateLoopbackAddr` 校验。

## 4. 契约对照

| 要求 | 实现 |
|---|---|
| 单端点 `POST /mcp` | `httpHandler` 只接受 `r.URL.Path == "/mcp"` 且方法为 POST |
| 单条或批量请求 | `serveRPC` 按首字节区分 `{` / `[`；批量逐条 `Handle` |
| `Accept` 含 `text/event-stream` → SSE | 按逗号拆 Accept，忽略参数，比较 media type；`event: message` + 一行 `data:` + 空行 |
| 否则 `application/json` | 单条 object、批量 array，末尾换行 |
| `GET /mcp` → 405 + `Allow: POST` | 所有非 POST 的 `/mcp` 都这样处理 |
| 其它路径 → 404 | 精确匹配 `/mcp`，`/mcp/` 也是 404 |
| 只允许回环 | `ValidateLoopbackAddr` 白名单：`127.0.0.1`、`::1`、`localhost`（大小写不敏感），端口必填且 0–65535 |
| 非回环退出码 2 + stderr 说明 | `talon mcp: --http 只允许回环地址（127.0.0.1 / [::1] / localhost），需要对外请用反代: ...` |
| 令牌/hub 解析与 stdio 一致 | 复用原来的 `--hub`/`--token`/`TALON_HUB_TOKEN`/`config.toml` 代码，HTTP 分支之前完全没动 |
| 日志 `<data-dir>/logs/talon-mcp-YYYYMMDD.log` | 复用 `logging.SetupPrefix(*dataDir, "talon-mcp-")` |
| stdout 安静 | HTTP 模式不写 stdout；启动行只写 stderr |
| `ReadHeaderTimeout` | 10s；另设 `IdleTimeout` 2min、`MaxHeaderBytes` 1 MiB |
| 8 MiB 上限 → 413 | `http.MaxBytesReader` + `*http.MaxBytesError` 判定 |
| 解析失败 → -32700 / HTTP 200 | `json.Valid` 先判；错误响应仍走 200 |
| 未知 method / 参数错误 → JSON-RPC error / 200 | 直接复用 `Handle` 的 -32601 / -32602 |
| SIGINT/SIGTERM 优雅关闭 5s | `signalContext` + `Shutdown(5s)` + `Close` 兜底 |
| 端口占用 → 非 0 + stderr | `net.Listen` 失败，stderr 打印 `无法监听 <addr>: ...`，返回 1 |

## 5. 自测（真实输出）

环境：Windows，`go1.27.4 windows/amd64`。测试二进制临时构建在 `C:\Projects\talon\.dsh-mcp2-f8e0ed82\talon.exe`，data-dir 也建在该前缀目录下，跑完已删除。hub 与 MCP 端口均由 `socket.bind(("127.0.0.1", 0))` 取得；hub 用真实 `talon hub`，令牌从 hub 生成的 `config.toml` 读取。

探针脚本（临时，已随目录删除）启动 hub → 启动 `talon mcp --http 127.0.0.1:<port>` → 用 `urllib` 发真实 HTTP 请求。完整输出：

```text
PASS  hub up + token read from config.toml  :: port=63868
[startup stderr] talon mcp: listening on http://127.0.0.1:63870/mcp
PASS  startup line on stderr  :: talon mcp: listening on http://127.0.0.1:63870/mcp
[1 initialize] {"capabilities": {"tools": {}}, "protocolVersion": "2025-06-18", "serverInfo": {"name": "talon", "version": "0.4.0"}}
PASS  1 POST /mcp initialize -> protocolVersion  :: status=200 ct=application/json
[2 talon_nodes] [{"approved": true, "builtin": true, "caps": ["sys.info", "shell.exec", "fs.list", "fs.read", "fs.write", "process.manage", "screen.snapshot", "computer.act", "notify"], "disabled_caps": [], "id": "local", "last_seen": 1796906283, "name": "local", "online": true, "platform": "windows", "stats": {"failed": 0, "invocations": 0, "succeeded": 0}, "status": "approved", "tags": ["builtin"]}]
PASS  2 POST /mcp tools/call talon_nodes -> local node  :: status=200 nodes=1
[3 SSE headers] text/event-stream status 200
[3 SSE body]
event: message
data: {"jsonrpc":"2.0","id":3,"result":{}}
PASS  3 Accept text/event-stream -> SSE framing  :: ct=text/event-stream
[4 0.0.0.0] exit=2 stderr=talon mcp: --http 只允许回环地址（127.0.0.1 / [::1] / localhost），需要对外请用反代: host "0.0.0.0" is not loopback
PASS  4 --http 0.0.0.0 rejected with exit 2  :: exit=2
[5 concurrent] [True, True, True, True, True, True, True, True, True, True]
PASS  5 10 concurrent tools/call all succeed  :: [True, True, True, True, True, True, True, True, True, True]
[extra GET /mcp] status=405 Allow=POST
PASS  extra GET /mcp -> 405 Allow: POST
PASS  extra POST /nope -> 404  :: 404
[extra parse] status=200 error={'code': -32700, 'message': 'Parse error'}
PASS  extra malformed JSON -> -32700 over HTTP 200
PASS  extra batch -> JSON array of 2  :: type=list len=2
[extra busy port] exit=1 stderr=talon mcp: 无法监听 127.0.0.1:63900: listen tcp 127.0.0.1:63900: bind: Only one usage of each socket address (protocol/network address/port) is normally permitted.
PASS  extra occupied port -> non-zero + stderr  :: exit=1
PASS  extra HTTP stdout is empty  :: ''

result: 13/13 checks passed
ALL PASS
```

并发 10 条都是真实 `tools/call` `talon_exec`（`echo probeN`），各自校验输出包含自己的 marker，10/10 成功。

日志文件确认已写入 `<data-dir>/logs/talon-mcp-YYYYMMDD.log`（本机日期 20261210）：

```text
talon-20261210.log        470
talon-mcp-20261210.log   3394
2026/12/10 20:38:05 talon mcp: starting hub=http://127.0.0.1:63868 ...
2026/12/10 20:38:05 talon mcp: cannot listen on 127.0.0.1:63900: ...
2026/12/10 20:38:43 talon mcp: starting hub=http://127.0.0.1:1 ...
```

## 6. stdio 回归

stdio 路径没有改：`mcp.Serve(context.Background(), os.Stdin, os.Stdout, server)` 原样保留，只在它**之前**增加了 `if *httpAddr != "" { return runMCPHTTP(...) }`。用 Python 文本管道（与 MCP 客户端一致的 UTF-8 行模式）对同一二进制做快速回归：

```text
exit: 0
lines: 3
3 {}
1 2025-06-18
2 tools=11
```

三条请求分别是 `initialize`、`tools/list`、`ping`；stdout 只有 3 行 JSON，无杂行。

> 注：直接用 PowerShell 的 `字符串 | exe` 管道时，首行会被加上 BOM，导致服务端按契约返回 `-32700`。这是 PowerShell 管道编码行为，不是 stdio 实现变化；Python 行管道正常。

## 7. 构建与测试

```text
$ go build ./...
build_exit=0

$ go vet ./internal/mcp
vet_exit=0

$ go test ./internal/mcp -count=1
ok  	talon/internal/mcp	2.164s

$ go test ./... -count=1
ok  	talon/cmd/talon	1.451s
ok  	talon/cmd/talon-ui	1.208s
ok  	talon/internal/config	2.281s
ok  	talon/internal/cuaplugin	17.417s
ok  	talon/internal/executor	5.524s
ok  	talon/internal/hub	2.396s
ok  	talon/internal/mcp	1.400s
ok  	talon/internal/node	2.239s
ok  	talon/internal/protocol	0.953s
ok  	talon/internal/tray	1.365s
ok  	talon/internal/ui	3.851s
ok  	talon/internal/uikit/canvas	2.041s
ok  	talon/internal/uikit/layout	1.900s
ok  	talon/internal/uikit/present/win32	0.560s
ok  	talon/internal/uikit/uikit_test	0.839s
ok  	talon/internal/uikit/widget	0.800s
```

新增单测覆盖：回环白名单（含 `:port`、`0.0.0.0`、`[::]`、无端口、坏端口）、initialize/tools/call、SSE 头与帧、批量（含 notification 过滤、仅 notification 返回 202）、405/404、解析错误、未知方法、参数错误、非 object 请求、8 MiB+1 → 413、10 并发、取消 ctx 后 5 秒内正常返回。

## 8. 已知限制

1. **SSE 是一次请求一次的响应流**：每个 POST 的响应写完即结束，不做长连接上的服务端主动通知、`Last-Event-ID` 续传或事件 id。契约只要求“每个 JSON-RPC 响应一个 `event: message`”，当前实现满足；MCP 的 server-initiated notifications 本轮不需要。
2. **批量串行处理**：同一批里的多条 `tools/call` 按顺序执行；不同 POST 之间仍是并发的。若客户端把多个 30s 工具调用塞进一个 batch，总耗时是累加的。
3. **无 `Mcp-Session-Id`、无 CORS、MCP 端点本身不做鉴权**：安全边界依赖“只绑定回环 + hub bearer token”。对外必须按契约走反向代理，不要修改成 `0.0.0.0`。
4. **Accept 协商只看 media type**：`text/event-stream;q=0` 也会被当成接受 SSE；没有实现完整的 q 值排序。真实客户端不会这样发。
5. **关闭超时语义**：`Shutdown` 等 5 秒；若有工具调用超过 5 秒仍未返回，会 `Close` 强制断开，进程以 1 退出（普通无在途请求时以 0 退出）。这是有意的：不让一个卡死的调用永久拖住进程。
6. **Windows 信号**：按契约处理 `os.Interrupt`（Ctrl+C）与 `syscall.SIGTERM`；没有额外订阅 `CTRL_BREAK_EVENT`（Go 映射为 `SIGBREAK`）。优雅关闭逻辑本身已由单测覆盖。
7. `localhost` 在 `net.Listen` 时由系统解析；启动行打印的是 listener 实际绑定的地址（通常就是 `127.0.0.1:<port>`）。

## 9. 清理与未运行项

- 临时目录 `.dsh-mcp2-f8e0ed82`（含临时 `talon.exe`、hub data-dir、探针脚本）已删除，`Test-Path` 为 `False`。
- 没有残留的测试进程。
- **没有运行** `scripts/verify/verify-mcp.py` 或任何 `verify-*.py`；按任务要求，第 10 条应由验收方在最终验收时执行。上面的真实 HTTP 自测与 `scripts/verify/verify-mcp.py` 第 10 条的请求序列等价（`initialize` + `talon_nodes`），预期该条从 SKIP 变为 PASS。
