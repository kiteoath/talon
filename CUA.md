# cua-driver 可选插件（按元素操作）

## 状态

后端 + CLI 已实现。`computer.act` 在原有坐标/键鼠动作之外新增 `tree` 与
`element` 寻址；没有安装插件时，坐标类动作完全走原 SendInput/XTest 路径，
元素类动作返回 `CUA_UNAVAILABLE`。

元素寻址的传输层是 **常驻 `cua-driver mcp` 子进程 + JSON-RPC 2.0 over
stdio**，不是 `cua-driver call`。`call` 每次都是一次性进程，退出即清掉
daemon 的 per-process 快照，上一版因此 100% 得到 `stale_element_token`。

真实 daemon 上只读的 `initialize` / `start_session` / `list_windows` /
`get_window_state` 已用真实 `cua-driver 0.52.0` 手工探测通过；**element 点击
未执行**，也未被自动化测试验证（沙箱不保证交互桌面，且点击有真实副作用）。
契约层由 `internal/cuaplugin/testdata/fake-cua-mcp`（stdio JSON-RPC 假驱动）
与 `fake-cua-driver`（一次性 CLI 假驱动）覆盖。

## 探测顺序

1. `--cua-driver <path>`（`talon cua ...`）
2. `config.toml` 的 `cua.driver_path`
3. `<data-dir>/plugins/cua/cua-driver[.exe]`
4. `PATH` 里的 `cua-driver`

命中候选后必须执行 `cua-driver manifest` 并拿到 `binary_version` 才算可用。
显式 `--cua-driver` / `cua.driver_path` 失败时不会静默回退到别的副本。
最低版本按 `0.35.0` 处理（token-only element 寻址与 `tree_format=elements`）。

## CLI

```
talon cua status
talon cua daemon start|stop
talon cua daemon autostart on|off|status
talon cua update check
```

`status` 永远退出 0；插件不存在时输出 `{"installed":false,...}`。
`daemon start` 以 detached 方式启动 `cua-driver serve`，stdout/stderr 追加到
`<data-dir>/logs/cua-daemon.log`，随后轮询 `status` 最多 10 秒。

## MCP over stdio

`Manager` 第一次需要元素操作时启动一个常驻子进程：

```
cua-driver mcp
```

握手与逻辑会话：

```
initialize
notifications/initialized
tools/call start_session {"session":"talon-<pid>-<random>"}
tools/call <tool>        # 每次 arguments 都带同一个 session
...
tools/call end_session {"session":"..."}
关闭 stdin
```

要点：

- JSON-RPC 2.0 行分隔（每行一个对象），客户端自写，无第三方 MCP/JSON-RPC
  依赖，零 cgo。
- 结构化结果只取 `result.structuredContent`；`result.content[].text` 只当摘要。
- `result.isError:true` 时错误码取 `structuredContent.code`（如
  `stale_element_token` / `tool_invocation_failed`）。
- stdout 只走 JSON-RPC；空行、banner 等非 JSON 行直接跳过。日志在 stderr。
- 子进程环境加 `CUA_DRIVER_RS_UPDATE_CHECK=false`。
- MCP 运行时不需要 CLI daemon socket：`status` 探测结果为 `unknown`（探测本身
  无法分类）时仍尝试 MCP；`stopped` / `unhealthy` 仍直接 `CUA_UNAVAILABLE`。

## 自愈与重放

- 单次调用超过 `timeout_ms`（默认 15000）→ 返回 `CUA_TIMEOUT`，连接标记为
  suspect 并杀掉；下一次非生命周期调用前重建连接。
- 断线（写失败/EOF/管道破裂）→ 标记断开；下一次调用前重建，重建后立刻补发
  `start_session`，session id 不变。
- 重建在一次调用内只允许一次；再失败返回 `CUA_UNAVAILABLE`。
- **只对读取类重放一次**：`get_window_state`、`list_apps`、`list_windows`、
  `get_cursor_position`、`get_displays`、`get_screen_size`。
