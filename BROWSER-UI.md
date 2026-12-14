# 浏览器设置卡片（`PagePlugins.uvue`，运行时版）

设置页「插件」里的浏览器卡片，位于 cua-driver 相关卡片之后。后端已经是
`browser_runtime`（`""` / `chromium` / `playwright`）+ 两个完整运行时的模型，
本卡片按 [BROWSER-RUNTIME.md](BROWSER-RUNTIME.md) 的接口重写，不再有旧的无头
专用下载项。

本轮只改前端：

- `ui/components/PagePlugins.uvue` 的浏览器卡片；
- 本说明。

`internal/`、`cmd/` 和其余 `Page*.uvue` 未改动。卡片调用的绑定只有：

```text
GetBrowserSettings
SaveBrowserSettings(executable, runtime, profileDir)
EnsureBrowserRuntime(runtime)
```

cua-driver 卡片继续使用原有的 `GetCuaStatus` / `StartCuaDaemon` /
`StopCuaDaemon` / `SetCuaAutostart` / `CheckCuaUpdate`。

## 1. 卡片结构

```text
浏览器                                      [手动指定 | Chromium | Playwright | 自动探测]   [刷新]
  读取失败 / 操作结果（复用 result 样式）
  当前使用：<executable，否则按 runtime 取路径，否则 AutoPath>
  后端 message（有则显示）
  运行时
    运行时决定用哪个浏览器；无头还是可见窗口由每次调用时传入的 headless 参数决定。
    ( ) 自动探测  用系统已装的 Edge / Chrome / Chromium        <AutoPath | 未发现浏览器>
    ( ) Chromium  下载 Chrome for Testing 完整版，约 162 MB    <版本 + 路径 | 未安装 + [下载]>
    ( ) Playwright 用 Playwright 的 chromium                   <路径 | 未安装 + [下载]>
  手动指定
    [手动路径 input]  [保存]  [清除]
    保存后若返回的 executable 为空，说明路径被拒；失败原因会原样显示在上方。
  CDP profile 目录（可选）
    [profile 目录 input]  [保存]  [清除]
    留空自动选择；某些机器上 Chromium 需要指定到可写位置。
```

复用的 class：`card` / `card-head-row` / `card-head-text` / `badge` /
`badge-ok` / `badge-warn` / `badge-idle` / `btn` / `btn-ghost` / `btn-disabled` /
`mini-btn` / `input` / `input-row` / `kv` / `label` / `value` / `mono` /
`result` / `result-ok` / `result-error` / `field-hint` / `row-title`。

新增的只是卡片内部布局：`browser-head`、`browser-card-title`、
`browser-badge`、`runtime-list`、`runtime-item`、`runtime-item-active`、
`runtime-main`、`runtime-hover`、`runtime-title-row`、`radio-dot`、
`radio-dot-on`、`radio-dot-fill`、`runtime-title`、`runtime-desc`、
`runtime-side`、`runtime-info`、`runtime-status`、`runtime-ok`、`runtime-idle`、
`runtime-path`、`runtime-muted`、`runtime-download`、`manual-box`、`plugin-warn`、
`browser-message`。

模板只用 `<view>` / `<text>` / `<input>` / `<switch>`，没有 `<div>` /
`<span>` / `<table>` / `<ul>` / `<li>`；`<template>`、`<script>` 各一个。
三选一用自绘选中态，没有引入 `<radio-group>` 或新依赖。

## 2. 交互流程

### 初始加载 / 刷新

- `mounted()` 分别调用 `GetCuaStatus` 和 `GetBrowserSettings`，两块状态互不阻塞。
- 卡片右上角「刷新」调 `GetBrowserSettings`；加载中按钮显示「刷新中…」并禁用。
- 加载失败（Wails 宿主缺失、绑定缺失、后端报错等）统一走 `errorText`，在卡片
  顶部显示「读取失败」+ 原始错误，不会静默。
- `BrowserSettings.message` 显示在「当前使用」下面，包含配置读取失败、已配置
  路径不可用、未下载运行时、自动探测结果等后端说明；失败 / 不可用类说明用
  黄色 `plugin-warn` 标出，不和普通信息混在一起。

### 顶部徽章与「当前使用」的推导

徽章按 `executable` 与 `runtime` 推导：

| 条件 | 徽章 | 徽章色调 |
|---|---|---|
| `executable` 非空 | `手动指定` | 一般 `badge-ok`；message 表明路径不可用或为目录时 `badge-warn` |
| `executable` 为空，`runtime=chromium` | `Chromium` | 已安装 `badge-ok`，未安装 `badge-warn` |
| `executable` 为空，`runtime=playwright` | `Playwright` | 已安装 `badge-ok`，未安装 `badge-warn` |
| `runtime` 为空 | `自动探测` | 探测到 `AutoPath` 时 `badge-ok`，否则 `badge-idle` |

