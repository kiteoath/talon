# Talon 路线图（2026-12-12 重新分期）

> 前五期的口径见 `PROTOCOL.md` 与 `qynode` skill 的「工作量基线」。
> 本文只接续**还没做完的部分**，按「依赖关系 / 能否立即开工 / 有无可验证结果」重排。

## 原分期结算

| 原期 | 内容 | 结算 |
|---|---|---|
| 一期 | hub + node + 流式 exec + 6 动作 + Hermes 插件 | ✅ 完成 |
| 二期 | MCP Server + CLI | ✅ 完成（`talon exec --stream` 除外） |
| 三期 | PTY + 后台进程 | ✅ 完成 |
| 四期 | hub UI（5 页） | ⚠️ **烂尾**：自绘版 2026-12-04 做过并实测，12-10 随 dashboard 前端整体删除，Wails 版至今没有 |
| 五期 | 浏览器 CDP + `computer.act` | ⚠️ **半完成**：`computer.act` 9 项能力双平台齐；CDP 代理零实现 |
| — | 节点身份持久化 / 配对码 / notify / 屏幕租约 / 弱网 / 自更新 / Linux 平台 / 双平台托盘 / Linux `talon-ui` | ✅ 完成 |

**结论**：剩下的是「四期欠账 + 五期尾巴 + 两条移动线」。按下面三新期 + 两个待机器项收口。

## 第六期 · hub 管理面（补齐四期欠账）

**目标**：hub 有完整的图形管理入口，dashboard 删除后留下的真空补平。

**进度（2026-12-12）**：

| 步 | 内容 | 状态 |
|---|---|---|
| A1 | 后端 `Hub` 全套方法（GetHubOverview / ListNodes / Approve·Reject·RemoveNode / GetHubConfig / ResetToken / StartHub） | ✅ **早已存在**（12-11 夜里就写完了，11 个单测） |
| A2 | `SaveHubConfig` + `config.SaveHubSettings` | ✅ 完成，5 个契约测试绿 |
| A3 | Wails 壳绑定九个方法 | ✅ 完成，`wails build` 通过、绑定已生成 |
| B | 前端五个 hub 页 + `index.uvue` role 分支 | ✅ 完成（dsh 写、HBuilderX 一次编译通过） |
| C | 真机验收：概览/节点/配置/日志/更新五页渲染、配置保存写盘 | ✅ 通过（截图见 `docs/hub-role-*.png`） |
| D | **hub 托盘入口** | ✅ 代码完成：hub 菜单加「打开管理界面」（`talon-ui --role hub`），Windows 灰显规则与 node 一致；SNI 侧去掉 `Kind==Node` 限制。<br>验证：三平台编译 + vet + 测试全绿；`SystrayClass` 宿主已建立。<br>**未做**：菜单项文字的点击验证（这台 RDP 桌面上坐标/键盘注入都点不开托盘菜单），等 rcoder 回来用 SNI 的 `GetLayout` 补验 |

| 项 | 内容 | 工期 |
|---|---|---|
| 6.1 | hub 角色五页：概览 / 节点 / 配置 / 日志 / 更新（任务书 `TASK-HUB-UI-WAILS.md`、`TASK-HUB-STAGE-B.md`） | 3 天 |
| 6.2 | 标签编辑并入节点页（后端 `PATCH /nodes/{id}` 已有，前端只缺入口） | ✅ 完成：行内编辑框、中英文逗号拆分、空值清空、列表显示 tags 芯片 |
| 6.3 | 审计并入日志页做 tab（`GET /audit` 已有，支持 `host`/`action` 过滤） | ✅ 完成：服务日志 / 审计日志双 tab、host+action 筛选、退出码非 0 警示 |
| 6.4 | `talon exec --stream`（SSE 接终端流式渲染） | ✅ 完成：`readSSE` 解析器 + 5 个单测；真机验多行/stdout-stderr 分流/退出码透传/`--json` 互斥 |
| 6.5 | 文档同步：`PROTOCOL.md` 状态表陈旧项（Linux 截图/输入仍写「未实现」）、`UI-UNIAPP.md`、`README-linux.md` | ✅ 完成：`PROTOCOL.md` 能力矩阵补齐 7 项且 Linux 截图改为纯 Go X11；`UI-UNIAPP.md` 加 hub 五页表；`INSTALL.md` 加 Hub 管理界面节；`README-linux.md` 无陈旧项 |

