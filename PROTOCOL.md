# Talon 协议 v1

> 一个大脑，几只爪。`talon hub` 管连接，`talon node` 执行，本机 `talon-ui.exe` 配设置。
> 本文是**契约**。实现可以自由发挥，字段和语义不能改。

---

## 1. 组件与端口

```
talon.exe        同一个二进制，三种模式：hub / node / doctor
talon-ui.exe     设置与管理窗口（Wails，按需启动）
```

| 通道 | 地址 | 谁用 | 认证 |
|---|---|---|---|
| node 接入 | `wss://<domain>/hub`（对外） | node → hub | 节点令牌 |
| 管理 API | `127.0.0.1:18790`（**仅回环**） | Hermes 插件 / UI / CLI | `Authorization: Bearer <hub_token>` |
| 本机 IPC | `\\.\pipe\talon` | UI → node/hub 守护进程 | 管道 ACL（同用户） |

**node 永远不监听任何端口。**

---

## 2. 启动模式

```bash
talon hub  --port 18790 --data-dir "C:\Programs\talon" [--public-url wss://...]
           [--max-output-bytes 67108864] [--max-connections 256]
talon node --hub wss://... --token <token> [--data-dir ...]
talon doctor          # 自检：端口、权限、桌面会话、能力可用性
```

- **hub 启动时自动把本机注册为内置节点 `local`**（不需要配对，永远在线，不可删除）。
- 数据目录默认取 exe 所在目录；`--data-dir` 可覆盖。

### 2.1 两道闸

| 参数 | 默认 | 含义 |
|---|---|---|
| `--max-output-bytes` | 67108864（64 MiB） | 单次 `/invoke` / `/invoke/stream` 的累计输出上限（解码后字节）。超过即 `413 OUTPUT_LIMIT` 并终止该执行。`<=0` 不限制 |
| `--max-connections` | 256 | 同时存在的已升级 WS 连接数上限。超过时新 `/hub` 握手在升级前返回 `503 TOO_MANY_CONNECTIONS`。`<=0` 不限制 |

默认值下调大等于当前所有验收场景，调小可防一条命令吃光内存。

---

## 3. 认证

### 3.1 令牌从哪来

- hub **首次启动时随机生成**一枚接入令牌：`tln_` + 32 字节 base64url（46 字符左右），写入 `config.toml` 的 `node_token`。
- 之后每次启动读同一个值，**不重新生成**（除非重置）。
- **Hub UI 可以重置**：生成新值，旧值立即失效，所有在线节点断开；UI 要提示「重置后每台节点都要改配置」。

### 3.2 node 怎么用

```
talon node --hub wss://... --token tln_xxx
```

- 令牌通过 WS 握手头 `Authorization: Bearer tln_xxx` 传递。
- hub 用**常量时间比较**（`subtle.ConstantTimeCompare`）校验。
- **不匹配 → 立即关闭连接，不回任何业务帧**（不回 `pending`、不回错误详情，避免探测）。
- **令牌错误时 node 立即退出、不自动重连**（退出码 1，stderr 打一行），避免无意义的暴力重试。
- 令牌正确但**未批准**的节点可以连上，但只能收 `pending` 帧，不能执行任何动作。

### 3.3 失败与封禁

- 每次令牌校验失败，按**远端 IP** 计数，窗口默认 5 分钟。
- 窗口内失败 ≥ `--fail-threshold`（默认 5）→ 封禁该 IP `--lockout`（默认 15 分钟）。
- 封禁期间：连接**立即关闭**，不返回任何信息，也不计入新的失败次数（避免无限延长）。
- 封禁表持久化到 `data/hub.json`，Hub UI 可查看、可手动解封。
- 判定远端 IP 的规则：
  - 直连时用 TCP 对端地址。
  - 走反代时，只有当对端在 `--trusted-proxies`（默认 `127.0.0.1`）里，才采信 `X-Forwarded-For` 的第一个地址。
  - 两者都不满足 → 用 TCP 对端地址。

