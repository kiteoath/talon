# UI-FIX-3B 交付说明（批次 3B：标签、代理/TLS/自动重连）

> 范围：`AUDIT-UI.md` P1 #5（节点标签）与 P1 #6（代理 / TLS / 自动重连）。
> 未改协议版本号（仍为 `1`），未改 `executor.Run` 签名、`/nodes` 返回结构、
> hub 管理 API，未动 `cmd/talon-ui/frontend/dist/`。

## 1. 节点标签（#5）

### 配置与校验

- `internal/config/config.go`：`Values` 新增 `Tags []string`（`toml:"tags"`）。
- `internal/config/node_connection.go`：
  - `NormalizeTags`：trim、忽略空标签、按首次出现去重；超过 8 个或单项
    （按 Unicode 字符数）超过 24 个字符时返回可读错误，保存被拒绝。
  - `SaveNodeTags`：行级写入 `tags = [...]`，保留其余所有键、顺序和注释；
    空列表移除该键。UI 的标签编辑调用它即时落盘。
  - `Load` 对手写文件使用宽松清理（`CleanTags`：去空/去重，丢弃超长/超量），
    不会因为脏标签导致节点无法读取配置。
  - `SaveNode` / `SaveHub` 在整文件重写时保留已有标签；`SaveNode` 也校验调用方
    显式传入的标签列表。
- 节点侧标签历史只存在前端 `uni.getStorageSync`，不落后端。
- `ui/components/PageConnection.uvue` 节点名下方新增「标签」区块：已有标签
  chips + × 删除、「+ 添加标签」输入框（回车/逗号确认，支持粘贴逗号/换行
  分隔列表）、最多 8 个/每个最多 24 字提示、「最近用过」3–5 个快捷标签；
  增删即时调用 `SaveNodeTags` 写 `config.toml`。

### 协议与 Hub

- `internal/protocol/protocol.go`：`NodeInfo` 新增可选字段
  `Tags []string \`json:"tags,omitempty"\``（`hello.node.tags`），旧帧无此字段
  可正常解析；无标签的新节点省略该字段，帧形状与旧版一致；协议版本未变。
- `internal/node/node.go`：握手 `hello` 携带标签；`DataDir` 存在时每次握手从
  `config.toml` 重新读取，UI 修改后下一次重连即生效。
- `internal/hub/hub.go` / `store.go` / `api.go`：
  - `attachNode` 收到非空 `hello.node.tags` 后清理并写入 `NodeRecord.Tags`，
    标签发生变化时记一条 `action = "node.tags.updated"` 审计（`host` 为节点 id，
    `params_digest` 为标签列表）。
  - 旧节点不带 `tags`（nil/空）不会清空 Hub 已有标签。
  - Hub 节点页 `PATCH /nodes/{id}` 改标签仍可用，并标记为「Hub 手动修改」；
    该优先级高于节点重连上报（`tags_pinned` 随 `hub.json` 持久化）。未手动改过
    标签的节点重连可以正常更新自己的标签。
  - 删除节点 / 同机残留替换 / 身份迁移时同步清理或迁移该标记。

## 2. 代理 / TLS / 自动重连（#6）

### 配置

`internal/config/config.go` 新增并解析：

```toml
hub_proxy = ""        # 空 = 直连；"system" = 环境变量；或 http:// / socks5://
tls_mode = "strict"   # strict（默认）/ insecure / pin
tls_pin = ""          # pin 模式必填，sha256:AB:CD:...
auto_reconnect = true # 缺失时默认 true
```

- `Load` 对缺失文件/缺失键都返回 `tls_mode = "strict"`、`auto_reconnect = true`。
- `SaveConnectionOptions` 校验并只写这四个键（其余行原样保留）：非法代理协议、
  缺少主机、`pin` 模式缺指纹或指纹格式错误都会在落盘前拒绝；非 `pin` 模式清除
  旧 `tls_pin`。`SaveNode` / `SaveHub` 重写时保留这些键。
- 指纹解析 `DecodeTLSPin`：可省略 `sha256:` 前缀，忽略大小写、冒号和空白，
  要求 64 个十六进制字符（32 字节）。
- 「系统代理」存为 `hub_proxy = "system"`，**不**复用 `browser_proxy`；两者
  独立配置、独立解析。`go.mod` 已包含 `golang.org/x/net`（v0.60.0），
  `socks5://` 使用 `golang.org/x/net/proxy`，未新增依赖。

### 节点 dialer 与重连

- 新增 `internal/node/dialer.go`：`NewDialer(DialOptions)`。
  - `http://`：`websocket.Dialer.Proxy = http.ProxyURL(u)`。
  - `socks5://`：`proxy.FromURL`（支持 userinfo 认证）安装 `NetDialContext`。
  - `strict`：系统根证书 + 主机名校验；`insecure`：`InsecureSkipVerify: true`；
    `pin`：`InsecureSkipVerify: true` + `VerifyPeerCertificate` 计算叶子证书
    `cert.Raw` 的 SHA-256 并用常量时间比较 `tls_pin`。
  - `pin` 模式空指纹/格式错误在 `Run` 启动阶段直接返回错误，不静默降级。
  - 代理/TLS 错误信息不回显代理 URL、凭据或 `tls_pin`；日志只记录错误原因。
