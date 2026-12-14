# `talon exec` 实现说明

`talon exec` 是给「能跑 shell、但不是 MCP 客户端」的 agent 用的同步执行入口：
一条命令拿到远端 stdout 和远端退出码。实现直接复用 `internal/mcp` 的 hub
HTTP 客户端，没有复制第二套鉴权/错误映射，也没有改 MCP 的 stdio 或 HTTP 行为。

## 1. 改动清单

| 文件 | 改动 |
|---|---|
| `cmd/talon/exec.go` | 新增 `runExec(args []string) int`、参数校验、请求构造、输出/错误映射、用法文本 |
| `cmd/talon/main.go` | 增加 `case "exec"`；`usage()` 增加 `talon exec` 行 |
| `cmd/talon/exec_test.go` | 新增数值/字符串类型断言与 `--json` 结构的小单测 |

`PROTOCOL.md`、`MCP.md`、`verify-*.py`、`internal/mcp/*`、`internal/hub/*`、
`internal/executor/*` 均未修改。

## 2. 行为实现

### 2.1 参数与退出码

```text
talon exec [--hub <url>] [--token <tok>] [--data-dir <path>] [--session <name>]
           [--host <id>] (--command <cmd> | --command -)
           [--cwd <path>] [--timeout 30s] [--json] [--stream]
```

- 参数解析用标准库 `flag.NewFlagSet("exec", flag.ContinueOnError)`；解析错误、
  多余位置参数、缺少/空 `--command`、负 `--timeout`、`--stream --json` 组合
  都以 **2** 退出，并把用法写到 stderr。
- `--command -`：从 stdin 读整段，去掉尾部 `\r`/`\n`；读空后按参数缺失处理（2）。
- `--host` 默认 `local`，`--session` 默认 `cli`。
- `--cwd` 非空时透传为 `params.cwd`。
- 远端退出码直接作为本进程退出码；`--json` 不影响退出码。
- hub 错误（`NODE_OFFLINE`、`UNAUTHORIZED`、`TIMEOUT` 等）写 stderr，
  退出码 **1**；hub 不可达也归一为 `HUB_UNREACHABLE` + **1**。

### 2.2 请求体

```json
{
  "host": "local",
  "action": "shell.exec",
  "params": {
    "command": "hostname",
    "timeout_ms": 30000
  },
  "session": "cli",
  "timeout_ms": 30000
}
```

调用链：`mcp.NewClient(hub, token).Invoke(ctx, body)`。没有新增 hub 端点，也没有
绕开 `/invoke`。

### 2.3 输出

- 普通模式：`io.WriteString(os.Stdout, output)`，不补换行。远端输出里的换行
  原样保留。
- `--json`：只写一行 JSON（末尾一个 `\n`），字段固定为：

```json
{"exec_id":"e_...","ok":true,"exit_code":0,"duration_ms":273,"output":"..."}
```

`ok` 取 hub 返回的布尔值；缺失时退化为 `exit_code == 0`。`exec_id`/`output`
取字符串，`exit_code`/`duration_ms` 用同时接受 `float64`、`int64`、
`json.Number` 的辅助函数读取，避免对 JSON 数字做不安全的单类型断言。

### 2.4 令牌与超时

令牌优先级与 `talon mcp` 一致：

1. `--token`
2. 环境变量 `TALON_HUB_TOKEN`
3. `config.toml` 的 `node_token`（hub data-dir）
4. `config.toml` 的 `token`（node data-dir）

`--timeout` 使用 Go duration，默认 `30s`，`0` 表示不设超时。请求体里的
`timeout_ms` 与 `params.timeout_ms` 对齐；客户端 deadline 为
`timeout + 20s`，给 hub 自己的超时响应留出回传时间，避免 CLI 先于 hub 取消。

> `/invoke` 对 `timeout_ms <= 0` 有历史 20s 默认值，executor 对
> `params.timeout_ms <= 0` 也有 30s 默认值。为了让 `--timeout 0` 真正表示
> 「不设超时」，CLI 在两个字段里发送约 100 年的哨兵值，并取消客户端 deadline；
> 这是对现有端点语义的兼容处理，没有改动 hub。

