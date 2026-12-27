# Talon

跨机器的执行层。`hub` 跑在服务器上管连接，`node` 跑在目标机器上执行命令 ——
一个 Go 单二进制，一套 WebSocket 协议，Windows 一期内核已完整落地。

```
┌─────────────┐   HTTP/SSE    ┌──────────────┐    WebSocket     ┌──────────────┐
│  Hermes 插件 │ ────────────▶ │     hub      │ ───────────────▶ │     node     │
│  curl / UI  │   Bearer      │  :18790      │  hello/exec/...  │  PC / 云主机  │
└─────────────┘               └──────────────┘                  └──────────────┘
```

## 能力

| 能力 | 说明 |
|---|---|
| `sys.info` | CPU / 内存 / 磁盘 |
| `shell.exec` | 同步或流式（SSE）执行命令 |
| `fs.list` / `fs.read` / `fs.write` | 远端文件读写，支持分页与追加 |
| `process.manage` | 后台进程托管：start / list / log / kill，按 session 隔离 |
| `pty` | 交互式会话（Windows 用 ConPTY） |
| `screen.snapshot` | 截图，png/jpeg，可缩放 |
| `computer.act` | 鼠标键盘注入（click / type / key / scroll / drag） |
| `notify` | 目标机弹系统通知 |
| `pair` | 一次性配对码换发节点专属令牌 |

屏幕类能力受 **租约** 保护（§5.9）：同一时刻只允许一个 session 操作屏幕，
不带 `lease_id` 的单次调用自动获得 30 秒一次性租约，行为与未加租约前一致。

## 快速开始

```bash
# 编译
go build -o talon.exe ./cmd/talon

# hub（管理 API 只在回环）
talon.exe hub --port 18790 --data-dir C:\Programs\talon

# node（首次可用配对码）
talon.exe node --hub ws://127.0.0.1:18790/hub --token <token> --data-dir <dir> --name PC-01

# 安装/升级只走安装包（不再用 curl | bash / irm | iex）
#   Windows: 解压 talon-<ver>-windows-amd64.zip 后执行 install-windows.ps1
#   Linux:   解压 talon-<ver>-linux-<arch>.tar.gz 后执行 ./install-linux.sh --pair CODE
#   节点自升级：talon update --check / talon update
#   更新源默认 GitHub；设置页或 config.toml 的 update_mirror 可切到 AtomGit（国内更快）
```

## 版本

```bash
talon.exe --version
talon.exe -v
talon.exe version
# Talon 0.5.0 (protocol 1)
```

三种形式等价：只把版本横幅写到 stdout，stderr 为空，退出码 0。脚本里可以直接
`ver=$(talon.exe --version)`，不会混入 `unknown command` 噪音。未知命令仍然走
原来的报错分支（stderr + 退出码 2）。

管理 API 全在 `127.0.0.1:18790`，只认 `Authorization: Bearer <node_token>`：

```bash
curl -H "Authorization: Bearer $TOK" http://127.0.0.1:18790/nodes
curl -H "Authorization: Bearer $TOK" -X POST http://127.0.0.1:18790/invoke \
  -d '{"host":"local","action":"shell.exec","params":{"command":"echo hi"}}'
```

`talon exec` 是同一接口的 CLI。默认同步执行；加 `--stream` 时直接消费
`POST /invoke/stream`，远端 stdout/stderr 边收边写到本机同名流，不加前缀，
可以直接接管道；进程退出码取远端 `exit` 事件的 `code`（`--json` 与
`--stream` 互斥）。

```bash
talon.exe exec --hub http://127.0.0.1:18790 --stream --command "ping -n 5 127.0.0.1"
```

Windows 下 `talon node` / `talon hub` 会常驻托盘。hub 的「打开 Dashboard」只在
`config.toml` 显式配置了 `dashboard_url = "https://..."` 时出现；没有配置就不显示，
不会猜地址。

## 设置窗口：服务启停与日志

`talon ui` 拉起的是独立的 `talon-ui.exe`，所以重启/停止 node 不会带走设置窗口。

**启动页 → 服务状态**

- 状态来自 `<data-dir>/talon-node.pid`（存在且 PID 仍存活时优先），否则按
  `talon node --data-dir <data-dir>` 的命令行匹配。两条路都拿不到时显示
  `unknown` 并写明原因，不会猜成 running/stopped。