### 3.4 与管理 API 的关系

- 管理 API（`127.0.0.1:18790`）**用同一枚令牌**，简化配置。
- 因为管理 API 只绑回环，令牌泄露的危害面限于「能否连上 node 通道」。
- **反代必须只放行 `/hub` 路径的 WS 升级**，其余路径一律 403 —— 否则 node 令牌就能摸到管理 API。

### 3.5 配对码

一次性凭据，10 分钟有效，格式 `XXXX-XXXX`（8 位十六进制）。用码接入的节点**自动批准**，并换发该节点专属令牌。

- hub 生成：`POST /pair/code`（管理 API，需 Bearer），同时最多 8 个未使用的码；
- node 接入：`talon node --pair XXXX-XXXX`，WS 握手头 `X-Talon-Pair`；
- 码用一次即作废；错误尝试计入现有失败封禁，错误响应不透露具体原因；
- 成功后 `welcome` 帧带 `node_token`（`tln_p_` 前缀），node 写入自己的 `config.toml`；
- hub 只存该 token 的 SHA-256，按 node_id 持久化在 `data/hub.json`，hub 重启后仍有效；
- 重新配对会覆盖旧 token（旧 token 立即失效）；
- 共享 `node_token` 继续可用，两条路并存。

---

## 4. WS 帧格式

所有帧是 UTF-8 JSON，一条一行（JSON Lines over WS）。

### node → hub

```json
{"type":"hello","node":{"name":"DESKTOP-QIANYU","node_id":"n_a1b2c3d4e5f6","os":"windows","arch":"amd64",
 "version":"0.1.0","protocol":1,
 "caps":["sys.info","shell.exec","fs.list","fs.read","screen.snapshot","notify"],
 "tags":["生产","华东"]}}
```

**可选扩展字段 `hello.node.tags`**（向后兼容，不改协议版本号）：

- 类型为字符串数组；节点本地 `config.toml` 的 `tags` 随握手一起上报，最多 8 个，
  每个最多 24 个字符。
- 字段可选：旧节点不带该字段（或为空），Hub 必须正常解析并保留该节点已有的
  `NodeRecord.Tags`，不能把标签清空；旧 Hub 忽略未知 JSON 字段，新节点无标签时
  也省略该字段。
- Hub 收到非空 `tags` 后写入 `NodeRecord.Tags`，并追加一条
  `action = "node.tags.updated"` 的审计（`host` 为节点 id，`params_digest` 为
  标签列表）。Hub 节点页通过 `PATCH /nodes/{id}` 手动修改标签的优先级更高：
  节点重连上报不会覆盖 Hub 手动改过的标签。
- 协议版本仍为 `1`；该字段不参与版本协商。

```json
{"type":"exec.data","id":"e_123","stream":"stdout","data":"<base64>"}
{"type":"exec.data","id":"e_123","stream":"stderr","data":"<base64>"}
{"type":"exec.exit","id":"e_123","code":0,"duration_ms":42}
{"type":"pong","ts":1733220000123}
```

### hub → node

```json
{"type":"welcome","node_id":"n_7f3a","approved":true,"hub_version":"0.4.0","node_token":"tln_p_xxx"}
{"type":"pending","message":"等待 Hub 批准"}
{"type":"exec.start","id":"e_123","action":"shell.exec","session":"main",
 "params":{"command":"Get-Date","cwd":"C:\\","timeout_ms":15000}}
{"type":"exec.input","id":"e_123","data":"<base64>"}
{"type":"exec.signal","id":"e_123","signal":"TERM"}
{"type":"ping","ts":1733220000123}
```

### 规则

- `exec.start` 里的 `id` 由 hub 生成，node 原样带回。
- 同一连接可并发多个 exec，按 `id` 区分。
- 心跳：hub 每 10 s 发 `ping`，node 3 s 内回 `pong`；连续 3 次无响应判离线。
- 单帧上限 1 MiB，超过要分片（`exec.data` 自带分片语义，按序拼）。

---

## 5. 能力（capabilities）

