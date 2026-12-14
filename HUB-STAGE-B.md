# HUB-STAGE-B — hub 角色五页前端

本轮只改前端：新增五个 `ui/components/PageHub*.uvue`，修改 `ui/pages/index/index.uvue` 的 role 分支。
没有改六个既有页面、`internal/`、`cmd/talon-ui/`、`frontend/dist/`，没有引入依赖，也没有运行构建。

## index.uvue

- `navItems` 从 `data` 改为 `computed`：
  - `role === 'hub'`：`hub-overview` / `hub-nodes` / `hub-config` / `hub-logs` / `hub-update`，标签依次为 概览、节点、配置、日志、更新。
  - 其他 role：保持原六项 `overview` / `connection` / `capabilities` / `startup` / `about` / `plugins`，顺序和标签未动。
- `activePage` 初始仍为 `overview`；`loadIdentity()` 拿到 Role 后，hub 置为 `hub-overview`，node 置为 `overview`。
- `init()` 改为先 `await loadIdentity()`：hub 角色不再请求 node 侧的 `GetOverview`；node 角色随后照旧加载概览。
- 顶栏标题改为 `windowTitle`：hub 显示「Hub 管理」，node 仍按当前页显示原页面标题。
- hub 角色隐藏右上角的 node 状态胶囊，避免 hub 窗口一直显示「未连接」；node 角色不变。
- 模板 `v-if` 链末尾追加五个分支，挂载五个新组件；切换页面时沿用 `scroll-view :key="activePage"` 重新挂载，组件自己在 `mounted()` 拉数据。

## 每页字段

### PageHubOverview.uvue

调用：`GetHubOverview()`、`StartHub()`。

展示字段：`running`、`stateLabel`、`detail`、`baseUrl`、`version`、`protocol`、`dataDir`、`configPath`、`tokenConfigured`、`total`、`online`、`pending`、`offline`、`uptime`、`startedAt`、`checkedAt`、`source`（返回值带时才显示）。

交互：

- 顶卡状态徽章：运行中绿色（`badge-ok`），未运行灰色（`badge-idle`），同时显示 `uptime` 与 `version`。
- 统计行：总 / 在线 / 待批 / 离线。
- `running=false` 时显示 `detail` 和「启动 Hub」；`StartHub()` 返回 `ok=true` 后重新拉取概览。
- 底部「刷新」按钮。

### PageHubNodes.uvue

调用：`ListNodes()`、`ApproveNode(id)`、`RejectNode(id)`、`RemoveNode(id)`。

展示字段：`running`、`nodes[].id`、`name`、`platform`、`status`、`statusLabel`、`online`、`builtin`、`capsCount`、`lastSeenLabel`、`canApprove`、`canReject`、`canRemove`、`removeHint`；列表级 `message`、`baseUrl`、`total`、`online`、`pending`、`offline`。

交互：

- 统计行 + 五列表格（显示名 / 平台 / 状态 / 最后在线 / 能力数）+ 操作列。
- 按钮严格按 `canApprove` / `canReject` / `canRemove` 出现。
- `builtin` 行不显示任何操作按钮，只显示 `removeHint`。
- 移除二次确认：第一次点击把 `pendingRemove` 设为该节点 id，按钮变「确认移除」；再次点击同一按钮才调用 `RemoveNode`。点其他节点的移除会重新挂到新 id。
- `running=false` 与 `nodes` 为空分别显示空状态，不使用红色错误块；只有 `callHost` 抛异常或操作失败才显示错误色。

### PageHubConfig.uvue

调用：`GetHubConfig()`、`SaveHubConfig(cfg)`、`ResetHubToken()`。

展示字段：`port`、`baseUrl`、`token`、`tokenMask`、`tokenConfigured`、`failThreshold`、`failWindow`、`lockout`、`trustedProxies[]`、`publicUrl`、`configPath`、`running`、`stateLabel`、`message`、`source`。

交互：