**合计 ≈ 4.5 天。**

- **开工条件**：本机（Windows）即可开工，无外部依赖。
- **Linux 版构建**：六期末需要 rcoder（或任一 Linux 机）跑一次 `wails build -tags webkit2_41` 出 `talon-ui`。
- **验收**：① hub 角色五页字段与 `/health`、`/nodes`、`/audit` 一致；② 临时 hub 上真删一个配对节点，该 node 收 401 退出，`local` 行按钮置灰；③ 停 hub 后降级成「启动 Hub」并能一键拉起；④ `talon exec --stream` 在远端节点上真流式吐出输出。
- **非目标**：node 六页零改动；不做远程 hub 管理（只 `127.0.0.1`）。

## 第七期 · 浏览器 CDP 代理

**目标**：补上五期的尾巴，让节点能驱动本机浏览器（取 DOM、点元素、读网络），而不只是截屏 + 坐标点击。

| 项 | 内容 | 工期 |
|---|---|---|
| 7.1 | 新能力 `browser.cdp`：**连**已有的调试端口（不代启浏览器——生命周期/profile/崩溃恢复是另一摊事，留给第二层） | 2 天 |
| 7.2 | 七个原语：`targets` / `navigate` / `snapshot` / `evaluate` / `click(ref)` / `type(ref)` / `screenshot`。<br>**ref = `backendDOMNodeId`**，不用 CSS selector：selector 随页面改版失效，backendNodeId 由浏览器自己给、页面重载后自然作废——这正是 OpenClaw「refs stable within a page load」的语义。 | 1 天 |
| 7.3 | 能力声明与降级：`browser.cdp` 进全平台基础能力；端口不通 / 没有页面目标 / CDP 报错 → `CDP_UNREACHABLE` / `CDP_NO_TARGET` / `CDP_ERROR` / `BAD_PARAMS`，不 panic | 0.5 天 |
| 7.4 | 真机联调：本机 Edge 独立 profile 起调试端口，七个 op 逐个跑通 | 0.5 天 |
| 7.5 | 验收脚本 `scripts/verify/verify-cdp.py`（自起临时 Edge profile，跑完自清） | 0.5 天 |

**合计 ≈ 4 天。**

### 执行记录

| 步 | 内容 | 状态 |
|---|---|---|
| 7.1 + 7.2 | `internal/executor/browser_cdp.go`（七个原语）+ `browser_cdp_client.go`（HTTP 发现 + 页面级 WebSocket，每次调用新连接、用完即关） | ✅ 完成（dsh 写，任务书 `TASK-BROWSER-CDP.md`） |
| 7.3 | `composeCaps` 把 `browser.cdp` 放进全平台基础能力；四类错误码 `CDP_UNREACHABLE` / `CDP_NO_TARGET` / `CDP_ERROR` / `BAD_PARAMS` | ✅ 完成 |
| 契约 | `browser_contract_test.go` 11 个用例，假 CDP 服务端（HTTP `/json/list` + WebSocket JSON-RPC） | ✅ 全绿；全量 11 包不变红 |
| 7.4 | 真机联调：Edge 158 headless，独立 profile，端口 9333 | ✅ 七个 op 全通。**动作真生效**：按钮点击后状态变 `clicked-ok`、输入框里是 `你好 talon`（截图 `docs/cdp-live.png`） |
| 7.5 | `scripts/verify/verify-cdp.py` 验收脚本（自起临时 Edge profile、跑完自清） | ✅ 完成：31/31 全过（8.6 s）；已加入 `run-all-scripts/verify/verify.py`。覆盖 launch/targets/navigate/snapshot/evaluate/click/type/screenshot/cookies/pdf 十项，断言验实际效果（标题、点击后状态、输入值、PNG/PDF 魔数、httpOnly cookie） |

### 全量回归（2026-12-12，除第七期）

**脚本侧 12 个**（`run-all-scripts/verify/verify.py` 串行跑，各自起临时 hub、跑完自清）：

