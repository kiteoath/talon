# UI-UNIAPP — Talon 设置界面（uni-app x / H5）

> 阶段 2 交付。前端源码在 `C:\Projects\talon\ui`，构建产物已替换
> `C:\Projects\talon\cmd\talon-ui\frontend\dist`，并用 `wails build` 重新打包。
> `cmd/talon-ui` 与 `internal/ui` 的 Go 代码未改动，`wails.json` 未改动，
> 所有 `verify-*.py` 未改动且未运行。

## 1. 交付状态

| 项目 | 状态 |
|---|---|
| uni-app x 源码 | ✅ `C:\Projects\talon\ui` |
| H5 构建产物 | ✅ `ui/unpackage/dist/build/web` |
| 替换壳前端 | ✅ `cmd/talon-ui/frontend/dist`（7 个文件，350,693 bytes） |
| `wails build` | ✅ 成功，`cmd/talon-ui/build/bin/talon-ui.exe`（12,450,304 bytes） |
| `go build ./...` | ✅ exit 0 |
| `go test ./...` | ✅ exit 0（全部包通过） |
| `go vet ./...` | ✅ exit 0 |
| GUI 实机验收 | ⛔ 本会话无法开窗口（WebView2 `8000ffff` / 命名管道限制），由主 agent 在桌面验证 |

## 2. 目录结构

```text
C:\Projects\talon\ui\
├─ App.uvue                     # 应用生命周期；共享主题在 static/theme.css
├─ main.ts                      # createSSRApp 入口
├─ index.html                   # 标题 / viewport / 全局主题表
├─ manifest.json                # appid __UNI__66AD0F3；h5.router.base = "./"
├─ pages.json                   # 只有 pages/index/index 一页，无路由
├─ uni.scss                     # 从骨架保留
├─ pages/
│  └─ index/index.uvue          # 外壳：160px 导航 + 顶栏状态 + scroll-view
├─ components/
│  ├─ PageOverview.uvue         # 概览
│  ├─ PageConnection.uvue       # 连接（保存 / 测试 / 配对码）
│  ├─ PageCapabilities.uvue     # 能力
│  ├─ PageStartup.uvue          # 启动（两个开关）
│  ├─ PageAbout.uvue            # 关于（版本 / 日志 / 更新 / 二次确认）
│  └─ PagePlugins.uvue          # 插件占位
├─ lib/
│  ├─ host.ts                   # window.go 检测、callHost、错误格式化
│  └─ types.ts                  # 与 internal/ui JSON 对齐的类型
├─ static/
│  └─ theme.css                 # 全局深色主题（由 index.html 引入）
└─ unpackage/dist/build/web/    # 真实构建产物
```

单文件均小于 800 行：`PageAbout` 627 行，`pages/index/index` 316 行，
其余页面 100–330 行。

## 3. 布局

单页 + `v-if` 切换，**没有使用路由 / hash 路由**：

```text
┌──────────────────────────────────────────┐
│ Talon 设置                 ● 已连接/未连接 │ 52px 顶栏
├────────┬─────────────────────────────────┤
│ 概览   │                                 │
│ 连接   │      scroll-view 内容区          │
│ 能力   │                                 │
│ 启动   │                                 │
│ 关于   │                                 │
│ 插件   │                                 │
└────────┴─────────────────────────────────┘
  160px                    flex: 1
```

- 左侧固定 `160px`；右侧 `scroll-view` 占满剩余高度。
- 窗口按 `100vh` 铺满，适配 Wails 的 900×640。
- 顶栏状态点颜色：在线绿 `#4ADE80`、离线红 `#F87171`、未配置灰、
  待确认/未知琥珀 `#FBBF24`。
- 启动时检测 `window.go.main.App`；不存在则整页显示
  **「请在 Talon 设置窗口中打开」**，并带「重新检测」按钮。

## 4. 页面与方法映射

| 页面 | 调用的绑定方法 | 说明 |
|---|---|---|
| **概览** | `GetOverview()` | 状态徽章（未配置/已连接/不可达）、Hub 地址、节点名、节点 ID、版本、最后在线、令牌是否配置、Hub 版本/协议、数据目录与配置路径 |
| **连接** | `GetConnection()` 预填；`SaveConnection(hub, token, name)`；`TestConnection(hub, token)`；`PairWithCode(hub, code, name)` | 三项操作各自显示成功/失败原因；测试显示握手耗时；配对成功后重新读取掩码令牌并刷新概览 |
| **能力** | `GetCapabilities()` | 能力名 + 状态 + 说明 + 平台；截屏/注入标注「可用 · 需桌面」 |
| **启动** | `GetStartup()`；`SetAutostart(bool)`；`SetStartMinimized(bool)` | 两个开关；显示自启命令、期望命令、是否匹配、注册表路径、值名、节点程序、设置文件 |
| **关于** | `GetVersion()`；`GetLogs()`；`OpenLogFolder()`；`OpenDataFolder()`；`CheckUpdate()`；`ApplyUpdate(true)` | 版本/日志尾 80 行；更新检查；执行更新前弹出**自定义深色二次确认遮罩**，确认后才传 `true` |
| **插件** | 无 | 固定显示「cua-driver 插件页将在后续版本提供」；`internal/ui` 没有对应方法，未造接口 |
| **外壳** | `Role()`；`GetVersion()` | 侧栏底部显示角色/版本；读取失败时在侧栏显示红色错误，不静默失败 |

