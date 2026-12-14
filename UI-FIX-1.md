# UI-FIX-1 交付说明（批次 1，纯前端）

> 范围：`AUDIT-UI.md` 的 #10 / #13 / #12 / #11 / #4 / #16(前半) / #18·#21·#22。
> 未改 `internal/protocol`、`/nodes` 返回结构、hub 管理 API、导航结构、`executor.Run`，
> 未动 `cmd/talon-ui/frontend/dist/`。

## 1. hub 节点页动作矩阵（#10）

文件：`ui/components/PageHubNodes.uvue`

- 动作按钮改为前端按 `status + builtin` 计算，不再直接信任后端历史的
  `canApprove/canReject/canRemove` 字段：
  - `pending` → 批准 / 拒绝
  - `approved` → 移除
  - `rejected` → 重新批准 / 移除
  - `local` → 批准 / 拒绝 / 移除三个按钮全部置灰，并显示「本机节点不可操作」
- 矩阵抽成纯函数 `nodeActions(status, isLocal)`：`ui/lib/hubModel.ts`。
- 移除确认文案补齐：会断开连接、删除审批记录，节点重连后以「待批准」出现。

手验：hub 角色 → 节点页，准备 `local`、`pending`、`approved`、`rejected`
四行（可用临时 hub + 临时 node；`local` 行由 hub 自带）。逐行确认没有
「approved 行还显示拒绝」；local 行三个按钮灰、不可点；rejected 行显示
「重新批准 / 移除」。

## 2. hub 概览统计口径 + 失败原因（#13）

文件：`ui/components/PageHubOverview.uvue`，纯函数 `splitCounts()` 在
`ui/lib/hubModel.ts`。

- 在线 / 待批 / 离线改由 `splitCounts(total, online, pending)` 在前端重算，
  离线 = 总数 − 在线 − 待批（不为负）。三个数相加始终等于总数。
  `PageHubNodes.uvue` 的统计行也复用同一口径。
- `loaded` 后始终显示 `Detail`；当 Hub 运行中但 token 缺失或 `/nodes` 读取失败
  时，显示黄色「节点统计不可用」卡片，正文就是后端 `Detail` 的原因。
- 移除了「运行中就隐藏 Detail」的旧条件。

手验：hub 运行中打开概览，检查四格相加等于总数；然后从 `config.toml`
删掉/改名 `node_token`（或让 token 失效）刷新概览，应看到「节点统计不可用」
以及具体原因，而不是只显示 0 个节点。

## 3. 窄窗口堆叠（#12）

文件：`ui/components/PageHubNodes.uvue`

- 宽表改为「名称 / 元信息 / 操作」三段结构，列宽只在 ≥820px 生效。
- `@media (max-width: 819px)` 下：隐藏表头，每个节点一张卡；名称首行，
  状态 / 平台 / 最后在线 / 能力数次行（带小标签），动作按钮末行并可换行。
- 所有固定列宽在该断点下改为 `auto`，长 ID / 标签 / 能力 chip 允许
  `word-break` 与换行，避免横向滚动。

手验：900px 宽时是表格；把窗口拖到 720px（Wails `MinWidth`），确认节点区
变成纵向卡片、没有横向滚动条、按钮不裁切。当前会话没有前端构建链，未在
真实窗口截图，需主 agent 构建后按此步骤实测。

## 4. 行点击展开详情（#11）

文件：`ui/components/PageHubNodes.uvue`

- 点击行展开/收起详情；动作按钮和标签编辑使用 `@click.stop`，不会误触发展开。
- 详情包含：节点 ID（等宽、`user-select: text` 可复制）、全部能力、
  被禁用能力（空显示「无」）、标签（空显示「无」）、最后在线（绝对时间 +
  相对时间）、IP（local 显示 `127.0.0.1（本机）`，远端显示「管理 API 不暴露」）。
- 表格「最后在线」列同时改为相对时间（详情里保留绝对时间）。
- 没有新增 IP 表格列，避免放一个后端拿不到的字段。

手验：点任意行 → 详情出现；再点同一行 → 收起；点「批准/拒绝/移除/标签」
不应触发展开。local 行详情 IP 为 127.0.0.1；远端行为「管理 API 不暴露」。

## 5. 连接页接入方式二选一（#4）

文件：`ui/components/PageConnection.uvue`