node 在 `hello` 帧里声明自己实现了哪些能力；hub 只转发已声明过的动作，
否则回 `CAP_NOT_SUPPORTED`。**能力缺失是正常状态**：Linux 没有
`screen.snapshot`，UI 按上报结果渲染，协议本身不需要改。

### 5.1 已实现（v0.2）

| 名称 | 参数 | executor 写到 stdout 的 JSON |
|---|---|---|
| `sys.info` | — | `{cpu:{cores,model}, mem:{total_bytes,available_bytes,used_bytes,used_percent}, disk:[{name,total_bytes,free_bytes}], …}` |
| `shell.exec` | `command, cwd?, env?, timeout_ms?` | 纯文本输出；流式走 `exec.data` / `exec.exit` |
| `fs.list` | `path` | `{path, entries:[{name,size,dir,mod_time,mode}], truncated}` |
| `fs.read` | `path, offset?, limit?` | `{path,size,offset,data(base64),encoding:"base64",truncated}` |
| `fs.write` | `path, content, encoding?, append?, mkdirs?` | `{path, written, created}` |
| `screen.snapshot` | `format?` (`png` 默认 / `jpeg`), `max_width?` (等比缩放到该宽度，0 或不传 = 原始尺寸), `quality?` (jpeg 质量 1-100，默认 80，仅 jpeg 生效) | `{width,height,format,scaled,data(base64),bytes}`；`width/height` 是实际输出尺寸，`scaled` 表示是否缩放 |

### 5.2 传输上限

这些值必须和 hub 的 `MaxBytesReader`、两端 `SetReadLimit` 对齐。
**超过上限的请求会在到达 executor 之前就被拒**，不要指望别人帮你截断：

| 层 | 上限 | 备注 |
|---|---|---|
| hub `/invoke` 请求体 | 4 MiB | base64 膨胀 4/3 |
| `/invoke/stream` 请求体 | 8 MiB | |
| WS 帧（hub 与 node 两端） | 8 MiB | |
| `fs.read` 单次 | 上限 4 MiB，默认 512 KiB | 大文件按 `offset` 分页 |
| `fs.write` 单次 | 3 MiB | 大文件用 `append:true` 分块 |
| `screen.snapshot` 输出（png/jpeg） | 8 MiB | 超过直接报错 |

### 5.3 错误约定

executor 把 `{"error": "..."}` 写进 **stdout**（不是 stderr），退出码 1。
hub 只回传 exit code，错误正文靠这条 JSON——否则调用方只会看到「失败」两个字。

### 5.4 平台差异

| 能力 | Windows | Linux |
|---|---|---|
| `sys.info` | ✅ | ✅ |
| `shell.exec` | PowerShell `-Command`（前置 UTF-8 输出编码） | `bash -lc`，无 bash 时退 `sh -c` |
| `fs.*` | ✅ | ✅ |
| `screen.snapshot` | ✅ GDI（`CreateDIBSection` + `BitBlt`） | ✅ 纯 Go X11（`jezek/xgb` 直读根窗口像素，不依赖 `import`/`xwd` 之类外部命令） |
| `computer.act` | ✅ `SendInput` | ✅ X11 XTest（同一套 `jezek/xgb`） |
| `browser.cdp` | ✅ | ✅ |
| `process.manage` | ✅ | ✅ |
| `notify` | ✅ 托盘气泡 | ✅ `notify-send` / D-Bus |

### 5.5 PTY 交互式会话

`shell.exec` 支持 `pty: true`：Windows 走 ConPTY（`CreatePseudoConsole`），非 Windows 走 `creack/pty` 或管道近似。

- `params.timeout_ms <= 0` 表示**不设超时**（交互会话），与普通 `shell.exec` 默认 30 s 不同；
- 输出原样流出（保留 ANSI 转义与 `\r\n`），不做行缓冲；
- 不自动回显输入，回显由 PTY 自己完成；
- 输入只能通过 `POST /exec/{id}/input` 送（走 `exec.input` 帧到 node）；
- 会话按 `exec_id` 保留在 hub 内存（沿用 128 条 / 64 MiB LRU），退出后仍可读日志。

