# `talon exec --stream` 实现说明（第六期 6.4）

`talon exec --stream` 已从「直接退出 2」改为真正消费
`POST /invoke/stream`：命令的 stdout/stderr 边收边写到本机同名流，可直接接管道。
服务端、UI 和已有测试断言均未修改。

## 1. 改动清单

| 文件 | 改动 |
|---|---|
| `cmd/talon/exec.go` | 删除 `--stream` 未实现分支；新增 `--stream --json` 互斥校验；usage/flag 描述改为实际行为；请求体构造完成后分流到流式执行 |
| `cmd/talon/sse.go` | 新增 `readSSE` 解析器、SSE 事件结构、`runExecStream`、HTTP/context 错误映射 |
| `cmd/talon/exec_test.go` | 追加 5 个测试（任务要求的 4 个 + 未知事件跳过） |
| `PROTOCOL.md` | `/invoke/stream` 段补充 CLI 消费方式 |
| `README.md` | 新增 `talon exec --stream` 行为说明和示例 |
| `EXEC-CLI.md` | 把「`--stream` 未实现」的旧描述改为指向本文 |

未改动：`internal/hub/`、`internal/ui/`、`ui/`、`internal/mcp/`、已有测试断言。
未引入任何新依赖。

## 2. 行为

### 2.1 请求

`--stream` 与同步路径使用完全相同的请求体：

```json
{
  "host": "local",
  "action": "shell.exec",
  "params": {"command": "echo hi", "timeout_ms": 30000},
  "session": "cli",
  "timeout_ms": 30000
}
```

区别只有两点：

- URL 从 `/invoke` 换成 `/invoke/stream`；
- 请求头带 `Accept: text/event-stream`。

### 2.2 输出

- `data` 事件的 `chunk` 按 base64 解码；
- `stream == "stdout"` 直接写 `os.Stdout`；
- `stream == "stderr"` 直接写 `os.Stderr`；
- 不加前缀、不插时间戳、不做行缓冲、不补换行；
- `exit` 事件的 `duration_ms` 会解析但**不打印**，保持流干净；
- `start` 事件只解析、不输出；
- 未知 `stream` 名（协议目前只有 stdout/stderr）忽略，避免污染输出管道。

### 2.3 SSE 解析

`readSSE(r io.Reader, cb func(event string, data []byte) error) error` 的行为：

- 用 `bufio.Reader` 按行读取，不依赖 `bufio.Scanner` 的 64 KiB 单行上限；
- 同时接受 `\n` 和 `\r\n`；
- `:` 开头的注释 / keep-alive 行忽略；
- 一帧内的多个 `data:` 行用 `\n` 拼接；
- `event:` 字段决定帧名；没有 `event:` 时按 SSE 规范使用 `message`；
- 未知事件名直接跳过，不报错；`message` 交给回调（调用方也会忽略）；
- 空行触发派发；没有 `data:` 的帧不派发；
- EOF 正常返回；按 SSE 规范，EOF 前没有结束空行的半帧被丢弃；
- 回调返回错误时立即停止读取并原样返回该错误。

## 3. 退出码规则

| 情况 | 退出码 | stderr |
|---|---|---|
| 收到 `exit` 事件 | `exit.code` | 无 |
| 收到 `error` 事件 | 1 | `talon exec: <code>: <message>` |
| 连接中断 / 读到 EOF 但没有 `exit` | 1 | `talon exec: stream interrupted: ...` 或 `stream ended before exit event` |
| 客户端请求 deadline（`--timeout + 20s`） | 1 | `HUB_UNREACHABLE: request deadline exceeded` |
| Ctrl+C | 130 | `talon exec: interrupted` |
| hub 在 SSE 前返回非 2xx | 1 | `talon exec: <code>: <message>` |
| `--stream --json` | 2 | 一行互斥说明 + usage |
| 参数解析错误 / 多余参数 / 缺 `--command` / 负 `--timeout` | 2 | 说明 + usage |

`--timeout` 本身仍由 hub 执行：命令超时后 hub 发送 `exit`（code `124`），
CLI 原样返回 124，不额外打印耗时或错误。

## 4. Ctrl+C 与连接清理

- 用 `signal.NotifyContext(parent, os.Interrupt)` 监听 Ctrl+C；
- 信号到达后 context 取消，`net/http` 关闭请求连接，阻塞中的 SSE 读取立即返回；
- 读取错误路径检查 `ctx.Err()`，`context.Canceled` 映射为 130；
- `defer stop()` 注销信号处理器，`signal.NotifyContext` 内部 goroutine 随之退出；
- `defer resp.Body.Close()` 确保连接被释放；没有自己启动额外 goroutine。

## 5. 自测

### 5.1 构建、vet、单测

