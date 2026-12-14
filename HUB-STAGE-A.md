# HUB-STAGE-A — hub 配置保存与 Wails 绑定

## 实现了什么

- `internal/ui/hub.go`：追加 `(*Hub).SaveHubConfig(cfg HubConfig) SaveResult`（委托给 `(*Core).SaveHubConfig`），并在 `HubConfig` 上补充 `TokenMask` / `PublicURL`，使配置页能读到掩码令牌和公开地址。端口只读：`cfg.Port` 与 `config.toml` 里的 `port`（缺省 18790）不一致时直接拒绝，消息说明「改端口要改 `--port` 并重启 hub，界面只做展示」。
- `internal/config/config.go`：新增 `SaveHubSettings(dataDir, Values) error`，只更新 hub 段可选键（`port` / `fail_threshold` / `fail_window` / `lockout` / `trusted_proxies` / `public_url`），按行替换/追加，其它行原样保留。原有 `Load` / `SaveNode` / `SaveHub` 语义未改。
- `cmd/talon-ui/app.go`：`App` 增加 `hub *ui.Hub`，`newApp` 用 `ui.NewHub(core)` 初始化，并追加九个 hub 转发方法：`GetHubOverview` / `ListNodes` / `ApproveNode` / `RejectNode` / `RemoveNode` / `GetHubConfig` / `SaveHubConfig` / `ResetHubToken` / `StartHub`。`HubToken()` 不绑定，避免多开一个明文令牌出口。

## 空值与未知键

- `FailThreshold == 0`、`FailWindow == ""`、`Lockout == ""`：视为「不改」，对应行完全不重写（连行尾注释也能保住）。
- `TrustedProxies == nil`：不改；非 nil 的空切片写 `trusted_proxies = []`，用于清空白名单。
- `PublicURL == ""`：删除已有的 `public_url` 行（不是写空串）；非空则覆盖或追加。
- `port` 永远只传 `config.toml` 里已有的值；文件没有 `port` 时不新增，保持「端口只读」。
- `node_token` / `hub` / `token` / `name` / `node_id` / `pair_code`、本包不认识的键（如 `custom_key`）、空行和注释都按原文本保留。

## 取舍与未覆盖分支

- `Hub.GetHubConfig` 仍保留既有的明文 `Token` 字段（现有前端「显示」流程依赖它），同时新增 `TokenMask`。`TokenMask` 对超长令牌走 `maskToken`；对 ≤10 字符的异常/短令牌额外截断，保证不会原样返回完整值。
- `SaveHubSettings` 是单行 `key = value` 的 TOML 子集写入器；若有人手写成多行数组，`trusted_proxies` 不会按整体替换，只会命中同名首行。本仓库自己生成的配置始终是单行数组。
- 更新某个受管键时会整行替换，因此该行的行尾注释会丢失；未受管的行和注释不受影响。
- `FailWindow` / `Lockout` 的格式（如 `5m` / `15m`）不在后端校验，由配置页前端负责；`SaveHubConfig` 只做端口与空值语义。
- 端口缺省时（文件没有 `port`）以 18790 作为比较基准；若调用方提交其它值会被拒绝，仍不会写 `port`。
- 未绑定 `HubToken`，也没有新增任何令牌日志。

## 验证

```bash
go build ./...
go vet ./internal/ui/ ./internal/config/ ./cmd/talon-ui/
go test ./internal/ui/ -run 'TestSaveHubConfig' -v
go test ./internal/ui/ ./internal/config/
go build ./cmd/talon-ui
go test ./...
```

全部通过（`go test ./...` 覆盖 `cmd/talon`、`cmd/talon-ui`、`internal/config`、`internal/hub`、`internal/node`、`internal/ui` 等）。