- `internal/node/node.go` 的 `Run`：
  - 先构造 dialer，启动即校验连接选项。
  - `auto_reconnect = false`：首次连接失败（以及连接结束后）立即返回错误退出，
    不再无限重试。
  - `auto_reconnect = true`（默认）：断线后按 5s → 10s → 20s → 40s → 60s
    退避，上限 60s；成功连接后重置为 5s。
- `cmd/talon/main.go` 将 `config.Values` 的标签与连接选项传入 `node.Config`；
  UI 的 `TestConnection` 也复用同一个 `NewDialer`，测试连接会走已保存的代理/TLS。

### 前端

`ui/components/PageConnection.uvue` 在 Hub 地址卡下方新增「连接选项」卡：

- 代理：直连 / 系统代理 / 自定义三段选择；自定义时显示地址输入
  （`http://127.0.0.1:7897`），支持 `http://`、`socks5://`。
- TLS：严格验证 / 允许自签 / 固定指纹三段选择；固定指纹时显示指纹输入。
- 自动重连：开关，说明「断线后按退避重试，从 5 秒起翻倍，上限 60 秒；关闭后
  首次连接失败即退出」。
- 改动即时写 `config.toml`，并提示「下次连接生效」；当前已连接（概览状态
  online/pending）时显示「立即重连」按钮，复用 `RestartService`。
- 纯函数放在 `ui/lib/connectionModel.ts`（标签拆分/合并/去重/上限/历史、
  proxy 模式映射），并补充 Node 单测。

## 3. 新建测试

- `internal/config/node_connection_test.go`：标签校验（>8、24/25 字符边界、
  空标签、重复去重）、`SaveNodeTags` 保留其他键/拒绝非法输入不落盘、
  `Load` 宽松清理、连接选项默认值、proxy/TLS 校验、pin 规范化（大小写/冒号
  不敏感）、`SaveConnectionOptions` 往返与拒绝、`SaveNode`/`SaveHub` 保留
  标签与选项、错误信息不泄露代理凭据。
- `internal/node/dialer_test.go`：代理 URL 解析与本地 HTTP 代理实测（确实收到
  CONNECT）、本地 SOCKS5 代理实测、系统代理环境变量解析、TLS 三模式、
  自签证书 + 正确/错误指纹（含大小写/无冒号格式）、缺 pin 拒绝、
  `auto_reconnect=false` 首次失败快速返回、`auto_reconnect=true` 持续重试。
- `internal/protocol/protocol_test.go`：带 `tags` 握手帧编解码、旧帧无
  `tags` 解析、空标签省略字段、协议版本仍为 1。
- `internal/hub/tags_test.go`：hello 标签写入 + `node.tags.updated` 审计、
  旧节点不带标签保留 Hub 标签、Hub 手动改标签优先、节点更新自身未手动改过的
  标签。
- `internal/ui/connection_options_test.go`：UI 绑定读写标签/连接选项、
  非法 pin 不落盘、`SaveConnection` 保留标签、`TestConnection` 使用已保存的
  TLS pin（正确指纹成功/错误指纹拒绝）。
- `ui/lib/connectionModel.test.mjs`：9 个 Node 用例（拆分、去重、上限、
  超长、删除、最近历史、历史持久化解析、proxy 模式映射）。

## 4. 自测与真机验证

已执行并通过：

```bash
go build ./...
go vet ./...
go test ./... -count=1
GOOS=linux GOARCH=amd64 go build ./...
node ui/lib/connectionModel.test.mjs
node ui/lib/00-all.test.mjs
```

另外：
- 改动后的 `PageConnection.uvue` 用 HBuilderX 自带 `@vue/compiler-sfc` 做了
  SFC 解析 + template 编译（通过），并抽取 `<script>` 做 `node --check`（通过）。
  未运行 HBuilderX `publish web` / `wails build`，未改 `frontend/dist/`，需主
  agent 重新构建前端产物。
- 真机验证（临时 data-dir + 临时端口，跑完已清理）：
  1. `config.toml` 配 `tags = ["生产", "华东"]` 启动节点，临时 hub 的
     `/nodes` 返回该节点 `tags=生产,华东`；`/audit?action=node.tags.updated`
     有 1 条记录。
  2. 本地 HTTP 代理 + 临时 hub/node：配置 `hub_proxy` 后代理收到
     `CONNECT 127.0.0.1:28793`，节点成功 `connected as ...`。
  3. 临时自签 TLS WebSocket 服务：`tls_mode = "pin"` + 错误指纹 → 节点退出，
     日志明确 `TLS 证书指纹不匹配（tls_pin）`；正确指纹 → `connected as`。
  4. `auto_reconnect = false` + 不可达 `ws://127.0.0.1:1/hub` → 约 0.2s 内退出，
     日志为 `connection ended: dial ... connection refused`，没有无限重试。
- 说明：全量测试中 `TestRunNodeStillRefusesConfiguredLoopbackHub` 在首轮并行
  负载下曾超时一次，单独及后续全量重跑均通过（与本次改动无关的时序抖动）。