```text
$ go build ./...
(无输出，exit 0)

$ go vet ./cmd/talon/
(无输出，exit 0)

$ go test ./cmd/talon/ -run 'TestReadSSE|TestExecStream' -v
=== RUN   TestReadSSEParsesFrames
--- PASS: TestReadSSEParsesFrames (0.00s)
=== RUN   TestReadSSEHandlesCRLFAndComments
--- PASS: TestReadSSEHandlesCRLFAndComments (0.00s)
=== RUN   TestReadSSEJoinsMultiLineData
--- PASS: TestReadSSEJoinsMultiLineData (0.00s)
=== RUN   TestReadSSEIgnoresUnknownEvents
--- PASS: TestReadSSEIgnoresUnknownEvents (0.00s)
=== RUN   TestExecStreamRejectsJSON
--- PASS: TestExecStreamRejectsJSON (0.00s)
PASS
ok  	talon/cmd/talon

$ go test ./cmd/talon/
ok  	talon/cmd/talon
```

测试环境需要把 `GOCACHE` 指到仓库内（例如 `.gocache`），否则默认缓存目录在
当前沙箱中不可写；这不影响仓库代码。

### 5.2 真实 hub 联调

用 `go build -o .tmp/talon-stream-test.exe ./cmd/talon`，临时 data-dir 起
`talon hub`（内置 `local` 节点），从 `config.toml` 读 `node_token` 后运行 CLI。
以下是探针原始结果：

```text
# stdout / stderr 分流 + 非零退出码
PROBE basic: exit=7 stdout=b'out-line\r\n' stderr=b'err-line\r\n'

# 退出码透传
PROBE exit3: exit=3 stdout=b'' stderr=b''

# --stream --json 互斥
PROBE reject-json: exit=2 stdout=b'' stderr=b'talon exec: --stream cannot be combined with --json\nUsage: ...'

# hub 超时 -> exit 事件 code=124
PROBE timeout: exit=124 stdout=b'' stderr=b''

# --cwd 透传
PROBE cwd: exit=0 stdout=b'C:\\Projects\\talon\r\n' stderr=b''

# 直接接管道：没有前缀，只有远端字节
PIPE: exit=0 piped_stdout=b'alpha\r\nbeta\r\n' stderr=b''

# 流中 hub 被杀：CLI 报中断并退出 1
INTERRUPT: exit=1 stdout=b'' stderr=b'talon exec: stream interrupted: read tcp ...: An existing connection was forcibly closed by the remote host.\n'

# error 事件（hub 输出上限）
OUTPUT-LIMIT: exit=1 stdout_len=0 stderr=b'talon exec: OUTPUT_LIMIT: execution output exceeded max_output_bytes\n'

# SSE 建立前的 HTTP 错误
BAD-TOKEN: exit=1 stdout=b'' stderr=b'talon exec: UNAUTHORIZED: missing or invalid bearer token\n'
NO-NODE:   exit=1 stdout=b'' stderr=b'talon exec: NODE_OFFLINE: node not found: n_nope\n'
```

`--command -`（从 stdin 读命令）与 JSON 互斥分支共享同一套请求构造，未单独做流式联调。

## 6. 未覆盖 / 已知限制

1. **真实 Ctrl+C 的 130 未做自动化测试**：Windows 控制台向子进程组发送
   `CTRL_C_EVENT` 需要额外的控制台/进程组设置，本次联调未构造。代码路径已实现
   （`signal.NotifyContext` → 取消请求 → `context.Canceled` → 130），但只有
   代码审查，没有实际按键探针。
2. **本机 stdout/stderr 写失败（如管道读端提前关闭 / EPIPE）**未单独测试；
   代码会返回 `cannot write stdout/stderr` 并以 1 退出。
3. **畸形 SSE 帧**：非法 data JSON、非法 base64、非法 exit JSON 都会以 1 退出，
   但没有对应的单元/联调用例。
4. **EOF 前缺少结束空行的半帧**按规范丢弃，没有专门测试。
5. **未知 `stream` 名**被忽略，没有专门测试（协议目前不会产生）。
6. **超大输出 / 多分片交错 / 长时间流**：只验证了常规输出和 hub 输出上限；
   没有做吞吐或压力测试。
7. **非 UTF-8 / 二进制负载**：CLI 直接写解码后的原始字节，理论上二进制安全，
   未用真实 NUL/非法 UTF-8 命令输出验证。
8. **`--command -` + `--stream`** 未单独联调。
9. **Linux 运行**未验证；本次只在 Windows 上构建和联调。代码只使用标准库
   `net/http`、`os/signal`、`encoding/base64`，无平台特定调用。
10. `duration_ms` 按需求在非 JSON 流式模式下不打印；需要耗时的用户仍应使用
    同步 `--json` 路径。

## 7. 冲突

无。未触碰禁区目录，因此没有 `BLOCKED.md`。