「当前使用」严格按后端字段取路径，不自己猜：

1. `executable` 非空 → 显示 `executable`；
2. 否则 `runtime=chromium` → `chromiumPath`（空则「未安装」）；
3. 否则 `runtime=playwright` → `playwrightPath`（空则「未安装」）；
4. 否则 → `autoPath`（空则「未发现浏览器」）。

### 运行时选择

- 三行分别是自动探测、Chromium、Playwright；当前 `runtime` 对应的行高亮并显示
  绿色圆点。`runtime` 为空时自动探测行高亮。
- 点击行主体或右侧状态区调用 `SaveBrowserSettings(executable, runtime, profileDir)`，
  `executable` / `profileDir` 传当前配置值，因此只切换运行时，不会清掉手动路径
  或 profile 目录；「下载」按钮
  独立处理点击，不会顺带切换运行时。
- 自动探测行右侧显示 `autoPath`；没有时显示「未发现浏览器」。
- Chromium 行已安装时显示版本（版本为空则「已安装」）+ 路径，否则「未安装」+
  「下载」按钮。
- Playwright 行已安装时显示「已安装」+ 路径，否则「未安装」+「下载」按钮。
- 保存后整体替换为后端返回的 `BrowserSettings`，成功显示绿色「运行时已保存」+
  后端 message，失败显示红色「保存失败」+ 后端 message。
- 手动路径存在时它仍然优先于运行时；卡片在「手动指定」区域明确提示这一点。
  此时切换运行时会写入配置，但徽章和「当前使用」仍显示手动路径，直到点「清除」。

### 下载运行时

- Chromium / Playwright 未安装时显示「下载」按钮。点击调用
  `EnsureBrowserRuntime('chromium' | 'playwright')`。
- 下载期间 `browserBusy` 为 `download-<runtime>`：按钮加 `btn-disabled`，点击被
  方法入口拦截；当前按钮文字变为「下载中…（162 MB，请稍候）」。其它运行时按钮、
  刷新、手动保存 / 清除和输入框同时禁用，避免并发提交。
- 完成后无论成功、失败还是抛异常，都会重读 `GetBrowserSettings`，刷新安装状态、
  版本和路径。
- 成功显示绿色「运行时就绪」+ 后端 message；`ActionResult.ok=false` 时显示红色
  「下载失败」并原样展示 `ActionResult.message`；`callHost` 抛异常时显示
  `errorText`。
- 下载只负责安装，不自动切换运行时；下载完成后仍需点击对应行才会保存选择。

### 手动指定路径

- 可编辑 `<input>` + 「保存」。保存前 `trim()`，调用
  `SaveBrowserSettings(target, runtime, profileDir)`，`runtime` / `profileDir`
  传当前值。
- 成功时输入框同步为后端持久化后的 `executable`。
- 保存非空路径后，如果返回的 `executable` 为空，判定为被拒：输入框同步为空，
  红色「保存失败」+ 后端 message 原样显示（路径不存在、是目录、配置写入失败等）。
- 输入为空时点「保存」等价于清除手动路径，成功标题为「已清除手动路径」。
- 「清除」按钮显式调用 `SaveBrowserSettings('', runtime, profileDir)`，只清
  手动路径，保留当前运行时和 profile 目录。
- 手动路径优先于运行时；路径存在性、是否目录由后端校验，前端不重复判断。

### 并发与失败

- 所有浏览器操作共用一个 `browserBusy`，`browserBusyAny` 同时覆盖首次加载和动作
  中，防止重复提交。
- `callHost` 异常统一 `errorText` 后显示为「读取失败 / 保存失败 / 下载失败 /
  清除失败」，不会静默吞掉。
- `BrowserSettings` 没有 `ok` 字段，保存成功与否沿用后端 message 前缀「已保存」
  判断（成功统一返回 `已保存浏览器设置。…`，失败返回 `未保存：…` /
  `保存失败：…`）。这是已知耦合，见第 3 节。

## 3. 没有覆盖的状态

- **没有文件选择器**：不能浏览磁盘挑选可执行文件，只能手输路径；没有引入新依赖。
- **不展示候选列表**：`BrowserSettings.candidates` 仍然返回，但卡片只在自动探测
  行展示 `autoPath`，不逐个列出 Edge / Chrome / Chromium 候选。自动探测的首选由
  后端排序决定。
- **不校验「是不是浏览器」**：后端只校验路径存在且不是目录，任意可执行文件都能
  保存；能否成功拉起只能在真正执行浏览器调用时暴露。
- **下载无进度、不可取消**：只有「下载中…（162 MB，请稍候）」占位；没有百分比、
  速度、已下载字节或取消按钮。后端 5 分钟超时后以 message 形式显示失败；中途关闭
  页面不会取消后端下载。