### 5.6 后台进程

能力名 `process.manage`（一个能力覆盖四个 action，加入 `hello.caps`）。

```
process.start  {"command","cwd"?,"env"?,"session"?,"name"?}
               → {"process_id":"p_xxx","pid":1234,"started_at":...,"name":"..."}
process.list   {"session"?}
               → {"processes":[{process_id,pid,name,command,started_at,running,exit_code,log_bytes}]}
process.log    {"process_id","session"?,"offset":0,"limit_bytes":65536}
               → {"process_id","chunks":[{seq,stream,data(base64)}],"next_offset","running","exit_code"}
process.kill   {"process_id","session"?,"signal":"TERM"|"KILL"}
               → {"ok":true,"already_exited":false}
```

- **session 隔离**：`session` 为空时按 `default`；`list/log/kill` 只能操作同 session 的进程，跨 session 返回 `process not found`（不泄露存在性）。
- **孤儿兜底**：每个后台进程挂一个独立 Job Object（`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`），node 进程退出（正常或崩溃）内核负责杀干净整棵树。
- **上限**：单 node 同时最多 32 个后台进程，超出 `TOO_MANY_PROCESSES`。
- **日志**：每进程 1 MiB 环形缓冲；进程退出后保留，最多 64 条已退出记录。
- **node 重启**：所有 `process_id` 失效。

### 5.7 computer.act（桌面操作）

能力名 `computer.act`（仅 Windows 声明）。

```
computer.act
  {"action":"click","x":100,"y":200,"button":"left","count":1}
  {"action":"type","text":"hello 世界"}
  {"action":"key","keys":"ctrl+a"}
  {"action":"scroll","x":100,"y":200,"delta":-3}
  {"action":"drag","from_x":10,"from_y":10,"to_x":200,"to_y":200,"duration_ms":300}

  → {"ok":true,"action":"click","screen":{"width":1440,"height":900}}
```

- 坐标是**虚拟桌面绝对坐标**（与 `screen.snapshot` 一致），`scroll` 省略 `x/y` 用当前光标位置；
- `type` 逐字符 `SendInput`，非 ASCII 走 `KEYEVENTF_UNICODE`，中文可直接输入；
- `key` 用 `+` 连接组合键（`ctrl|alt|shift|win` + 键名/单字符）；
- 锁屏或没有输入桌面 → `{"error":"DESKTOP_LOCKED"}`，退出码 1，不做任何注入；
- 非 Windows 不声明该能力。

### 5.8 notify（系统通知）

能力名 `notify`（仅 Windows 声明）。

```
notify
  {"title":"构建完成","body":"talon 0.4.0 已部署","sound":true,"duration":"short"}
→ {"ok":true,"method":"bubble|toast|msg","duration_ms":36}
```

- `title` / `body` 必填，超长自动截断（64 / 256 字符），不报错；
- `sound` 默认 `true`；`duration` 取 `short`（默认）/ `long`；
- 5 秒内必须返回，不等通知消失；
- 通道优先级：WinRT toast → 托盘气泡（`Shell_NotifyIcon`）→ `msg.exe`，实际用了哪条写在 `method` 里；
- 无可用通道 → `{"error":"NOTIFY_UNAVAILABLE"}`，exit 1；非 Windows 返回 `unsupported platform`。

### 5.9 屏幕租约

`screen.snapshot` 与 `computer.act` 共用一把"屏幕锁"，避免两个调用方同时抢鼠标或互相截到对方画面。

```
POST /lease   {"resource":"screen","session":"main","ttl_ms":300000}
  → 201 {"lease_id":"l_xxx","resource":"screen","session":"main","expires_at":...,"ttl_ms":300000}
  被别的 session 持有 → 409 {"error":{"code":"LEASE_HELD","message":"screen is held by session X until ..."}}
  同 session 重复申请 → 同一个 lease_id 并续期（幂等）

DELETE /lease/{id}?session=main   → {"ok":true}   不属于该 session → 404
GET    /lease                    → {"leases":[...]}
```