- `重启服务` 复用 CLI：以脱离进程树的方式执行
  `<talon.exe> restart --data-dir <dir>`（Windows 使用
  `CREATE_BREAKAWAY_FROM_JOB + DETACHED_PROCESS`，Linux 使用 `setsid`），
  前端随后轮询状态 30 秒。
- `停止服务` 只结束匹配到的 node 进程；**不删除开机自启项、不修改
  config.toml**。停止后 Hub 会显示该节点离线，重启后自动恢复。
- `talon restart` 当前只在 Windows 实现；Linux 上点重启会在 30 秒轮询后报错，
  不会假装成功。停止在 Windows/Linux 都可用。

**关于页 → 日志**

- `导出`：把 `<data-dir>/logs/` 下最新的日志复制到
  `<data-dir>/exports/talon-logs-YYYYMMDD-HHMMSS.log`，不弹系统文件选择框；
  页面显示绝对路径，并可打开 exports 目录。
- `清空`：先把原内容备份到
  `<data-dir>/exports/talon-logs-cleared-YYYYMMDD-HHMMSS.log`，再原地截断
  当前日志文件。**文件本身不会删除**，避免正在写日志的进程报错。

**连接页 → 节点标签**

- 节点本地标签写在 `config.toml` 的 `tags = ["生产", "华东"]`，最多 **8 个**、
  每个最多 **24 个字符**；超过限制时保存会被拒绝并返回具体原因，重复标签自动去重，
  空标签忽略。
- 标签在节点下一次握手（`hello.node.tags`）时上报；Hub 收到后写入
  `NodeRecord.Tags` 并记一条 `node.tags.updated` 审计。旧节点不带 `tags` 字段，
  Hub 不会清空已有标签。
- Hub 节点页的「标签」按钮仍可修改标签（`PATCH /nodes/{id}`），**Hub 侧手动修改
  的优先级更高**：节点重连上报本地标签不会覆盖 Hub 手动改过的标签。
- 前端标签区块支持点 × 删除、回车/逗号确认、粘贴逗号/换行分隔的列表；
  改动即时写入 `config.toml`。最近用过的标签只保存在前端 `uni.getStorageSync`
  本地历史里，不落后端。

**连接页 → 连接选项（代理 / TLS / 自动重连）**

`config.toml` 节点侧新增四个键：

```toml
# 空 = 直连；"system" = 读取 HTTPS_PROXY / HTTP_PROXY；
# 或自定义 http://... / socks5://...
hub_proxy = ""

# strict（默认，系统根证书并验证主机名）/ insecure（允许自签）/ pin（固定指纹）
tls_mode = "strict"
# tls_mode = "pin" 时必填，格式 sha256:AB:CD:...
tls_pin = ""

# 断线自动重连，默认 true；false 时首次连接失败即退出
auto_reconnect = true
```

- 代理支持 `http://` 和 `socks5://`（SOCKS5 走 `golang.org/x/net/proxy`）。
  「系统代理」只读环境变量 `HTTPS_PROXY` / `HTTP_PROXY`，与浏览器下载用的
  `browser_proxy` 是两个独立配置项，语义不同。
- `tls_mode = "pin"` 且 `tls_pin` 为空或格式错误时，节点启动/连接直接报错，
  不会静默降级成 `strict` 或 `insecure`；指纹比较对大小写与冒号不敏感。
- 自动重连开启（默认）时，断线后按 5 秒 → 10 秒 → 20 秒 → 40 秒 → 60 秒退避，
  上限 60 秒；关闭时首次连接失败就返回错误退出。
- 前端改动即时写入 `config.toml`，提示「下次连接生效」；节点当前在线时提供
  「立即重连」按钮（复用 `talon restart`）。`tls_pin` 与代理凭据不会写进日志。

**连接页 / Hub 配置页的未保存编辑**

- 未保存的表单改动只存在内存中的 `draftCache`，切换页签不会丢失；目标页顶部
  显示「有未保存的改动 [保存] [放弃]」。
- 保存成功后清空该页草稿；放弃会清除草稿并重新从后端读取。
- 关闭窗口时，如果仍有草稿，Wails 会弹出「有未保存的改动，确定关闭？」。
- 草稿不落盘：重开窗口后不会出现上次遗留的脏数据。

