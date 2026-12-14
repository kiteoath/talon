# TASK-UI-SETTINGS 交付说明

## 结论

已用自绘 uikit 重写 Talon 设置窗口外壳，产物为仓库根目录的 `talon-ui.exe`。窗口 900×640、最小 720×520、跟随系统 DPI；六个页面全部通过 `internal/ui.Core`（插件页通过 `internal/cuaplugin.Manager`）取数；`--screenshot`、`--exit-after`、`--page`、`--data-dir` 均已实现并实测。

`internal/ui/**`、`cmd/talon/**`、`PROTOCOL.md`、`verify*.py` 均未修改。`CGO_ENABLED=0 GOOS=windows go build ./...`、`go vet ./...`、`go test ./...` 全绿。

## 改动 / 新增文件

### 新增

| 文件 | 作用 |
|---|---|
| `cmd/talon-ui/main.go` | 入口、四个自证开关、字体/DPI/窗口参数、`state.build` |
| `cmd/talon-ui/main_other.go` | 非 Windows 占位，保证跨平台 `go build ./...` |
| `cmd/talon-ui/model.go` | 数据快照、后台刷新、连接/配对/自启/cua 动作、`settings.json` 开关、pair code 格式化 |
| `cmd/talon-ui/pages.go` | 总览 / 连接 / 能力 / 启动 / 插件 / 关于六页 |
| `cmd/talon-ui/shell.go` | 左侧导航 + 内容区外壳、页面切换、路径悬停 tooltip |
| `cmd/talon-ui/layoutx.go` | 固定列/填充列横排、垂直居中、分隔线、状态圆点、段落辅助 |
| `cmd/talon-ui/theme.go` | 任务书主题、微软雅黑 / Consolas 字体缓存、平台标签颜色 |
| `cmd/talon-ui/model_test.go` | 未配置总览、插件未安装、页名解析、配对码格式化测试 |
| `internal/uikit/widget/switch.go` | 新增 `Switch`（含 Disabled 态） |
| `internal/uikit/widget/navitem.go` | 新增 `NavItem`（active / hover / click） |
| `internal/uikit/widget/badge.go` | 新增 `Badge`（平台标签） |
| `internal/uikit/widget/paragraph.go` | 新增自动换行 `Paragraph`（长路径、错误、说明文字） |
| `internal/uikit/widget/controls_test.go` | Switch / NavItem / Paragraph / Badge 测试 |
| `internal/cuaplugin/settings.go` | `settings.json` 的 `cua.enabled` 读写（默认 true）与 Manager 门禁 |
| `internal/cuaplugin/settings_test.go` | 默认值/持久化/关闭后 CUA_UNAVAILABLE 测试 |
| `internal/uikit/present/win32/extra.go` | `App.Rebuild`、`WM_APP` 重建、`WM_GETMINMAXINFO` 最小尺寸 |
| `docs/ui-settings/*.png` | 六页截图 + 插件未安装自测截图 |
| `UI-SETTINGS.md` | 本说明 |

### 修改（均为追加，未改变既有语义）

| 文件 | 改动 |
|---|---|
| `internal/uikit/present/win32/app.go` | `Page.Hoverables`；`Options.MinWidth/MinHeight`；`Options` 注释 |
| `internal/uikit/present/win32/wndproc.go` | 处理 `WM_GETMINMAXINFO` 与 `WM_APP` 重建消息 |
| `internal/uikit/present/win32/window.go` | 光标命中额外检查 `Page.Hoverables` |
| `internal/cuaplugin/window.go` | `Tree`/`Click` 入口在探测驱动前检查 `cua.enabled` |
| `talon-ui.exe` | 新构建产物 |

`internal/uikit` 现有控件、布局、canvas 的公开 API 与语义未改。

## 六页截图

| 页面 | 路径 | 字节数 | 非纯色像素占比 |
|---|---|---:|---:|
| 总览 | `docs/ui-settings/overview.png` | 53,202 | 52.97% |
| 连接 | `docs/ui-settings/connection.png` | 57,688 | 36.91% |
| 能力 | `docs/ui-settings/capabilities.png` | 124,252 | 54.18% |
| 启动 | `docs/ui-settings/startup.png` | 74,117 | 47.33% |
| 插件 | `docs/ui-settings/plugins.png` | 110,077 | 39.73% |
| 关于 | `docs/ui-settings/about.png` | 68,555 | 62.74% |
| 插件（PATH 抹掉 cua-driver） | `docs/ui-settings/plugins-uninstalled.png` | 67,235 | 37.54% |