### 4.1 hub 角色的五页

`--role hub` 启动时侧栏换成 hub 导航（概览 / 节点 / 配置 / 日志 / 更新），全部走 `internal/ui/hub.go`：

| 页面 | 调用的绑定方法 | 说明 |
|---|---|---|
| **概览** | `GetHubOverview()` | 状态徽章（运行中 / 未运行）、uptime、四个统计（总节点 / 在线 / 待批 / 离线）、启动时间、Hub 地址、令牌是否配置；未运行时显示 `detail` + 「启动 Hub」 |
| **节点** | `ListNodes()`；`ApproveNode(id)`；`RejectNode(id)`；`RemoveNode(id)`；`PatchNodeTags(id, tags)` | 统计条 + 表格（显示名 / 平台 / 状态 / 最后在线 / 能力数 / 操作）；`builtin` 行隐藏全部按钮并显示 `removeHint`；移除两段确认；标签行内编辑（中英文逗号都能拆、空值表示清空），显示名列用绿色芯片展示已有 tags |
| **配置** | `GetHubConfig()`；`SaveHubConfig(...)`；`ResetHubToken()` | 端口只读（改端口要改 `--port` 并重启）；令牌默认掩码，显示需二次确认；`fail_threshold` / `fail_window` / `lockout` / `trusted_proxies` 可编辑；底部「上次保存」；`ok=false` 原样显示 `message` |
| **日志** | `GetLogs()`；`OpenLogFolder()`；`GetAudit(limit, host, action)` | 双 tab：**服务日志**（文件尾 N 行、等宽渲染）/ **审计日志**（时间 / 会话 / 主机 / 动作 / 耗时 / 退出码，`host`+`action` 筛选，退出码非 0 用警示色） |
| **更新** | `GetVersion()`；`CheckUpdate()`；`ApplyUpdate(true)` | 同 node 关于页：版本 / 协议 / 平台 / 程序路径 / 数据目录；检查更新；执行更新前二次确认 |

hub 侧共 11 个绑定方法：`GetHubOverview`、`ListNodes`、`ApproveNode`、`RejectNode`、`RemoveNode`、`PatchNodeTags`、`GetHubConfig`、`SaveHubConfig`、`ResetHubToken`、`GetAudit`、`StartHub`。

全部 16 个 node 绑定方法在产物 `pages-index-index.*.js` 中都有静态调用字符串。

## 5. 调用约定与错误处理

- 统一入口 `lib/host.ts`：

```ts
callHost<T>('GetOverview')
// -> window.go.main.App.GetOverview()，Promise.resolve 包装
```

- `getWailsApp()` 兼容 `globalThis.window` 和 `globalThis`，访问异常时返回 `null`。
- 每个操作都在 `try/catch` 中；捕获到的错误通过页面上的红色结果卡显示。
- 后端返回的 `ok=false` 同样显示为失败，并带上 `message`：
  - `SaveResult` / `TestResult` / `PairResult` / `ActionResult` 检查 `ok`；
  - `UpdateInfo.available` 决定是否允许执行更新；
  - `SetAutostart` / `SetStartMinimized` 返回完整 `StartupInfo`，界面以返回值重新渲染。
- 配对码输入自动转大写、去非十六进制字符、补 `XXXX-XXXX` 连字符。
- `ApplyUpdate(true)` 只能从确认遮罩的「确认更新」进入；取消不会调用后端。

## 6. 样式

- 深色主题：底 `#1A1A1E`、卡片 `#242428`、主文字 `#E8E8EC`、
  次要 `#9A9AA2`、强调 `#4ADE80`。
- 页面标题 19px，品牌 20px，正文 13px，标签 11–12px。
- 没有使用 uni 默认蓝色主题；没有白底按钮或输入框；滚动条也做了深色处理。
- `App.uvue` 的样式在 uni-app x `styleIsolationVersion: 2` 下会被加上组件作用域，
  子组件拿不到，因此共享主题放在 `static/theme.css`，由 `index.html` 以全局样式表引入。
  Vite 构建时会把它内联进 `assets/index-CHYMfQ5R.css`，同时 `static/theme.css` 也会被
  复制到产物目录（保留以便 HBuilderX 重新构建时仍可引用）。