### 2.5 `--stream`

第六期已实现（详见 `EXEC-STREAM.md`）。传 `--stream` 时改走
`POST /invoke/stream`，`stdout`/`stderr` 的 base64 分片边收边写本机同名流，
不加前缀、不打印耗时；进程退出码取 `exit` 事件的 `code`。`--stream` 与
`--json` 互斥（同一 stdout 不能同时承载 JSON 和裸流），组合时以 **2** 退出。

## 3. 真实自测

环境：Windows / amd64，随机空闲端口 `49901`，临时 data-dir
`C:\Projects\talon\.dsh-exec-30382343\hub`（前缀符合要求）。先起 hub：

```text
talon.exe hub --port 49901 --data-dir C:\Projects\talon\.dsh-exec-30382343\hub
```

健康检查通过后，从 `config.toml` 读到 `node_token`，再执行下面的命令。输出是
探针（`subprocess.run(capture_output=True, text=True)`）的原始记录，`\n`/`\r\n`
是实际换行；成功自测结束后临时目录已删除（`exists=False`）。

### 1) 基本执行

```text
> talon.exe exec --hub http://127.0.0.1:49901 --data-dir C:\Projects\talon\.dsh-exec-30382343\hub --command hostname
exit=0
stdout='lavm-mrrtsvucqx\n'
stderr=''
```

本机主机名是 `lavm-mrrtsvucqx`，匹配。

### 2) 远端非零退出码透传

```text
> talon.exe exec --hub http://127.0.0.1:49901 --data-dir C:\Projects\talon\.dsh-exec-30382343\hub --command "exit 3"
exit=3
stdout=''
stderr=''
```

### 3) `--json`

```text
> talon.exe exec --hub http://127.0.0.1:49901 --data-dir C:\Projects\talon\.dsh-exec-30382343\hub --json --command hostname
exit=0
stdout='{"exec_id":"e_cbec25d6f144","ok":true,"exit_code":0,"duration_ms":273,"output":"lavm-mrrtsvucqx\\r\\n"}\n'
stderr=''
```

解析后的对象（真实值）：

```json
{"exec_id":"e_cbec25d6f144","ok":true,"exit_code":0,"duration_ms":273,"output":"lavm-mrrtsvucqx\r\n"}
```

`exec_id` 是字符串，`ok` 是布尔值，`exit_code`/`duration_ms` 是数字，
`output` 含主机名且保留远端换行。

### 4) 不存在的节点

```text
> talon.exe exec --hub http://127.0.0.1:49901 --data-dir C:\Projects\talon\.dsh-exec-30382343\hub --host n_nope --command x
exit=1
stdout=''
stderr='talon exec: NODE_OFFLINE: node not found: n_nope\n'
```

### 5) 命令从 stdin 读

```text
> echo hostname | talon.exe exec --hub http://127.0.0.1:49901 --data-dir C:\Projects\talon\.dsh-exec-30382343\hub --command -
exit=0
stdout='lavm-mrrtsvucqx\n'
stderr=''
```

探针等价于向 stdin 写入 `hostname\n`；远端输出主机名，退出码 0。

### 额外验证

```text
# hub 不可达
> talon.exe exec --hub http://127.0.0.1:49910 --data-dir ... --command hostname
exit=1
stderr='talon exec: HUB_UNREACHABLE: Post "http://127.0.0.1:49910/invoke": dial tcp 127.0.0.1:49910: connectex: No connection could be made because the target machine actively refused it.\n'

# --stream 明确未实现
> talon.exe exec --hub http://127.0.0.1:49901 --data-dir ... --stream --command hostname
exit=2
stderr='talon exec: --stream 本轮未实现（请使用同步执行，或等待后续版本）\nUsage: ...'

# 缺少 --command
> talon.exe exec --hub http://127.0.0.1:49901 --data-dir ...
exit=2
stderr='talon exec: --command is required\n\nUsage: ...'

# --timeout 0
> talon.exe exec --hub http://127.0.0.1:49901 --data-dir ... --timeout 0 --command hostname
exit=0
stdout='lavm-mrrtsvucqx\n'
stderr=''

# --cwd 透传
> talon.exe exec --hub http://127.0.0.1:49901 --data-dir ... --cwd C:\Projects\talon --command "(Get-Location).Path"
exit=0
stdout='C:\\Projects\\talon\n'
stderr=''
```