调用时的规则：

| 情况 | 行为 |
|---|---|
| 带 `lease_id`，有效且属于本 session | 执行，租约继续有效 |
| 带 `lease_id`，过期 / 不属于本 session | 409 `LEASE_INVALID` |
| 不带 `lease_id`，无人持有 | hub 自动建 30 秒一次性租约，执行完立即释放（**行为与加租约前一致**） |
| 不带 `lease_id`，被别的 session 持有 | 409 `LEASE_HELD` |
| 不带 `lease_id`，被本 session 持有 | 执行（同 session 不互斥） |

- `ttl_ms` 默认 300000（5 分钟），范围 5000 ~ 1800000；
- 租约只存在 hub 内存，hub 重启即清空；过期惰性清理；
- 拦截只在 hub 层，node 不感知。

### 5.10 browser.cdp（浏览器调试协议）

连本机**已经开着调试端口**的 Chromium（Edge / Chrome），按 DOM 操作，不走屏幕坐标。
能力名 `browser.cdp`，属全平台基础能力（只依赖网络，不依赖桌面线程）。

七个 `params.op`：`targets` / `navigate` / `snapshot` / `evaluate` / `click` / `type` / `screenshot`。
`params.endpoint` 默认 `http://127.0.0.1:9222`；每次调用新建 WebSocket、用完即关，不保留跨调用状态。

- **`ref` 就是 `backendDOMNodeId`**：`snapshot` 给出，`click`/`type` 消费。页面重载后自然失效——调用方重新 `snapshot` 即可，这正是 OpenClaw「refs stable within a page load」的语义。
- **`click`** 用 `DOM.getBoxModel` 取内容框中心，再派发 `Input.dispatchMouseEvent`（按下 + 抬起）。**不许用 `el.click()`**——那是 `isTrusted:false` 的假事件，密码管理器和部分前端框架直接无视，表现是「脚本说成功了、页面纹丝不动」。
- **`type`** 先 `DOM.focus` 再 `Input.insertText`。**不许用 `el.value = x`**——不触发框架的 input 事件，提交时值会被清空。
- **`evaluate`** 固定带 `awaitPromise` / `userGesture` / `returnByValue`。缺 `awaitPromise` 拿不到 async 结果，缺 `userGesture` 点击类副作用不生效，缺 `returnByValue` 只得到 remote object 引用。
- **`navigate`** 等 `Page.loadEventFired`，超时上限 15 s 时**返回当前 url 而不是报错**——慢站不该把整次调用搞失败。

错误码：`CDP_UNREACHABLE`（端口不通）/ `CDP_NO_TARGET`（没有 page 目标）/ `CDP_ERROR`（CDP 返回 error 或 JS 抛异常）/ `BAD_PARAMS`（未知 op、缺必填、ref 非整数）。
实现细节与真机联调记录见 `BROWSER-CDP.md`。

### 5.11 未实现

暂无。二期清单（配对码、notify、屏幕租约）已全部落地。

---

## 6. 管理 API（127.0.0.1:18790）

