# `cmd/talon-ui` Wails 壳（阶段 1）

> 状态：**构建已验 / GUI 未验（环境限制）**。阶段 1 只做最小闭环，六页界面留给阶段 2。
> 本会话没有运行任何 `verify-*.py`，没有修改 `internal/ui` 的行为，也没有改 `cmd/talon/ui.go` / `findUIBinary`。

## 1. 结论

已完成：

- Wails v2.17.1 项目骨架，`wails build` 产物落在
  `cmd/talon-ui/build/bin/talon-ui.exe`；
- `--data-dir` / `--node-exe` / `--role` 参数契约与 `cmd/talon/ui.go` 对齐；
- 未知参数 / 缺值 / 多余位置参数 → stderr 用法 + 退出码 2；`--help` → 退出码 0；
- 命名互斥体单实例 `Global\TalonUI...` + 命名事件激活已有窗口；
- `App` 薄壳绑定 `internal/ui.Core` 的全部公开方法；
- 深色单文件占位页，调用 `GetOverview()` / `GetVersion()`，两个按钮调
  `GetCapabilities()` / `GetStartup()`，并带“浏览器直开”降级提示；
- `go build ./...`、`go test ./...`、`go vet ./...` 全绿。

未验：真实窗口、截图、`window.go` 的真实 IPC 调用。本会话启动进程后
WebView2 返回 `8000ffff`（Catastrophic failure），与仓库里此前记录的
Low integrity / WebView2 环境问题一致。详见第 7 节。

## 2. 目录结构

```
cmd/talon-ui/
├── main.go                     Wails 入口、embed、启动流程
├── args.go                     参数解析 + 用法文本
├── app.go                      绑定 ui.Core 的薄壳
├── instance_windows.go         命名互斥体 / 命名事件 / 前台激活
├── instance_other.go           非 Windows 桩
├── args_test.go                参数契约测试
├── instance_windows_test.go    单实例 / 激活事件测试
├── wails.json                  跳过 npm，使用预构建前端
├── frontend/
│   ├── dist/
│   │   └── index.html          阶段 1 占位页（单文件）
│   └── wailsjs/                wails build 自动生成，不手改
└── build/
    ├── bin/talon-ui.exe        wails build 产物
    ├── appicon.png             Wails 默认图标
    └── windows/                Wails 生成的 Windows 资源
```

手写文件均小于 800 行：最大的是 `instance_windows.go`（180 行）；
`index.html` 278 行。

## 3. 启动参数与进程契约

`talon.exe ui` 调用 UI 时实际参数（见 `cmd/talon/ui.go`）：

```
talon-ui.exe --data-dir <abs> --node-exe <talon.exe> [--role hub]
```

| 参数 | 处理 |
|---|---|
| `--data-dir <path>` | 解析为绝对路径，`MkdirAll`，传给 `ui.NewCore`；为空时默认 UI 可执行文件所在目录 |
| `--node-exe <path>` | **接受**，写入 `Core.NodeExe`；本轮不主动使用它（`Core` 的自启/更新逻辑会用它） |
| `--role node\|hub` | 接受，默认 `node`；写入 `Core.Role`，供阶段 2 前端使用。`cmd/talon/ui.go` 对 hub 角色会发送这个参数，因此不能丢 |
| 未知 flag / 缺值 | stderr 打印错误 + 用法，退出码 **2** |
| 多余位置参数 | 同上，退出码 **2** |
| `-h` / `--help` | stdout 打印用法，退出码 **0** |

关窗：Wails `Run` 返回后 `main` 正常返回，退出码 0。

## 4. 单实例

- 互斥体：`Global\TalonUI.Mutex.<role>.<sha256 前 16 位十六进制>`
- 激活事件：`Global\TalonUI.Activate.<role>.<sha256 前 16 位十六进制>`
- hash 输入：`role + "\x00" + 小写、Clean 后的绝对 data-dir`。
  因此 **node 与 hub、不同 data-dir 互不顶掉**，同一 data-dir 的同一角色只允许一个窗口。