| 脚本 | 结果 |
|---|---|
| scripts/verify/verify.py（基础 21 项） | ✅ PASS |
| scripts/verify/verify-pty.py | ✅ PASS |
| scripts/verify/verify-proc.py | ✅ PASS |
| scripts/verify/verify-pair.py | ✅ PASS |
| scripts/verify/verify-lease.py | ✅ PASS（14/14，单跑；并发跑时偶发连接重置） |
| scripts/verify/verify-limit.py | ✅ PASS（12/12） |
| scripts/verify/verify-nodeid.py | ✅ PASS |
| scripts/verify/verify-exec-cli.py | ✅ PASS |
| scripts/verify/verify-mcp.py | ✅ PASS |
| scripts/verify/verify-linux-caps.py | ✅ PASS（29/29） |
| scripts/verify/verify-computer.py | ⚠️ 会话内预期失败（临时 node 继承受限令牌），改由真机验替代 |
| scripts/verify/verify-notify.py | ⚠️ 同上 |

**真机侧**（对生产 hub + 两个真实节点）：

| 对象 | 项数 | 结果 |
|---|---|---|
| Linux 节点 `n_ae75af5094a1`（10 能力） | 27 | ✅ 27/27：sys.info / shell.exec / fs 三件 / 截图 / computer.act / notify / process 四件 / SSE 流式 / PTY 四件 / 标签 PATCH |
| local 节点（Windows，10 能力） | 4 | ✅ 4/4：截图 186 KB、notify 返回 `bubble`、computer.act、sys.info |

**两个环境坑（不是产品问题）**：Hermes 自带 python 缺 `pillow`（截图断言全崩）与 `websockets`（限流脚本起不来），用 `uv pip install --python <hermes python>` 补上后即过。

- **开工条件**：不依赖第六期，可并行；需要 Edge（本机有）。
- **验收**：真开一个 `about:blank` → `navigate` 到本地页面 → `eval` 取 `document.title` → `click` 一个按钮触发 JS 改标题 → 再 `eval` 读到新标题。
- **非目标**：不做 Playwright 式高层封装；不做多标签会话管理；不做移动端浏览器。

## 第八期 · 移动 / 鸿蒙执行层

**目标**：把「任何 agent 操作任何机器」推到手机与鸿蒙 PC。**老爷已定后排，这里只定形状不定档期。**

| 项 | 技术路线 | 工期估计 |
|---|---|---|
| 8.1 | Android 执行层：Kotlin 原生重写（截图走 MediaProjection、注入走 AccessibilityService） | 8–10 天 |
| 8.2 | 鸿蒙执行层：ArkTS 重写（Go 官方不支持 HarmonyOS） | 8–10 天 |
| 8.3 | UI 复用：`ui/` 这套 uni-app x 直接编原生，只需补 role/能力页的原生差异 | 2 天 |

- **硬前置**：真机（各一台）+ 开发者账号；鸿蒙需 HBuilderX 4.71+ 与已注册 appid。
- **可复用**：`PROTOCOL.md`（协议）、hub 一行不改；**不可复用**：Go 执行层代码。
- **判断**：这是两条独立产品线的工作量，不该藏在「一期」里。

## 待机器项（不排期，条件满足即做）

| 项 | 缺什么 | 缺的时候怎么办 |
|---|---|---|
| Linux **arm64** 的 `talon-ui` | 一台 arm64 Linux 构建机（Wails 不能交叉编译） | arm64 节点**能跑**，只是没有设置窗口；临时按量开一台 arm64 实例编完即毁 |
| **XEmbed** 回退实测（XFCE < 4.20） | 一个旧版面板环境 | 用 `Xvfb :2` + 降级版 `xfce4-panel` 在独立 display 上验，不动桌面 |

## 建议顺序与理由

```
第六期（4.5 天） ──→ 桌面侧欠账清零
      ↓
第七期（4 天）   ──→ 能力面补齐（可与六并行）
      ↓
第八期          ──→ 等真机与决策
```

1. **先六后七**：六期是「已承诺但烂尾」的账，且验收成本低（图形界面点一遍就看得见）；七期是纯新增能力。
2. **六、七可以并行**：一个动 `internal/ui` + 前端，一个动 `internal/executor` + hub 路由，文件不重叠，能同时派两个 dsh。
3. **八期不进排期**：Android / 鸿蒙各是 8–10 天的独立产品线，混进主线会让「剩余 8.5 天」这种判断失真。
4. **两期待机器项随时可插**：不占主线工期，条件一到就做。