占比算法：统计 PNG 中出现次数最多的不透明 RGB（页面主背景），`(总像素 - 该颜色像素) / 总像素`。最低 36.91%，均不是白屏/纯色。部分截图经 `PrintWindow` 抓到外框（916×679），客户区仍是 900×640。

## 五项自测原始输出（摘要）

```
CGO_ENABLED=0 GOOS=windows go build ./...
build_exit=0

go vet ./...
vet_exit=0

go test ./...
ok  talon/cmd/talon-ui
ok  talon/internal/cuaplugin
... 全部 ok
test_exit=0

talon-ui.exe --data-dir .tmp\settings-empty --exit-after 1500
exit_after_exit=0

go test -v ./cmd/talon-ui -run TestUnconfiguredOverview -count=1
    model_test.go:17: state=unconfigured label="未配置" hub="" detail="还没有填写 Hub 地址和令牌。打开「连接」页完成配置。"
--- PASS: TestUnconfiguredOverview

PATH 抹掉 cua-driver 后：
talon-ui.exe --page plugins --screenshot docs\ui-settings\plugins-uninstalled.png --delay 1500
screenshot: ...plugins-uninstalled.png (71850 bytes)
plugin_screenshot_exit=0

go test -v ./cmd/talon-ui -run TestPluginUninstalledStatus -count=1
    model_test.go:44: installed=false daemon="unknown" path="" error="cua-driver not found: ..."
--- PASS: TestPluginUninstalledStatus
```

## 已知限制

1. **配对签发令牌的保存（已解决）**：`Core.GetConnection()` 对 `tln_p_` 令牌只返回掩码（前 10 位 + `…`）。现在**不需要单独的保留方法**：`SaveConnection` / `TestConnection` 收到底层规则是「空串或掩码 = 沿用 config.toml 里已存的令牌」，只有真填了新值才覆盖（`resolveTokenValue`）。前端在掩码态直接传空串，因此 `Dedicated=true` 时改 Hub / 名字可以正常保存与测试，令牌不会被掩码串毁掉。回归测试：`TestResolveTokenValue`、`TestSaveConnectionKeepsStoredTokenWhenMasked`、`TestTestConnectionFallsBackToStoredToken`。
2. cua 开关落在 `<data-dir>/settings.json` 的扁平键 `cua.enabled`（同时兼容读取嵌套 `{"cua":{"enabled":false}}`）。关闭后 `cuaplugin.Manager.Tree/Click` 在探测驱动前返回 `CUA_UNAVAILABLE`。
3. 插件页只做状态、daemon 启停和开关，不下载/安装 cua-driver。

## 三句话

- **网络调用怎么不阻塞 UI**：所有 `GetOverview`、`TestConnection`、`SaveConnection`、`PairWithCode`、`SetAutostart`、`SetStartMinimized`、`cua.Status/StartDaemon/StopDaemon/SetEnabled`、`OpenLogFolder` 都在 goroutine 中执行，结果只写入加锁的 `state` 快照，然后 `App.Rebuild()` 向窗口线程 Post 一个 `WM_APP` 消息重建页面；UI 线程只做 `Build/Paint/Handle`。
- **IME 怎么复用**：`cmd/talon-ui` 使用同一个 `internal/uikit/present/win32` 后端和同一个 `win32.Page.Inputs` 通路，焦点输入框直接复用阶段 B 的 IMM32 组合串状态机、`WM_IME_*` 处理、下划线绘制、候选窗定位和 `WM_CHAR` 抑制，没有另写 IME 代码。
- **`--page` 怎么切换**：启动参数被解析成 `pageID` 存入 `state`，`Build` 按 `state.page` 选择页面构造器；左侧 `NavItem` 点击时更新同一个字段并调用 `App.Rebuild()`，因此同一套代码既支持启动直达页面，也支持运行时点导航切换。