- 第二个实例：`CreateMutex` 返回 `ERROR_ALREADY_EXISTS` → 打开命名事件 →
  `SetEvent` → 关闭自己打开的句柄 → **退出 0**。
- 第一个实例：`OnStartup` 拿到 Wails context 后启动等待协程；
  收到事件后执行 `WindowUnminimise` / `WindowShow`，再用 Win32
  `ShowWindow(SW_RESTORE)`、`BringWindowToTop`、`SetForegroundWindow`
  把窗口提到前台。随后继续等待下一次激活。
- 如果激活事件创建失败（例如权限受限），单实例互斥仍然有效，只是无法唤醒已有窗口；
  错误写 stderr，不阻止窗口启动。
- `instance_windows_test.go` 直接测试真实命名互斥体/事件：
  - 同 data-dir、同 role 的第二个实例 `already=true`；
  - 第二个实例 `signal()` 后，第一个实例的等待协程被唤醒；
  - 同 data-dir 的 node / hub 互不阻塞；
  - 路径大小写和尾随反斜杠归一到同一个 key。

## 5. 绑定关系

`App` 不持有业务逻辑，只做转发。Wails 生成
`frontend/wailsjs/go/main/App.js`，前端通过 `window.go.main.App.<Method>` 调用。

| App 方法 | 转发到 |
|---|---|
| `Role()` | `Core.Role` |
| `GetOverview()` | `Core.GetOverview()` |
| `GetConnection()` | `Core.GetConnection()` |
| `SaveConnection(hub, token, name)` | `Core.SaveConnection(...)` |
| `TestConnection(hub, token)` | `Core.TestConnection(...)` |
| `PairWithCode(hub, code, name)` | `Core.PairWithCode(...)` |
| `GetCapabilities()` | `Core.GetCapabilities()` |
| `GetStartup()` | `Core.GetStartup()` |
| `SetAutostart(enabled)` | `Core.SetAutostart(...)` |
| `SetStartMinimized(enabled)` | `Core.SetStartMinimized(...)` |
| `GetVersion()` | `Core.GetVersion()` |
| `GetLogs()` | `Core.GetLogs()` |
| `OpenLogFolder()` | `Core.OpenLogFolder()` |
| `OpenDataFolder()` | `Core.OpenDataFolder()` |
| `CheckUpdate()` | `Core.CheckUpdate()` |
| `ApplyUpdate(confirm)` | `Core.ApplyUpdate(...)` |

`internal/ui/hub.go` 的 `Hub` 方法本轮没有绑定；阶段 2 做 hub 页面时再加。
当前 `--role hub` 只影响 `Core.Role` 和后续行为，窗口标题阶段 1 固定为「Talon 设置」。

## 6. 占位前端

`frontend/dist/index.html` 是单文件，无外部资源、无构建步骤：

1. 加载后检测 `window.go.main.App`；
2. 存在则调用 `GetOverview()`，把格式化 JSON 打在页面；
3. 调用 `GetVersion()` 显示版本、协议、平台、exe 路径、数据目录；
4. 「GetCapabilities()」「GetStartup()」两个按钮分别把结果 JSON 打进自检面板；
5. `window.go` 不存在时显示红色提示：
   “这个页面是浏览器直接打开的，不是 Wails 窗口。请通过 talon-ui.exe 或 talon.exe ui 启动。”
   并禁用按钮、在概览/版本区显示不可用。

Wails 的生产 AssetServer 会把 `/wails/runtime.js` 和 `/wails/ipc.js` 注入
`index.html`，所以不需要 `frontend/wailsjs` 的 import 也能用 `window.go`。

## 7. 构建与真实自测

### 7.1 构建命令

标准环境：

```powershell
cd C:\Projects\talon\cmd\talon-ui
& "$env:USERPROFILE\go\bin\wails.exe" build
```

**没有使用 `-clean`**（遵守约束）。`wails.json` 的 `frontend:install` /
`frontend:build` 为空，构建日志明确显示跳过 npm：

