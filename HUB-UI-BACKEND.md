# HUB-UI-BACKEND — 当前 hub 管理面后端状态

> 说明：会话期间仓库的契约文件由 `internal/ui/hub_contract_test.go`（九个 `Core` 方法）
> 被替换为 `internal/ui/hub_config_contract_test.go`（`Hub.SaveHubConfig`），任务文件也更新为
> `TASK-HUB-STAGE-A.md`。本文件按**当前实际契约**记录交付；详细说明见 `HUB-STAGE-A.md`。

## 一句话

hub 管理面后端沿用既有 `internal/ui.Hub` API，本轮补齐了配置落盘（`Hub.SaveHubConfig` +
`config.SaveHubSettings`，端口只读、空值不改、未知键保留）和 Wails 壳的九个 hub 转发绑定。

## 取舍

- 端口只读：只允许提交与 `config.toml` 中 `port` 相同的值；改端口必须 `--port` + 重启。
- 空值语义：阈值/窗口/封禁时长为空 = 保留原值；`TrustedProxies` 为 nil = 保留，空切片 = 清空；
  `PublicURL` 空串 = 删除 `public_url` 键。
- 配置写入按行替换/追加，不重建文件，因此 `node_token` / `hub` / `token` / `name` / `node_id` /
  `pair_code`、未知键、空行和注释都不会被吃掉；受管键被更新时该行的行尾注释会丢。
- `Hub.GetHubConfig` 保留既有明文 `Token`（现有前端「显示」流程依赖），同时提供 `TokenMask`；
  `HubToken()` 不绑定到 Wails，避免多开明文出口。

## 未覆盖分支

- `FailWindow` / `Lockout` 的格式校验不在后端，由配置页前端负责。
- 多行 TOML 数组不是本包支持的写法；`trusted_proxies` 按单行数组处理。
- 文件里没有 `port` 时以 18790 作为比较基准，但保存不会新增 `port` 行。

## 验证

```bash
go build ./...
go vet ./internal/ui/ ./internal/config/ ./cmd/talon-ui/
go test ./internal/ui/ -run 'TestSaveHubConfig' -v
go test ./internal/ui/ ./internal/config/
go build ./cmd/talon-ui
go test ./...
```

全部通过。