```
GET    /health                    → {"ok":true,"version":"0.1.0","protocol":1}
GET    /nodes                     → [{id,name,platform,online,last_seen,caps,disabled_caps,tags,stats}]
GET    /nodes/{id}                → 同上单条 + capabilities 详情
POST   /nodes/{id}/approve        → {"ok":true}
POST   /nodes/{id}/reject         → {"ok":true}
PATCH  /nodes/{id}                → {name?, tags?, disabled_caps?}
DELETE /nodes/{id}                → 删除记录（local 不可删）

POST   /invoke                    → 同步执行
       {"host":"local|n_7f3a","action":"shell.exec",
        "params":{...},"timeout_ms":20000,"session":"main"}
       ← {"exec_id","ok","exit_code","output","duration_ms"}

POST   /invoke/stream             → SSE，事件序列：
       event: start   data: {"exec_id":"e_123"}
       event: data    data: {"stream":"stdout","chunk":"<base64>"}
       event: exit    data: {"code":0,"duration_ms":42}

       CLI 用 `talon exec --stream` 消费：stdout/stderr 原样输出，进程退出码取
       exit.code；`--stream` 与 `--json` 互斥。

POST   /exec/start                → 异步起会话（PTY 交互用）
       {"host":"local|n_7f3a","action":"shell.exec",
        "params":{...,"pty":true},"timeout_ms":0,"session":"main"}
       ← {"exec_id":"e_123"}
       timeout_ms=0 表示不设超时（交互会话）

GET    /exec/{id}/log?offset=0    → {"exec_id":"e_x",
                                     "chunks":[{"seq":1,"stream":"stdout","data":"<base64>"}],
                                     "exited":true,"code":0,"duration_ms":42}
       offset = 起始 seq（含），用于增量拉取；未知 id → 404

POST   /exec/{id}/input           → {"data":"<base64>"} → {"ok":true}
       非 pty 会话 → 409 NOT_PTY；已退出 → 409 EXITED
POST   /exec/{id}/signal          → {"signal":"TERM"|"KILL"} → {"ok":true}

GET    /audit?limit=100&host=&action=  → [{ts,session,host,action,params_digest,duration_ms,exit_code}]

POST   /pair/code                 → {"code":"7F3A-9C2E","expires_at":1733220600}
```

所有 `/nodes`、`/invoke`、`/audit`、`/pair` 都要求 `Bearer <hub_token>`。
`/health` 不要求。

---

## 7. 错误码

| code | 含义 | 何时 |
|---|---|---|
| `NODE_OFFLINE` | 节点不在线 | 连接断了 / 心跳超时 |
| `NODE_PENDING` | 节点未批准 | 出现在待批准列表 |
| `CAP_DISABLED` | 该能力被 Hub 禁用 | `disabled_caps` 命中 |
| `CAP_NOT_SUPPORTED` | 节点没声明这个能力 | 平台不支持 |
| `NOT_ALLOWED` | 节点侧白名单拒绝 | 命令不在白名单 |
| `DENIED` | 本机审批被拒 | 用户点了拒绝 |
| `TIMEOUT` | 执行超时 | 超过 `timeout_ms` |
| `DESKTOP_LOCKED` | 机器锁屏 / 无交互桌面 | `computer.act` / 截图 |
| `LEASE_HELD` | 屏幕被别的会话占用 | `/invoke` 未带 lease_id 且他人持有 |
| `LEASE_INVALID` | 租约不存在 / 已过期 / 不属于该 session | 带 lease_id 调用 |
| `OUTPUT_LIMIT` | 执行输出超过 `max_output_bytes` | `/invoke` 413、`/invoke/stream` event: error |
| `TOO_MANY_CONNECTIONS` | WS 连接数达到 `max_connections` | 新节点握手 503 |
| `STALE_FRAME` | frame_id 过期 | 截图后屏幕变了 |
| `INTERNAL` | 其它错误 | 带 `detail` |

错误统一形状：`{"ok":false,"code":"TIMEOUT","message":"...","detail":{}}`

---

## 8. 数据目录

```
<data-dir>\
├── config.toml        hub：端口/公开地址/token；node：hub 地址/令牌/能力开关
├── data\hub.db        SQLite：nodes, disabled_caps, leases, pairs, audit
└── logs\talon-YYYYMMDD.log
```

- 默认 `<data-dir>` = exe 所在目录。
- **禁止装到 `Program Files`**（无写权限）。

---

## 9. 会话与租约

- `session` 字段由调用方传（Hermes 传会话 key），用于审计与后台进程隔离。
- **后台进程按 session 隔离**：A 起的，B 看不到也杀不掉。
- **屏幕租约**：`screen.snapshot` / `computer.act` 需持 `screen` 租约，
  完整接口与判定规则见 §5.9（`POST/DELETE/GET /lease`，默认 5 分钟，
  被占用返回 409 `LEASE_HELD` 并带持有者与到期时间）。