```
• Generating bindings: Done.
• No Install command. Skipping.
• No Build command. Skipping.
• Generating application assets: Done.
• Compiling application: Done.
Built 'C:\Projects\talon\cmd\talon-ui\build\bin\talon-ui.exe' in 7.259s.
```

产物：`cmd/talon-ui/build/bin/talon-ui.exe`，12,107,776 字节（约 11.55 MiB），
SHA-256 `568A17E0…3265C65`。资源只嵌入 `frontend/dist` 和 Wails 运行时。

本会话的 Go module cache 在用户目录只读，因此自测时使用了工作区内已有的缓存
（仅本环境，普通桌面不需要）：

```powershell
$env:GOMODCACHE="$PWD\.gomodcache"
$env:GOCACHE="$PWD\.gocache"
$env:GOSUMDB='off'
$env:GOPROXY='off'
```

### 7.2 参数错误路径（真实 exe，真实退出码）

```
PS> cd C:\Projects\talon\cmd\talon-ui\build\bin
PS> .\talon-ui.exe --bogus
talon-ui: flag provided but not defined: -bogus

用法: talon-ui [选项]
...
exit = 2
```

```
PS> .\talon-ui.exe --role server
talon-ui: --role must be node or hub (got "server")
...
exit = 2

PS> .\talon-ui.exe --data-dir
talon-ui: flag needs an argument: -data-dir
...
exit = 2

PS> .\talon-ui.exe --help
用法: talon-ui [选项]
...
exit = 0
```

stderr 内容由 PowerShell 的 `NativeCommandError` 原样显示；退出码通过
`$LASTEXITCODE` 取得。

同一构建下从仓库根调用拉起入口：

```
PS> .\talon.exe ui --data-dir C:\Projects\talon\.tmp\ui-wails-launch-2
talonUIExit=0
（1.5 秒后）INFO: No tasks are running which match the specified criteria.
（rootExeExists=False, buildExeExists=True）
```

返回 0 说明根目录旧 exe 已删除时，`findUIBinary` 落到了
`cmd/talon-ui/build/bin/talon-ui.exe`；子进程随后同样因 WebView2 环境问题退出，
没有残留进程。

### 7.3 有效参数的启动边界（GUI 未验）

用继承 stdio 的临时 Go helper 启动：

```
STARTED pid= 1188
2026/12/11 00:17:53 [WebView2] Environment created successfully
[WebView2 Error] error creating controller with 8000ffff: Catastrophic failure
...
EXITED_WITHIN_3S err= exit status 1
helperExit=1
```

这说明：

- 参数解析、data-dir 准备、单实例互斥体、`wails.Run` 都已走通；
- 进程在 WebView2 控制器创建阶段被环境终止，**没有活过 3 秒**；
- 因此本会话无法把「进程活过 3 秒」记为通过。错误码 `8000ffff`
  与仓库旧文档 `UI.md` / `BLOCKED.md` 记录的 Low integrity / WebView2
  环境问题一致，不是本次参数解析或 Go 绑定代码崩。

再用完整启动器参数复跑：

```
args = [--data-dir <tmp> --node-exe C:\Projects\talon\talon.exe --role hub]
[WebView2] Environment created successfully
[WebView2 Error] error creating controller with 8000ffff: Catastrophic failure
EXITED_WITHIN_3S err= exit status 1
```

`--node-exe` 与 `--role hub` 都被接受，没有出现 `flag provided but not
defined` / `--role must be` 之类的参数错误，随后才落到同一个 WebView2 环境故障。

主 agent 在真实桌面会话里应能看到窗口，并完成第 9 节的验收。

### 7.4 单元测试（含真实 Win32 单实例）

```
=== RUN   TestParseArgsContract
--- PASS
=== RUN   TestParseArgsDefaults
--- PASS
=== RUN   TestParseArgsRejectsUnknown
--- PASS
=== RUN   TestParseArgsRejectsPositional
--- PASS
=== RUN   TestParseArgsRejectsRole
--- PASS
=== RUN   TestParseArgsHelp
--- PASS
=== RUN   TestInstanceObjectNames
--- PASS
=== RUN   TestSingleInstanceActivatesFirst
--- PASS
=== RUN   TestSingleInstanceSeparateRoles
--- PASS
ok  	talon/cmd/talon-ui
```