- 连接参数卡内新增分段控件：`[ 配对码 ] [ 共享令牌 ]`。
- 配对码模式：只显示配对码输入 +「配对并连接」；成功后清空配对码，
  结果文案固定包含「已换发本机专属令牌」。
- 共享令牌模式：只显示令牌输入 + 保存 / 测试连接。
- 切换模式时清空另一种凭据输入（配对待配对码、令牌待令牌），不会同时提交。
- 首次打开按是否已有令牌选择默认模式；刷新不改变用户当前选择。
- 未添加「从 Hub 获取」按钮。

手验：新配置机器进入连接页，默认「配对码」；填 Hub 地址 + 配对码点
「配对并连接」，成功后输入框清空、出现专属令牌提示。切到「共享令牌」，
配对码应已清空；填令牌保存。再切回「配对码」，令牌输入应已清空。

## 6. 恢复系统名称（#16 前半）

文件：`ui/components/PageConnection.uvue`

- 节点名输入框右侧新增「↺ 恢复系统名称」。
- 点击后用 `GetConnection().hostname` 回填；若首次没取到，会重新调用
  `GetConnection` 查询。填完仍需用户点保存（或配对）才生效。
- 读不到主机名时显示明确错误，不静默失败。

手验：清空节点名 → 点「↺ 恢复系统名称」→ 输入框出现当前主机名 →
点保存 → 重新读取，节点名持久化。

## 7. 品牌 / 角色文案 / 首帧门（#18·#21·#22）

文件：`ui/pages/index/index.uvue`、`cmd/talon-ui/main.go`、
`ui/components/PageHubLogs.uvue`、`ui/components/PageHubUpdate.uvue`。

- OS 窗口标题：node → `Talon 节点`，hub → `Talon Hub`（`windowTitle(role)`）。
  应用内顶栏同步为这两个标题；侧栏品牌副标题 node →「节点」、hub →「Hub」。
- 侧栏底部继续使用 `{{ versionLabel }} · {{ roleLabel }}`，hub 为 `· Hub`。
- Hub 日志空态：前端把后端共用文案「启动节点后这里会自动出现」改写为
  「Hub 启动后这里会自动出现」；空消息回退也是 Hub 文案。
- Hub 更新结果：「节点重启」→「Hub 重启」；确认弹窗「重启节点进程」→
  「重启 Hub 进程」。
- 首帧角色门：`roleReady=false` 时只渲染灰块骨架，不渲染导航；`Role()`
  返回后才放行，避免 hub 窗口先闪 node 六页。

手验：分别以 `--role node` / `--role hub` 打开窗口，看系统标题、顶栏、
侧栏品牌和底部 `· Node` / `· Hub`。hub 角色停掉日志文件后进日志页，
空态应为 Hub 文案。hub 更新页执行/确认处应说「Hub 重启」。从托盘冷开
hub 窗口，首帧应是骨架而不是 node 导航。

## 纯函数与测试

新增：

- `ui/lib/hubModel.ts`：`nodeActions`、`splitCounts`、`relativeTime`、
  `hubLogEmptyText`、`overviewHasProblem`。
- `ui/lib/hubModel.test.mjs`：8 个 `node:test` 用例（动作矩阵全覆盖、
  local 全部禁用、未知状态、统计互斥、异常计数钳制、相对时间、日志角色
  文案、概览故障判定）。
- `cmd/talon-ui/window_title_test.go`：窗口标题随角色变。

测试命令（本会话实测通过）：

```bash
node --check ui/lib/hubModel.ts
node ui/lib/hubModel.test.mjs
```

```bash
export PATH="/c/Programs/go/bin:$PATH"
export GOCACHE="C:/Projects/talon/.gocache"
go build ./...
go vet ./...
go test ./... -count=1
```

说明：`node --test` 在本沙箱会因 `spawn EPERM`（命名管道限制）失败，所以
测试文件按 `node ui/lib/hubModel.test.mjs` 直接运行，`node:test` 在进程内执行。

另外用 HBuilderX 自带 `@vue/compiler-sfc` 对改过的 6 个 `.uvue` 做了
template 解析（无错误），并抽取全部 `.uvue` 的 `<script>` 用 `node --check`
检查通过。未运行 HBuilderX `publish web` / `wails build`，构建产物与真机
交互由主 agent 验收。
