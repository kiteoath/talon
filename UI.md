# Talon 桌面设置窗口（v0.3.0）实现说明

## 1. 结论

已经完成：

- Wails v2 的独立设置进程 `talon-ui.exe`；
- `talon.exe ui` 入口（启动 UI 后立即退出，让一键更新可以替换 `talon.exe`）；
- 六个设置页：概览 / 连接 / 能力 / 启动 / 更新 / 日志；
- 命名互斥体单实例 + 命名事件前台激活；
- 配置、hub 状态、自启、启动最小化、更新检查/一键更新、日志读取；
- Inno Setup 安装脚本和更新版本清单。

构建链和 CLI 验收通过：

- `wails build -clean` 成功，产物 `cmd/talon-ui/build/bin/talon-ui.exe`；
- `go build -o talon.exe ./cmd/talon` 成功；
- `python verify.py` **21/21 ALL PASS**（本会话因 Python `mkdtemp` 的 DACL 问题，用 `PYTHONPATH` 注入了一个只改临时目录创建的 `sitecustomize.py`；`verify.py` 本身和断言未改）；
- `go test ./...` 全部通过。

**但本会话无法完成 GUI 运行时验收。** Windows agent 沙箱把进程限制在 Low integrity，并禁止 Chromium/WebView2 需要的命名管道，WebView2 `CreateCoreWebView2Controller` 返回 `8000ffff`。最小 Wails 示例（`wails init` 的 vanilla 模板）在同一环境复现同样错误，因此不是 Talon 代码或前端的问题。完整证据、微软 issue 和复现步骤见 [`BLOCKED.md`](BLOCKED.md)。没有用浏览器页面冒充 Wails 窗口，也没有伪造截图。

## 2. 进程与窗口模型

```
talon.exe ui --data-dir <dir>
  └─ 查找并启动 talon-ui.exe --data-dir <dir> --node-exe <talon.exe>
       └─ Wails 进程；窗口 900×640；关闭窗口 → 进程退出
```

- `talon.exe ui` **不等待** UI，`cmd.Process.Release()` 后立即返回。这样一键更新替换 `talon.exe` 时，启动器不会占用镜像文件。
- `talon-ui.exe` 是独立构建目标，不链接 `talon node` 的常驻循环。
- 单实例：按 data-dir 生成命名互斥体 `Local\Talon.UI.Mutex.<hash>`；第二个进程打开命名事件 `Local\Talon.UI.Activate.<hash>`，让第一个窗口 `WindowUnminimise` / `WindowShow` / `SetForegroundWindow`，然后自己退出。没有 TCP 端口。
- `OnBeforeClose` 返回 `false`，Wails 正常关闭并退出进程。
- `--node-exe` 由启动器传入，保证开发目录（UI 在 `build/bin`）和安装目录（两个 exe 同目录）都能找到真正的 `talon.exe`。

## 3. 六个页面

| 页面 | 数据来源 | 行为 |
|---|---|---|
| 概览 | `config.toml` + `http://127.0.0.1:18790/health` + `/nodes` | 连接状态（在线/离线/待批准/未配置/未知）、Hub 地址、节点名、节点 ID、版本、最近心跳或最近连接、Hub 版本、数据目录。5 秒自动刷新。 |
| 连接 | `config.Load` / `SaveNode` | Hub 地址、令牌（`type=password`，点「显示」才明文）、节点名。测试连接做真实 WebSocket 握手；保存后提示重启节点。 |
| 能力 | `executor.Caps()` | 只读列表，每项一句话说明；平台标签。不在 UI 里开关能力。 |
| 启动 | HKCU Run + `config.toml` | 开机自启开关；启动后最小化（写 `start_minimized`，节点启动时最小化自己的控制台）。显示注册表路径、当前命令、期望命令。 |
| 更新 | `https://dashboard.kites.zone/talon-bin/` | 检查更新只读 `version.json` / `version.txt`，没有清单时只确认安装包存在，不猜版本。一键更新先由前端确认框确认，再走下载 → 停节点 → 换 exe → 重启计划任务/节点。 |
| 日志 | `<data-dir>/logs/` 最新 `.log` | 最后 200 行，UTF-8 修复，512 KiB 尾部读取；「打开所在文件夹」。5 秒自动刷新。 |