### 7.5 全量检查

```
go build ./...   exit 0
go vet ./...     exit 0
go test ./...    exit 0
```

`go test ./...` 实际结果：

```
?   	talon/assets/tray	[no test files]
ok  	talon/cmd/talon
ok  	talon/cmd/talon-ui
ok  	talon/internal/config
ok  	talon/internal/cuaplugin
ok  	talon/internal/executor
ok  	talon/internal/hub
?   	talon/internal/logging	[no test files]
ok  	talon/internal/mcp
ok  	talon/internal/node
ok  	talon/internal/protocol
ok  	talon/internal/tray
ok  	talon/internal/ui
```

另外用 `node --check` 对 `index.html` 内联脚本做了纯语法检查（exit 0），
没有跑 npm，也没有让 Wails 跑 npm。

## 8. 已知限制

1. **GUI 运行时未验**：本会话 WebView2 `CreateCoreWebView2Controller` 返回
   `8000ffff`；真窗口、截图、`window.go` 真实调用由主 agent 验。
2. 阶段 1 只有占位页；六页界面、hub 页面、`Hub` 类型绑定都留给阶段 2。
3. `--node-exe` 本轮只保存到 `Core.NodeExe`，没有新增行为；`Core` 原有的
   自启/更新逻辑会在需要时使用它。
4. `--role hub` 已接受并写入 `Core.Role`，但阶段 1 窗口标题不随角色变化；
   `Role()` 已绑定，阶段 2 可直接用。
5. 单实例的“窗口被提到前台”依赖 Win32 `SetForegroundWindow`。Windows
   前台锁策略可能让这一步失败；代码仍会先执行 Wails 的 show/unminimise。
6. 使用的是 Wails 默认应用图标，阶段 2 可替换 `build/appicon.png`。
7. 仓库根目录原有 2026-12-09 的旧 `talon-ui.exe`（12,483,072 字节，
   不是本次 Wails 壳）。该旧产物已删除，避免 `findUIBinary` 先命中旧壳。
   `findUIBinary` 本身未改；从仓库根运行 `talon.exe ui` 时会落到
   `cmd/talon-ui/build/bin/talon-ui.exe`。安装布局仍以同目录产物为准。

## 9. 期待主 agent 验收什么

在真实交互桌面会话中：

1. `talon.exe ui --data-dir <临时或真实数据目录>` 能打开 900×640 窗口，
   标题「Talon 设置」，深色占位页。
2. 右上角显示「Wails 绑定已加载」，概览 JSON 和版本号出现；
   点两个按钮分别返回 capabilities / startup 的真实 JSON。
3. 用浏览器直接打开 `frontend/dist/index.html`，显示「未检测到 window.go」
   的降级提示，按钮禁用。
4. 保持第一个窗口，再运行一次同 data-dir 的命令：第二个进程退出 0，
   第一个窗口被恢复/提到前台，`tasklist` 里只有一个 `talon-ui.exe`。
5. 关窗后进程退出码 0，无 `talon-ui.exe` 残留。
6. `talon.exe ui --role hub --data-dir <dir>` 不再报参数错误；阶段 1 标题仍是
   「Talon 设置」，`Role()` 返回 `hub`。
7. 从仓库根运行 `talon.exe ui` 时，`findUIBinary` 会跳过已删除的根目录 exe，
   命中 `cmd/talon-ui/build/bin/talon-ui.exe`。

## 10. 未改动 / 未运行

- `internal/ui`：未改一行；只用 `NewCore`、公开字段 `NodeExe` / `Role` 和公开方法。
- `cmd/talon/ui.go`、`findUIBinary`：未改。
- `verify-*.py`：未改、未运行。
- 没有运行 `wails build -clean`。
- `go.mod` 新增直接依赖只有 `github.com/wailsapp/wails/v2 v2.17.1`；
  其余新增项都是 Wails 自己的间接依赖。`golang.org/x/sys` 原本已在 `go.mod` 中。