## 4. 构建与测试

```text
$ go build ./...
(无输出，exit 0)

$ go vet ./...
(无输出，exit 0)

$ go test ./...
?    talon/assets/tray            [no test files]
ok   talon/cmd/talon              (cached)
ok   talon/cmd/talon-ui           (cached)
?    talon/cmd/uikit-demo         [no test files]
?    talon/cmd/uikit-win          [no test files]
ok   talon/internal/config        (cached)
ok   talon/internal/cuaplugin     (cached)
ok   talon/internal/executor      2.582s
ok   talon/internal/hub           (cached)
?    talon/internal/logging       [no test files]
ok   talon/internal/mcp           (cached)
ok   talon/internal/node          (cached)
ok   talon/internal/protocol      (cached)
ok   talon/internal/tray          (cached)
ok   talon/internal/ui            (cached)
ok   talon/internal/uikit/canvas  (cached)
ok   talon/internal/uikit/layout  (cached)
ok   talon/internal/uikit/present/win32 (cached)
ok   talon/internal/uikit/uikit_test    (cached)
ok   talon/internal/uikit/widget        (cached)
```

说明：一次全量运行曾命中既有的 `TestComputerActCUAProtocol` 5 秒 manifest 超时
偶发失败；单独重跑该用例通过，随后全量重跑也全部通过。上面的结果是最终状态。

## 5. 已知限制

1. `--stream` 已在第六期实现，见 `EXEC-STREAM.md`；本文其余内容保留为同步路径的实现记录。
2. `--timeout 0` 用约 100 年哨兵值绕过 `/invoke`/executor 的零值默认超时；
   对实际使用等价于不超时，但并非协议层面的 `timeout_ms:0` 透传。
3. 只做同步一次性 `shell.exec`；不支持 `pty`、`async`、`/exec/{id}/log`
   增量拉取。需要这些能力仍走 `talon mcp`。
4. hub 的 `/invoke` 在 `TIMEOUT`、`NODE_OFFLINE` 等错误路径不返回已经产生的
   部分输出；因此这些场景下 CLI 只有 stderr 错误，没有部分 stdout。
5. `output` 经 hub 的 JSON 字符串传输；非 UTF-8 字节可能被替换，不提供二进制
   安全通道。
6. 退出码是操作系统退出码；POSIX 上只能观察到低 8 位，Windows 上为 32 位。
7. 单次请求、无重试；客户端 deadline 为 `timeout + 20s`，超时后报
   `HUB_UNREACHABLE`（请求未能从 hub 拿到响应）。
8. 自测临时目录已清理；开发早期两次失败探针留下的两个空/仅含探针文件的
   `.dsh-exec-*` 目录（`m33t2nqo`、`nh63w1am`）因 `tempfile.mkdtemp` 生成的
   受保护 DACL，在当前低完整性沙箱内无法删除，需要在完全权限会话中清理。它们
   不是本轮成功自测的产物。

## 6. 兼容性声明

- 没有改 `internal/mcp` 的任何函数语义；`exec.go` 只调用已有的
  `NewClient`、`Invoke`、`HubError`。
- 没有改 MCP 的 stdio（`mcp.Serve`）或 HTTP（`runMCPHTTP`/`ServeHTTP`）路径。
- 没有改 hub 的 `/invoke` 行为；`talon exec` 是普通认证 HTTP 客户端。
- 没有运行任何 `verify-*.py`。