---

## 10. 平台

| 平台 | 状态 |
|---|---|
| windows | 一期内核 |
| linux | 二期（systemd + X11/Wayland） |
| android | 三期 |
| harmony | 四期 |

能力按平台过滤：`caps` 由 node 自己上报，hub 不做平台推断。

---

## 11. 版本协商

- `hello.protocol` 与 hub 的协议版本不一致 → hub 回 `{"type":"error","code":"PROTOCOL_MISMATCH"}` 并断开。
- 只做严格相等，不做兼容区间（自己两端，好控）。

---

## 12. 节点身份

`node_id` 是节点的**持久身份**，由 node 自己生成并保存在自己的 `config.toml` 里。

- **生成**：首次启动且配置里没有 `node_id` 时，生成 `n_` + 12 位小写 hex（6 字节 crypto 随机），写回 `config.toml`
- **携带**：`hello.node.node_id`（可选字段；老节点不带，hub 必须兼容）
- **hub 侧优先级**：`hello.node.node_id` > `stableNodeID(name)`（`n_` + `sha256(name)[:6]`）
- **迁移**：若带了 `node_id`、且与 `stableNodeID(name)` 不同、且 hub 里存在派生 id 的旧记录，
  则把旧记录的审批状态、标签、禁用能力、`node_tokens[old]` 迁到新 id，删除旧记录，
  并写一条审计（`migrated <old> -> <new>`）。迁移只在首次发生，幂等。
- **同名不同机**：两台机器主机名相同但 `node_id` 不同 → 两条独立记录，互不覆盖。
  例外见 §12.1：旧记录已离线且平台相同时，注册的新节点会替换掉这条残影。
- **令牌不受影响**：`tln_p_` 令牌校验是「遍历所有令牌哈希比对」，迁移只需改 `node_tokens` 的 key，
  节点手里的令牌继续有效。

### 12.1 同名同平台离线旧记录自动替换

节点重装时如果删掉了 `config.toml`，`node_id` 会重新随机生成；hub 不再认识「这是同一台机器」。
为避免旧记录永久残留，hub 在 `/hub` 握手收到 `hello` 后、登记新记录前执行一次清理：

- **匹配条件**：`name` 去掉首尾空白后完全相同、`platform` 相同（忽略大小写和首尾空白），
  且旧记录 `online == false`。多个残留记录会全部删除。
- **不碰的对象**：在线同名记录（可能是另一台同名机器，或新旧进程同时在跑）、
  不同平台的同名记录、`builtin == true` 的记录（含 `local`）。
- **审计**：每条删除前先写 `action = "node.replaced"` 的审计记录。审计 `host` 是新节点 id，
  `params_digest` 包含 `old_id`、`new_id`、`name`、`platform`、`last_seen`，便于追溯。
- **令牌撤销**：旧记录的专用 `tln_p_` 令牌哈希一并删除；该身份不能再凭旧令牌重连。
- **审批不继承**：新记录仍按正常注册流程进入 `pending`（配对码连接的按配对流程直接批准）。
- **失败隔离**：清理是 best-effort，失败只写 hub 日志，不影响本次节点注册。
- 清理与派生 id 迁移（见上文）在同一次注册流程内完成；迁移后的记录就是当前记录，不会被当成残留。

### hub 与 node 不能同机

hub 自带 `local` 节点（同一份 executor，跑在 hub 所在机器），本机再跑一个 `talon node` 纯属冗余，
还会在列表里多出一条同名不同 id 的记录。

- node 启动时若 `--hub` 指向回环地址（`127.0.0.1` / `localhost` / `[::1]`），**拒绝启动**：
  退出码 2，stderr 打印「hub 自带 local 节点，本机不需要再跑 node；测试请加 --allow-local-hub」
- `--allow-local-hub` 显式放行（验收脚本必须加这个参数）
- 判断只看 hub 地址的字面主机部分，不做 DNS 解析