令牌：后端不写日志；Wails 生产构建不启用 devtools；前端没有复制令牌按钮，只有显示/隐藏。`SaveConnection`/`TestConnection` 的错误信息不包含令牌。

## 4. 后端要点

### 4.1 配置

- 复用 `internal/config.Load` 和 `SaveNode`。
- `SaveNode` 现在保留同目录 `config.toml` 里已有的 `node_token`（hub 与 node 共用一个数据目录时不破坏 hub）。
- 新增 `start_minimized` 键：`talon node` 读取后把控制台最小化；HKCU Run 的命令内容仍严格是
  `"<exe>" node --data-dir "<dir>"`。
- 保存连接时保留已有的 `start_minimized`，不会因为改 Hub 地址把它清掉。

### 4.2 概览状态

1. 先请求 `/health`（不需要令牌）。失败 → 离线（Hub 未运行）。
2. 管理 API 令牌优先取 `node_token`，否则取 `token`。`/nodes` 返回 401/403 → 状态未知。
3. 在节点表里按节点 ID（从最近日志的 `connected as n_…` 解析）或名称匹配：
   - `status=pending` → 待批准；
   - `online=true` → 在线；
   - `online=false` → 离线。
4. Hub 不可达时用日志里的 `connected as …` 作为节点 ID 和最近连接时间的兜底。

### 4.3 测试连接

只做 WebSocket 握手，不发送 `hello`。发送 hello 会让 hub 把测试当成一台同名节点，短暂踢掉正在运行的节点，因此刻意不做。

### 4.4 自启

- 路径：`HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
- 值名：`TalonNode`
- 内容：`"<talon.exe>" node --data-dir "<data-dir>"`
- 关闭时删除该值；不需要管理员。
- `open_windows.go` 用 `explorer.exe` 打开日志位置；不拼接 shell 命令。

### 4.5 更新

检查更新：

```
GET <base>/version.json   {"version":"0.3.0","notes":"...","published_at":"...","url":"..."}
GET <base>/version.txt    v0.3.0
否则 HEAD <base>/talon-win-amd64.exe
```

没有清单时返回明确的“无法比对版本号”，不把文件时间或 ETag 当版本。

一键更新 `ApplyUpdate(confirm=true)`：

1. 重新检查版本，只有 `available` 才继续；
2. 下载到 `<talon.exe>.new`，校验 `MZ`、大小 ≥ 1 MB；
3. PowerShell 只停止 **当前 exe 路径** 的 `talon.exe` 进程，不按进程名杀（避免连带停掉同目录 hub）；
4. `exe → exe.old`，`exe.new → exe`；失败时恢复旧文件；
5. 有 `TalonNode` 计划任务就 `schtasks /Run`，否则以 `DETACHED_PROCESS` 启动 `talon.exe node --data-dir <dir>`；
6. 返回更新结果。UI 在调用前必须弹确认框；后端也要求 `confirm=true`。

### 4.6 日志

- 选 `<data-dir>/logs` 下修改时间最新的 `.log`。
- 最多从文件尾读 512 KiB，按行切分，取最后 200 行；从中间截断时丢弃半行，并用 `strings.ToValidUTF8` 修复。
- 没有日志时显示原因，不显示空白页。

### 4.7 单实例测试

`cmd/talon-ui/instance_windows_test.go` 覆盖：

- 同 data-dir 的第二个实例检测为 `already=true`；
- 不同 data-dir 是独立实例；
- 第二个实例触发命名事件，第一个实例的等待协程被唤醒。

## 5. 构建

本会话使用的版本：Go 1.27.4、Wails v2.17.1、WebView2 Runtime 158.0.4370.45。

标准构建：

```powershell
cd C:\Projects\talon
go install github.com/wailsapp/wails/v2/cmd/wails@latest

cd cmd\talon-ui
wails build -clean
cd ..\..