- **写入类绝不重放**：`click`、`type`、`key`、`drag`、`scroll`。请求已经写出、
  响应丢失，不代表动作没执行；重放可能点两次/输入两遍。返回
  `CUA_UNAVAILABLE` 并在 detail 里说明 outcome unknown / not replayed。
- 未知工具按写入类处理（fail closed）。

降级：MCP 连接建立失败时，只对读取类窗口发现与 `get_window_state` 保留一次
`cua-driver call` 尝试；`click` 等写入动作永不走该降级。

退出：`Manager.Close` 先发 `end_session`，再关 stdin，最后等待/杀掉子进程。
`executor.ConfigureCUA` 之后由 `executor.CloseCUA` 在 hub/node 退出路径调用；
`executor.Run` 签名不变。

## protocol 扩展（只增不改）

读树：

```json
{"action":"tree","window":"HBuilder X","query":"重新获取","max_elements":250}
```

按元素点击：

```json
{"action":"click","window":"HBuilder X","element":"重新获取"}
```

可选 `element_index` + `snapshot_id`、`match`（`exact|contains`，默认
`exact`）、`role`。`tree` 默认不返回截图；`with_screenshot:true` 时只返回
独立的 `screenshot_path`，不把 base64 塞进 elements。

## 状态模型与错误

`Status`：`installed/path/version/daemon(running|stopped|unhealthy|unknown)/error`。

新增错误码：`CUA_UNAVAILABLE`、`ELEMENT_NOT_FOUND`、`ELEMENT_AMBIGUOUS`、
`ELEMENT_STALE`、`CUA_TIMEOUT`。错误 envelope 仍以 `{"error":"CODE"}` 开头，
插件错误额外带 `code/detail/candidates|elements|stderr`。

- 多匹配：`ELEMENT_AMBIGUOUS`，附全部候选（label/role/frame/token），不自行挑选。
- 零匹配：`ELEMENT_NOT_FOUND`，附该窗口前 20 个可交互元素 label。
- token 失效：只重取一次快照并重试一次；第二次仍失效返回 `ELEMENT_STALE`。
- 调用超时：`CUA_TIMEOUT`，detail 带 `timeout_ms`，stderr 带子进程诊断。
- 传输断开且动作可能是写入类：`CUA_UNAVAILABLE`，绝不自动重放。

## 快照缓存

每个 Manager 以 `(pid, window_id)` 只保留最新一份快照（snapshot_id、元素表、
query/max_elements、截图路径、时间戳）。TTL 30 秒；过期重取。任何新快照写入
同一窗口时把旧快照标记为 stale 并替换。`snapshot_id + element_index` 命中缓存
时直接复用 token；否则按任务要求重新读树。

## daemon detach

Windows 使用 `CREATE_NEW_PROCESS_GROUP | DETACHED_PROCESS`；Linux 使用
`SysProcAttr{Setsid:true}`。`Start` 后立即 `Process.Release()`，Talon 退出不会
等待或带走 daemon。MCP 子进程则相反：它由 Talon 拥有，退出时显式结束。

## 测试

```
go test ./internal/cuaplugin -v
go test ./internal/executor -run TestComputerActCUAProtocol -v
go vet ./...
CGO_ENABLED=0 GOOS=windows go build ./...
CGO_ENABLED=0 GOOS=linux   go build ./...
```

`fake-cua-mcp` 覆盖：握手成功 / `initialize` 超时；同一 session id 贯穿所有
`tools/call`；`structuredContent.elements` 解析；`stale_element_token` 重取重试
一次；断线后重建并补发 `start_session`；超时后下一次调用前重建；读取类只重放
一次；`click` 断线后只发一次；`end_session` 先于 stdin EOF。
`fake-cua-driver` 覆盖探测失败、daemon 未运行与只读 CLI 降级。