## 7. 构建记录（真实输出）

### 7.1 本会话的 HBuilderX CLI 阻塞

本会话的 Windows 沙箱禁止进程创建/打开命名管道。HBuilderX 5.38 的 `cli.exe`
依赖命名管道和 IDE 通信：

```text
> C:\Programs\HBuilderX\cli.exe user info
未检测到已打开的HBuilder，请先执行 cli open 启动后再重试

> C:\Programs\HBuilderX\cli.exe open
启动 HBuilder 超时，请检查是否被安全软件拦截或执行 cli status 查看状态
```

HBuilderX 自己的 `.log` 更直接：

```text
[WARNING:] Pluginhost Server open  "\\\\.\\pipe\\hbuilderx_..._pipe"
  with error : "QLocalServerPrivate::addListener: 拒绝访问。"
[WARNING:] pluign host start failed!
```

因此本会话**无法**通过 `cli.exe publish web` 驱动 IDE 编译。这与阶段 1 的
WebView2 `8000ffff` 是同一类沙箱边界（已记录在根目录 `BLOCKED.md`）。

### 7.2 使用的替代构建方式（同一套官方编译器）

没有伪造产物。直接调用 HBuilderX 5.38 自带的：

- Node `C:\Programs\HBuilderX\plugins\node\node.exe`（v22.22.2）
- Vite `5.2.8`
- `@dcloudio/vite-plugin-uni`（uni-app x 蒸汽/VDOM 编译器）
- 与 IDE 相同的环境变量：`UNI_INPUT_DIR`、`UNI_OUTPUT_DIR`、`UNI_PLATFORM=h5`、
  `UNI_PROJECT_TYPE=hbuilder`、`UNI_HBUILDERX_PLUGINS`、`HX_PLUGIN_PATHS`、
  `HX_Version=5.38.2026113003`、`HX_DEPENDENCIES_DIR`、`UNI_APPID=__UNI__66AD0F3` 等。

沙箱还拦截了 Node 的管道 stdio（`spawn EPERM`），所以构建期做了两处**仅限构建机**的
兼容：

1. 用 `esbuild-wasm@0.20.1` 的浏览器 WASM 入口替代原生 esbuild 子进程；
2. 拦截 Vite 在 Windows 上执行的 `net use` 探测（返回空结果）。

构建入口的等价核心：

```js
import { build } from '.../vite/dist/node/index.js'
import uni from '.../@dcloudio/vite-plugin-uni/dist/index.js'

await build({
  configFile: false,
  root: 'C:/Projects/talon/ui',
  base: './',
  plugins: [uni.default()],
  build: { outDir: 'C:/Projects/talon/ui/unpackage/dist/build/web', emptyOutDir: true }
})
```

**保真性对照**：用同一套替代入口构建原始 `uni-x-official` 骨架，得到的文件名
（含 Vite 内容哈希）与大小，和 HBuilderX 既有验证产物完全一致：

```text
index-DkSamJOB.js   267,247
index-DcS7bJtT.css   18,183
index-B6LupIbS.css      533
uni.18c77650.css      6,146
total               296,197 bytes
```

最终 Talon 设置构建日志：

```text
编译器版本：5.38（uni-app x）VDOM模式
当前 uvue/vue 文件默认 script lang：ts
当前样式隔离策略：2.0。详见：https://doc.dcloud.net.cn/uni-app-x/css/common/style-isolation.html
正在编译中...
BUILD_OK
```

### 7.3 Wails 重新打包

```text
  • Generating bindings: Done.
  • No Install command. Skipping.
  • No Build command. Skipping.
  • Generating application assets: Done.
  • Compiling application: Done.
Built 'C:\Projects\talon\cmd\talon-ui\build\bin\talon-ui.exe' in 5.603s.
```

> 本会话 `AppData\Local\go-build` 不可写，构建时使用了仓库内的
> `GOCACHE=C:\Projects\talon\.gocache`、`GOMODCACHE=C:\Projects\talon\.gomodcache`。
> 这是环境变量，不是代码改动。

## 8. 产物清单

`C:\Projects\talon\cmd\talon-ui\frontend\dist`：