- 端口只读，仅展示并标注「只读」。
- 令牌默认显示 `tokenMask`；点「显示」先出现确认块，再点「确认显示」才展示 `token`。可「隐藏」。
- 「重置令牌」先出确认块，确认后调用 `ResetHubToken()`。成功后显示绿色结果，并用主题警示色高亮新令牌，标注「只显示一次」；提供「我已保存，隐藏」按钮清掉明文。重置成功后会重新读取配置以刷新掩码。
- 四个可编辑项：失败阈值（正整数）、失败窗口（如 `5m`）、封禁时长（如 `15m`）、可信代理（逗号分隔，保存时拆成数组，留空即空数组）。
- 底部保存条：撤销（回到上次读取到的值）、保存、上次保存时间。保存构造完整 `HubConfig` 调 `SaveHubConfig(cfg)`；`ok=false` 时结果块原样显示后端 `message`。
- 前端补了阈值正整数、窗口/封禁 Go duration 形式的轻量校验；端口不允许编辑。

### PageHubLogs.uvue

调用：`GetLogs()`、`OpenLogFolder()`。

展示字段：`file`、`path`、`dir`、`size`、`lines[]`、`truncated`、`message`。

交互：

- 文件名、行数、大小、路径。
- `lines` 用代码块样式滚动展示；`truncated` 与 `message` 用警示色提示。
- 「打开所在文件夹」调用 `OpenLogFolder()`，结果分成功/失败展示。
- `lines` 为空显示「还没有日志」，并把 `message` 作为补充说明。

### PageHubUpdate.uvue

调用：`GetVersion()`、`CheckUpdate()`、`ApplyUpdate(true)`。

展示字段：`current`、`protocol`、`os`、`arch`、`exePath`、`dataDir`；更新信息的 `current`、`latest`、`available`、`publishedAt`、`checkedAt`、`source`、`message`、`notes`；更新结果的 `ok`、`message`、`previous`、`updated`、`nodeRestarted`。

交互：

- 结构沿用 `PageAbout.uvue`：版本卡 + 更新卡 + 确认弹窗。
- 「检查更新」调 `CheckUpdate()`；「执行更新」在 `available=true` 时打开弹窗，确认后调 `ApplyUpdate(true)`。
- 更新失败把后端 `message` 放进错误块；成功后刷新版本信息。

## 二次确认清单

- 节点移除：组件内 `pendingRemove` 两段式点击。
- 配置页显示明文令牌：先确认，再展示。
- 配置页重置令牌：额外加了确认块，避免误触。
- 更新页执行更新：沿用 `PageAbout.uvue` 的确认弹窗。

审批（批准/拒绝）没有二次确认，按后端 `canApprove` / `canReject` 直接执行。

## 未做到 / 缺口

- 任务表里 `GetHubOverview` 的 `source` 字段在当前 `internal/ui.HubOverview` 结构体中不存在；概览页只在返回值带 `source` 时显示「状态来源」，当前构建下这一行不会出现。其余字段按实际返回值使用。
- `HubConfig` 没有「上次保存时间」字段；配置页的「上次保存」是本次窗口保存成功后的本地时间，初次打开显示 `—`。
- logs 页复用的是 node 侧同一个 `GetLogs()`，没有 hub 专属日志接口；hub 与 node 的数据目录一致时显示 `<data-dir>/logs` 下最新日志。
- 可信代理只按逗号拆分并去空白，不做 CIDR/域名校验。
- 端口只读，前端没有提交改端口的路径。
- 没有运行 HBuilderX / `cli.exe publish web` / `npm` / `wails build`，不宣称界面已通过编译或运行。

## 自检

- 五个新文件均含 1 个 `<template>` 和 1 个 `<script>`。
- 未出现 `<div` / `<span` / `<table` / `<ul` / `<li`。
- 新组件里出现的 `callHost` 方法名去重为：
  `ApplyUpdate`、`ApproveNode`、`CheckUpdate`、`GetHubConfig`、`GetHubOverview`、`GetLogs`、`GetVersion`、`ListNodes`、`OpenLogFolder`、`RejectNode`、`RemoveNode`、`ResetHubToken`、`SaveHubConfig`、`StartHub`。
  均在任务允许集合内。
- 额外做了脚本块 ES module 解析、模板标签闭合检查、`<text>` 外裸文本检查，均通过。