**启动页 → 启动策略**

`config.toml` 启动策略：

```toml
crash_restart = false         # 进程异常退出（非 0）后自动重启；正常退出（0）不重启
start_minimized = true        # 启动后只留托盘，不弹出设置窗口（唯一配置键）
idle_pause_minutes = 0        # 空闲多少分钟暂停接受新调用，0/负数 = 不暂停
startup_delay_seconds = 0     # 开机后延迟多少秒启动，范围 0-300
```

- 「启动后只留托盘」复用已有的 `start_minimized`，**没有** `minimize_to_tray` 配置键。
- `crash_restart` 不是 `restart=always`：只区分退出码，非 0 重启、0 不重启。
  - Linux 的 systemd 单元写 `Restart=on-failure`（关闭时 `Restart=no`）；
    XDG/cron/profile 等没有监管者的自启机制无法区分退出码，UI 会明确显示
    「当前平台：不支持（原因）」，不会假装支持。
  - Windows 自启在开启该选项时由 `Run\TalonNode` 启动守护脚本
    `<data-dir>/talon-node-supervisor.ps1`：节点退出码非 0 时 5 秒后重启，
    退出码 0 时停止；关闭该选项时恢复直接启动节点。
- `idle_pause_minutes` 超时后，非 `sys.info` 调用会返回
  `idle paused, wake by any sys.info call`；`sys.info` 始终可用并刷新最后调用
  时间，从而唤醒节点。
- `startup_delay_seconds` 校验 `0-300`，越界保存会被拒绝且不修改配置文件。
  Windows 自启命令追加 `--delay N`；Linux systemd 单元使用
  `ExecStartPre=/bin/sleep N`，其它 Linux 自启机制追加 `--delay N`。
  `talon node --delay N` 在启动连接前等待，可被信号取消。
- 启动页每一项改动即时写入 `config.toml`，并提示「下次启动生效」。

**插件页 → 更新 / 关于页 → 更新**

更新选项：

```toml
auto_check_update = true      # 节点启动 30 秒后异步检查一次更新
update_channel = "stable"     # stable | beta
```

- `auto_check_update = true` 时，节点启动 30 秒后异步检查一次更新，不阻塞
  连接、不自动安装；发现新版本只写日志并在托盘 tooltip/状态行提示。
- `update_channel = "stable"` 读取 `version.json`；
  `update_channel = "beta"` 读取 `version-beta.json`。发布源没有测试版清单时
  会明确提示「当前发布源没有测试版清单」，**不会**静默回退到 `stable`。
- `update_mirror`（`github` / `atomgit`）与渠道正交：渠道决定读哪个清单，
  镜像决定从哪个站点读；CLI `talon update --check` 和节点自动检查都遵守两者。
- 「插件」页顶部集中了「更新」卡片：当前版本、更新源（GitHub / AtomGit）、
  更新渠道（稳定版 / 测试版）、自动检查开关、检查更新 / 执行更新与最近一次
  检查结果。关于页保留检查更新 / 执行更新快捷操作，并注明
  「更新源与渠道在「插件」页设置」。

## 未配置时的行为

`talon node` 不再因为缺少 `hub` / `token` 直接退出，而是进入**待配置**状态：

- 进程保持常驻，托盘图标与菜单仍然可用；状态文案是「未配置 Hub」，
  菜单项是「打开节点设置」（启动 `talon-ui.exe --role node --data-dir <dir>`）
  与「退出」。
- 日志只写一次：
  `talon node: 尚未配置 Hub 地址与令牌，请在设置界面填入（托盘图标 → 打开节点设置）`。
- 节点每 2 秒 stat 一次 `<data-dir>/config.toml`；mtime 或 size 变化才重新读取。
  一旦 `hub` 与 `token`（或 `--pair`）齐备，就自动开始连接，**不需要重启进程**。
  设置窗口「连接」页保存后写的就是同一个文件，因此保存即生效。
- 已连接后如果 `hub` / `token` 又被修改，当前版本不会热重连，而是在日志里提示
  重启节点后生效。
- 待配置态下填入的令牌如果被 Hub 拒绝（401/403），进程**不退出**：托盘转为
  「令牌被拒」，在设置里再次修改连接参数后自动重试。
- `--pair` 的流程不变：命令行给了配对码就走原有的配对握手，配对成功后写回
  `config.toml` 再连接。