| 文件 | 字节 | 说明 |
|---|---:|---|
| `index.html` | 812 | 标题「Talon 设置」；所有资源为 `./assets/...` 相对路径 |
| `assets/index-BgB7Ufxm.js` | 256,192 | Vue 3 + uni-app H5 运行时 |
| `assets/pages-index-index.D8wFxCfJ.js` | 49,255 | 外壳 + 六个页面组件 |
| `assets/index-CHYMfQ5R.css` | 20,695 | 全局深色主题（含滚动条） |
| `assets/index-D2VDUdTf.css` | 7,830 | 组件 scoped 样式 |
| `assets/uni.93f869ca.css` | 6,733 | uni-app H5 基础样式 |
| `static/theme.css` | 9,176 | 主题源文件副本；构建时已内联到上面 20,695 的 CSS |
| **合计** | **350,693** | **约 342 KB，符合 200–600 KB** |

产物检查：

- `index.html` 存在；
- `assets/` 非空；
- 无 `src="/assets` / `href="/assets`，只有 `./assets/`；
- 无 `__WAILS_FAKE__`，没有伪造 `window.go`；
- 16 个方法名全部出现在页面 JS 中；
- 页面 JS 包含「请在 Talon 设置窗口中打开」和「cua-driver 插件页将在后续版本提供」。

`talon-ui.exe` 中已确认嵌入最终资源名：
`index-BgB7Ufxm.js`、`pages-index-index.D8wFxCfJ.js`、`index-CHYMfQ5R.css`。

## 9. 已知限制 / 未验证项

1. **GUI 未在本会话打开**：WebView2 创建 controller 返回 `8000ffff`，命名管道被沙箱
   拒绝（详见 `BLOCKED.md`）。本会话没有截图，也没有点击验证；由主 agent 在桌面验收。
2. **`cli.exe publish web` 未成功执行**：原因是上述命名管道/IPC 边界，不是源码编译错误。
   源码本身是标准 HBuilderX 工程，正常桌面会话可直接用该命令重建。
3. **能力页不伪造 Hub 禁用状态**：`GetCapabilities()` 只返回本机已实现能力，
   `internal/ui` 没有暴露 Hub 端禁用信息。页面显示「可用」或「可用 · 需桌面」，
   并明确说明「未返回 = 本机未开启」「Hub 禁用状态当前未绑定」。
4. **配对令牌掩码**：`GetConnection()` 对 `tln_p_` 令牌只返回掩码（前 10 位 + `…`）。
   连接页在掩码态保存/测试时**传空串**，后端按「沿用已存令牌」处理——所以只改 Hub 或节点名
   可以直接保存，掩码串永远不会被写回配置；要换令牌就重新配对或手动输入完整令牌。
5. **日志只显示最后 80 行**：后端 `GetLogs()` 返回最后 200 行，前端再截取 80 行，
   避免 200 个长文本节点拖慢渲染。
6. **打开目录 / 检查更新 / 执行更新未做 GUI 点击验证**：这些依赖真实的资源管理器、
   发布目录和替换权限；本轮只验证了绑定字符串、构建和 Go 单元测试。
7. **插件页是占位**：没有调用任何后端方法，也不自行编造插件数据。

## 10. 重建步骤

### 推荐：正常桌面会话（HBuilderX 已登录）

```powershell
C:\Programs\HBuilderX\cli.exe user info

cd C:\Programs\HBuilderX
.\cli.exe publish web --project "C:/Projects/talon/ui" --webTitle "Talon 设置"

$dst = 'C:\Projects\talon\cmd\talon-ui\frontend\dist'
Get-ChildItem $dst -Force | Remove-Item -Recurse -Force
Copy-Item 'C:\Projects\talon\ui\unpackage\dist\build\web\*' $dst -Recurse -Force

cd C:\Projects\talon\cmd\talon-ui
$env:GOCACHE = 'C:\Projects\talon\.gocache'   # AppData 不可写时使用
wails build
```

`manifest.json` 已设置 `"h5": { "router": { "base": "./" } }`，因此即使由
HBuilderX 的 `publish web` 重建，资源路径也应保持相对 `./assets/`。

### 本会话实际使用的替代入口

构建脚本和 esbuild-wasm 兼容层在 `C:\Projects\talon\.tmp\`：

```text
.tmp\uni-build-direct.mjs
.tmp\vite-shim.js
.tmp\esbuild-shim.mjs
.tmp\esbuild-cjs-shim.js
.tmp\esbuild-loader.mjs
.tmp\esbuild-wasm\
```

这些只是沙箱构建期的工具，不属于 `ui/` 源码，也不影响产物内容。

## 11. 未改动的范围

- `cmd/talon-ui/*.go`：未改；
- `internal/ui/*.go`：未改；
- `cmd/talon-ui/wails.json`：未改；
- 根目录所有 `verify-*.py`：未改、未运行；
- 未执行 `wails build -clean`；
- 未启动 GUI，未伪造截图或构建产物。