- **Playwright 的下载文案沿用 162 MB**：任务要求下载中统一显示该文案；Playwright
  实际由 `npx playwright install chromium` 处理，体积不由 UI 展示，文案可能与真实
  下载量不同。
- **下载后不自动选中**：安装完成只刷新状态，运行时的选择仍需用户点击。
- **候选是快照**：只在加载 / 刷新时探测，不监听浏览器安装或卸载；`autoPath` 变化
  需要手动刷新。
- **刷新会覆盖未保存的手动输入**：点「刷新」、下载完成后的重读都会把输入框同步为
  后端当前 `executable`，尚未点「保存」的编辑会丢失。
- **手动路径设置后运行时不可见地生效**：UI 会提示手动路径优先，但不会阻止用户
  同时保存运行时；后端按 `executable` > `runtime` 的优先级执行。
- **非法 runtime 没有独立徽章**：若配置文件里是 `firefox` 之类的值，徽章按
  「自动探测」兜底、三行都不选中，真正的错误由 `BrowserSettings.message` 和
  「读取失败 / 保存失败」提示承担。
- **成功判断依赖后端文案**：若后端把成功 message 从「已保存」改掉，UI 会把实际
  成功的保存显示成「保存失败」（数据已落盘，刷新后状态正确）。
- **不重启 `talon node`**：保存成功只展示后端「重启后生效」的 message，卡片不会
  触发节点重启，也不显示节点是否已重启。
- **不实际启动浏览器**：卡片只展示探测 / 安装结果，不调用 launch，因此无法从 UI
  判断所选运行时能否成功拉起，也无法在 UI 里切换单次调用的无头 / 可见参数。
- **未做实机 / 编译验证**：按要求没有运行 HBuilderX 或 `wails build`，只做了静态
  检查；Wails WebView 里的实际排版、禁用态样式和选中态视觉效果未在本任务中验证。
- **平台差异未验证**：placeholder 是 Windows 路径示例；macOS / Linux 的路径展示
  依赖后端返回值，未实机打开设置页确认。
- **配置读取失败时仍可操作**：`message` 会提示 config.toml 读取失败，但按钮仍可
  点，保存会尝试写入；写入失败的 message 会照常显示。

## 4. 静态自检

在仓库根目录执行并确认：

```text
<template> / </template>：1 / 1
<script>   / </script>  ：1 / 1
grep -c '<div\|<span\|<table\|<ul\|<li' ui/components/PagePlugins.uvue → 0
废弃关键词（已删除的旧无头方案名称）在卡片中出现次数 → 0
callHost 方法：GetCuaStatus、StartCuaDaemon、StopCuaDaemon、SetCuaAutostart、
               CheckCuaUpdate、GetBrowserSettings、SaveBrowserSettings、
               EnsureBrowserRuntime
```

以上均在允许集合内；`v-for` 1 处，对应 `:key` 1 处。另用 Node `--check` 校验了
`<script>` 内容语法，并做了模板标签配对检查，均通过。

未运行 HBuilderX / `wails build`（按任务约束由主 agent 构建）。

## 5. 与后端的关系

本卡片对应 [BROWSER-RUNTIME.md](BROWSER-RUNTIME.md) 的运行时模型：

- 配置键：`browser_executable`、`browser_profile_dir`、`browser_runtime`；
- `chromium` 运行时来自数据目录下的 Chrome for Testing 完整构建；
- `playwright` 运行时来自 Talon 数据目录或系统 ms-playwright 缓存；
- 无头 / 可见窗口由每次 `launch` 的 `headless` 参数决定，两个运行时都是完整浏览器。

UI 只调用 `GetBrowserSettings` / `SaveBrowserSettings` / `EnsureBrowserRuntime`，
不复制后端的探测、校验和下载规则。

## 6. `browser_profile_dir`（后续补充）

浏览器卡片在「手动指定」下面新增「CDP profile 目录（可选）」：一个
`<input>` + 「保存」/「清除」，说明文字是「留空自动选择；某些机器上 Chromium
需要指定到可写位置」。

- `GetBrowserSettings` 返回的 `profileDir` 同步到输入框；`applyBrowser` 时为空
  则清空输入。
- 「保存」把当前 `executable`、`runtime` 和输入框的 profile 目录一起交给
  `SaveBrowserSettings`；空串等价于清除该键。
- 「清除」显式传空串，只清 profile 目录，不动手动路径和运行时。
- 后端保存前会 `MkdirAll` 并写探针文件；不可写直接返回「未保存：CDP profile
  目录…」，前端按 `返回的 profileDir 为空` 判定为被拒并显示红色失败。
- 切换运行时、保存 / 清除手动路径时都会带上当前已保存的 `profileDir`，避免
  顺带清掉该设置。
- 保存成功后只提示重启 `talon node`，不在 UI 里重启节点。