go build -o talon.exe ./cmd/talon
```

产物：

- `C:\Projects\talon\talon.exe`
- `C:\Projects\talon\cmd\talon-ui\build\bin\talon-ui.exe`

Wails 前端是纯静态 HTML/CSS/JS，`wails.json` 里 `frontend:install` / `frontend:build` 为空，不需要 Node 构建步骤。

本沙箱的 Go module cache 在用户目录之外不可写，因此安装/构建时用了工作区内的缓存（仅本环境）：

```powershell
$env:GOPATH="$PWD\.gopath"
$env:GOMODCACHE="$PWD\.gopath\pkg\mod"
$env:GOCACHE="$PWD\.gocache"
go install github.com/wailsapp/wails/v2/cmd/wails@latest
```

`wails.exe` 被安装到 `$PWD\.bin\wails.exe`，构建时用绝对路径调用。普通桌面环境按标准命令即可。

## 6. 改动 / 新增文件

### 新增

| 文件 | 作用 |
|---|---|
| `cmd/talon-ui/main.go` | Wails 入口、900×640 窗口、绑定 `main.App`、关闭即退出 |
| `cmd/talon-ui/instance_windows.go` | 命名互斥体 / 命名事件 / 前台激活 |
| `cmd/talon-ui/instance_other.go` | 非 Windows 桩 |
| `cmd/talon-ui/instance_windows_test.go` | 单实例与激活事件测试 |
| `cmd/talon-ui/wails.json` | Wails v2 项目配置，产品版本 0.3.0 |
| `cmd/talon-ui/frontend/dist/index.html` | 六页静态页面 |
| `cmd/talon-ui/frontend/dist/style.css` | 深色主题，对照 prototype-v5 |
| `cmd/talon-ui/frontend/dist/app.js` | Wails 绑定调用、页面切换、轮询、确认框 |
| `cmd/talon-ui/build/appicon.png` | Talon 图标（金底 T） |
| `cmd/talon-ui/build/bin/talon-ui.exe` | 构建产物 |
| `cmd/talon/ui.go` | `talon ui`：定位并 detached 启动 `talon-ui.exe` |
| `cmd/talon/ui_spawn_windows.go` / `_other.go` | 启动时的平台属性 |
| `cmd/talon/restart.go` | `talon restart`：安装脚本的「重启节点」 |
| `cmd/talon/restart_windows.go` / `_other.go` | 只停本安装的 node，再启动 |
| `internal/ui/app.go` | 概览、连接、能力、启动、日志后端 |
| `internal/ui/update.go` | 版本清单、比较、下载、替换、重启 |
| `internal/ui/autostart_windows.go` | HKCU Run 读写 |
| `internal/ui/autostart_other.go` | 非 Windows 桩 |
| `internal/ui/open_windows.go` / `_other.go` | 打开日志/数据目录 |
| `internal/ui/proc_windows.go` / `_other.go` | 更新时只停本路径的 node |
| `internal/ui/app_test.go` | 概览、保存、握手、更新、日志等单元测试 |
| `internal/ui/autostart_windows_test.go` | 自启 / 启动最小化测试（沙箱写注册表会 skip） |
| `internal/ui/live_test.go` | 可选的真实 hub / 真实 config / 真实日志测试 |
| `internal/config/config_test.go` | `start_minimized` 和 `node_token` 保留测试 |
| `deploy/install-windows.iss` | Inno Setup 安装脚本，`C:\Programs\talon` |
| `deploy/talon-version.json` | 发布目录应提供的版本清单 |
| `docs/ui/wails-error.txt` | WebView2 失败证据 |
| `docs/ui/integrity-level.txt` | Low integrity 证据 |
| `UI.md` / `BLOCKED.md` | 本说明与阻塞报告 |

### 修改

| 文件 | 改动 |
|---|---|
| `cmd/talon/main.go` | 增加 `ui` / `restart` 分派和 usage；node 保留 `start_minimized` 并最小化控制台 |
| `cmd/talon/console_windows.go` | 新增 `minimizeConsole()` |
| `cmd/talon/console_other.go` | 桩函数 |
| `internal/config/config.go` | `Values.StartMinimized`；解析/写入 `start_minimized`；`SaveNode` 保留 `node_token` |
| `internal/protocol/protocol.go` | 版本 0.2.1 → 0.3.0（协议号不变） |
| `go.mod` / `go.sum` | 增加 Wails v2.17.1、`golang.org/x/sys` |
| `talon.exe` | 重新构建的 CLI |

`verify.py`、`PROTOCOL.md`、`internal/protocol` 的帧格式均未修改；`internal/protocol` 只改了版本字符串。

## 7. 验收实测结果（交互式桌面，2026-12-04 重启后）

环境：Windows Server 2022，交互式桌面会话，WebView2 Runtime 158.0.4370.45。重启前 WebView2 反复 `WebView2Process failed with kind 1/4/6`（官方空白 Wails 模板同样崩溃），重启后恢复正常。

| # | 验收项 | 结果 | 证据 |
|---|---|---|---|
| 1 | 窗口打开、页面可切 | **PASS** | hub 窗口「Talon Hub」五页、node 窗口「Talon 节点」六页均可切换 |
| 2 | 关窗后无残留进程 | **PASS** | `CloseMainWindow()` 后 `Get-Process talon-ui` 为空 |
| 3 | 再开一次不冲突 | **PASS** | 启动第二个 hub 实例，第二个进程自行退出，只剩原窗口（pid 8240） |
| 4 | 批准 / 拒绝 / 移除 | **PASS** | UI 点「批准」→ `ui-test-node` 变 `approved`；点「拒绝」→ `rejected`；点「移除」→ 二次确认后记录消失 |
| 5 | 「启动 Hub」按钮 | **PASS** | hub 停掉后点按钮：进程创建（parent = UI pid）、`/health` 200、UI 徽章变「Hub 运行中」（运行时长 6 秒） |
| 6 | 概览与 `/nodes` 一致 | **PASS** | 节点数 3 / 在线数 / Hub 版本 / 运行时长与接口一致 |
| 7 | 日志页显示真实日志 | **PASS** | 内容与 `<data-dir>\logs\talon-YYYYMMDD.log` 一致 |
| 8 | 开关 UI 不影响 node | **PASS** | 关窗后 node 进程 PID 不变，`/nodes` 仍 online |
| 9 | CLI 构建 + verify | **PASS** | `verify.py` 21/21；`go test ./...` 全绿（0.4.0 源码） |

未手点验证：连接页表单保存、自启开关写 `HKCU\...\Run`。

### 部署注意：exe 所在目录影响写的权限

本机存在一条与 Talon 无关的目录策略：**放在 `C:\Projects` 下的 exe 无法写入 `C:\Programs\talon`**（`talon doctor` 探针返回 `Access is denied`；同一个文件复制到 `C:\Programs` 或用户目录后一切正常）。

后果：从开发树直接运行 `talon-ui.exe` 时，它拉起的 `talon.exe hub` 会以 exit 1 静默退出，「启动 Hub」表现为失败。按安装布局把 `talon-ui.exe` 放到 `{app}` 与 `talon.exe` 同目录即正常，安装包本来就是这种布局。

## 8. 截图

- [`docs/ui/hub-overview-20261204.png`](docs/ui/hub-overview-20261204.png) — hub 概览（3 节点 / 在线 2）
- [`docs/ui/hub-nodes-approve-20261204.png`](docs/ui/hub-nodes-approve-20261204.png) — 节点页，`ui-test-node` 批准后
- [`docs/ui/hub-down-20261204.png`](docs/ui/hub-down-20261204.png) — hub 停止时「未运行」+「启动 Hub」
- [`docs/ui/hub-started-by-button-20261204.png`](docs/ui/hub-started-by-button-20261204.png) — 点按钮后「Hub 运行中」

历史失败证据（Low integrity 沙箱时期）保留在 [`docs/ui/wails-error.txt`](docs/ui/wails-error.txt)、[`docs/ui/integrity-level.txt`](docs/ui/integrity-level.txt) 和 [`BLOCKED.md`](BLOCKED.md)。

## 9. 尚未覆盖

1. 连接页改 Hub 地址并保存 → `config.toml`（后端已有 `TestLiveSaveConnection`，UI 未手点）；
2. 启动页自启开关 → `HKCU\Software\Microsoft\Windows\CurrentVersion\Run\TalonNode`；
3. node 窗口六页的逐页截图（hub 窗口已全部截图）。