- 同机闸仍按 `PROTOCOL.md` §12 生效：`--hub` 指向回环地址（无
  `--allow-local-hub`），或启动时 `config.toml` 已经是完整的回环配置，仍会拒绝
  启动。待配置态下由设置界面新写入的回环地址会被采纳并尝试连接（日志会提示
  hub 自带 local 节点，通常不必再跑 node），避免保存后仍无路可走。
- `talon doctor` 在未配置时不再报错，而是打印托盘入口与 `config.toml` 的绝对路径。
- 无桌面/CI 环境设置 `TALON_NO_TRAY=1`，节点逻辑照常运行但不创建托盘图标。

## 目录结构

```
cmd/talon/          CLI：hub / node / pair / browser / doctor / ui / restart / update / version
cmd/talon-ui/       node 本机 UI（Wails + WebView2，六页）
internal/hub/       管理 API、节点表、租约、配对码、审计
internal/node/      WS 客户端、心跳、执行分发
internal/executor/  各能力的平台实现（*_windows.go / *_other.go），含脱离进程树通道
internal/protocol/  帧格式、读写超时
internal/tray/      托盘状态机；Windows systray + Linux SNI/XEmbed 实现
internal/ui/        UI 的后端绑定
ui/                 uni-app x 前端（HBuilderX 编译到 cmd/talon-ui/frontend/dist）
plugins/            各 agent 的 Talon 插件：plugins/hermes/（Hermes）、plugins/dsh/（DeepSeek Harness）；见 plugins/README.md
scripts/verify/     验收脚本（verify-*.py、run-all-verify.py）
deploy/             安装包 / 服务单元 / 打包脚本
```

## 验收

每个能力都有独立的验收脚本，全部自起临时实例、跑完清理、不碰生产端口：

```bash
python scripts/verify/verify.py            # 21 项：核心 + 安全 + 弱网
python scripts/verify/verify-pty.py        # 13 项：交互式会话
python scripts/verify/verify-proc.py       # 14 项：后台进程
python scripts/verify/verify-computer.py   # 12 项：桌面操作
python scripts/verify/verify-pair.py       # 11 项：配对码
python scripts/verify/verify-notify.py     #  9 项：通知
python scripts/verify/verify-lease.py      # 14 项：屏幕租约
python scripts/verify/verify-limit.py      # 输出与连接上限
```

`go test ./...` 覆盖协议、配置、租约、配对、执行器边界。

## 文档

| 文件 | 内容 |
|---|---|
| `PROTOCOL.md` | **契约**。字段、路径、错误码以它为准 |
| `INSTALL.md` | 安装包安装 / 升级（Windows + Linux），不再用在线一键脚本 |
| `UPDATE.md` | `talon update`：检查、校验、替换、重启、回滚与脱离子进程 |
| `DEPLOY.md` | 部署布局、计划任务、自启与自愈、安装包构建 |
| `AUDIT.md` / `AUDIT-WEAKNET.md` | 安全审计与弱网审计结论 |
| `PTY.md` `PROC.md` `COMPUTER.md` `NOTIFY.md` `PAIR.md` `LEASE.md` `LIMIT.md` `UI.md` | 各能力的实现要点 |
| `LINUX.md` | Linux 节点：X11/D-Bus 实现、中文输入的两个坑、已知限制 |
| `TASK*.md` | 每个里程碑的任务契约 |

## 平台

| 平台 | 状态 |
|---|---|
| Windows | 一期已完整（9 项能力） |
| Linux | **已完成（9 项能力齐平 Windows）**：X11 截图、XTest 输入（含中文）、D-Bus 通知、真 PTY。仅 X11，Wayland 不声明 GUI 能力。详见 `LINUX.md` |
| Android | 三期 |
| HarmonyOS | 四期 |

## 约定

- 依赖只有 `gorilla/websocket`、`golang.org/x/sys`、`golang.org/x/net/proxy`（节点
  SOCKS5 代理）、`github.com/energye/systray`（Windows 托盘；Linux 不编译该实现），
  UI 另加 Wails。
- 不引入 cgo。
- 二进制必须能交叉编译到 Linux（`GOOS=linux GOARCH=amd64 go build ./...`）。
- 数据目录默认是 exe 所在目录；**禁止装到 `Program Files`**（无写权限）。
