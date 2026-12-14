# HUB-STAGE-C：节点标签编辑 + 审计日志

第六期 6.2 / 6.3 实现记录。后端接口、测试文件与禁区均未改动，只做了 UI 侧封装和页面入口。

## 改动文件

| 文件 | 改动 |
|---|---|
| `internal/ui/hub.go` | 末尾追加 `HubAuditEntry`、`HubAuditList`、私有映射结构 `hubAuditRecord`，以及 `GetAudit`、`PatchNodeTags` |
| `cmd/talon-ui/app.go` | 追加 `GetAudit`、`PatchNodeTags` 两个 Wails 绑定转发 |
| `ui/components/PageHubNodes.uvue` | 非 `local` 行新增「标签」按钮、行内标签编辑框、保存/取消、拆分去重逻辑 |
| `ui/components/PageHubLogs.uvue` | 新增「服务日志 / 审计日志」tab、审计筛选、审计列表与空态 |
| `HUB-STAGE-C.md` | 本文件 |

未修改 `internal/ui/hub_extra_contract_test.go`、`hub_test.go` 或任何测试文件；未改 `internal/hub/`、`cmd/talon/`、node 侧六页组件。

## 后端封装

### `GetAudit(limit, host, action)`

- `limit <= 0` 时取 100；调用方传多少就发多少，不在前端放大，最终由 hub 的 `/audit` 封顶 1000。
- 查询串由 `url.Values` 生成：`limit` 始终带；`host` / `action` 仅在 `TrimSpace` 后非空时带。
- 请求复用 `h.apiRequest`，因此自动带 `Authorization: Bearer <config.toml 的 node_token>`。
- hub 不可达、无 token、HTTP 非 2xx、JSON 非法都返回 `Running=false` + 人话 `Message`，`Entries` 始终是非 nil 空切片，不返回 error。
- `TimeLabel = time.Unix(ts, 0).Format("2006-01-02 15:04:05")`，即本地时间；其余字段按 hub 的 snake_case 字段映射到 camelCase JSON。
- 默认 `Limit/Host/Action` 回填实际请求值，页面可以直接展示当前筛选。

### `PatchNodeTags(id, tags)`

- `PATCH /nodes/{id}`，路径段用 `url.PathEscape`。
- body 固定为 `{"tags":[...]}`：`nil` 也归一成空切片，保证 `"tags":[]` 显式出现，表示清空；从不发送 `name` 或 `disabled_caps`。
- 请求复用 `h.apiRequest`，自动带 bearer token。
- 404/403 等非 2xx 返回 `OK=false`：先用 `friendlyHubError(decodeHubAPIError(...))` 得到面向用户的中文提示，再追加后端原始 `CODE: message`（若尚未包含），所以 `NODE_OFFLINE: node not found: ...` 这类信息不会丢。
- 成功返回 `OK=true`，`Message` 为「已更新节点 <id> 的标签。」。

## 前端：节点标签编辑

- `local` / `builtin` 行不显示「标签」按钮；其余行在操作区显示。
- 点击后在该行下方展开编辑区：`input` 预填 `node.tags.join('，')`，旁边「保存」「取消」。编辑态由 `editingTagsId` 单值控制，同一时刻最多一行展开；点另一行的「标签」会直接切过去。
- 标签拆分规则：`String(raw).split(/[,，]/)` → 每段 `trim()` → 去空字符串 → 按首次出现顺序去重（`indexOf` 判重），中英文逗号都支持，空输入得到 `[]`（清空）。
- 保存调用 `PatchNodeTags(id, tagsArray)`。成功：收起输入框、写入成功提示、重新 `ListNodes` 刷新列表。失败：保留输入框，原样显示后端 `message`（操作提示区），不刷新列表。
- 保存中禁用保存/取消，避免连点；节点审批/移除正在执行时不允许开始编辑或保存标签。

## 前端：审计 tab

- 页面顶部两个 tab：「服务日志」「审计日志」，`activeTab` 默认 `service`；服务日志原有行为保持不变（含打开日志文件夹）。
- 首次切到审计 tab 时请求 `GetAudit(100, host, action)`，host/action 初始为空字符串；结果直接按后端倒序渲染，不再排序。
- 审计筛选：host、action 两个 `input` + 「刷新」按钮。刷新时取当前输入值并 `trim()`，作为第 2/3 个参数传给 `GetAudit`；空值不参与后端查询条件。页头「刷新」在审计 tab 下走同一套筛选请求。
- 列：时间 / 会话 / 主机 / 动作 / 耗时(ms) / 退出码；退出码非 0 使用警示色 `#FBBF24`。
- `running=false` 显示中性的空态和 `message`，不使用 `result-error`；只有 Wails 调用本身抛异常才走红色错误块。
- `running=true` 且无记录时显示「还没有审计记录」；有筛选时补一句可清空筛选的提示。

## 没做到 / 特殊分支

没有遗留未实现项。几个明确的设计取舍：

- 审计没有做分页，固定请求最近 100 条，符合本轮「GetAudit(100, ...)」的约定；hub 端仍可自行封顶 1000。
- 标签编辑只支持 tags，不提供名称（`name`）或禁用能力（`disabled_caps`）编辑，避免顺手改动其他字段。
- 切换回服务日志不会丢弃审计筛选输入；再次进入审计 tab 时若无成功加载过会重新请求，否则保留上次结果，点「刷新」按当前筛选重查。
- 未运行 HBuilderX / npm / wails build，前端产物留给主 agent 构建。

## 自测结果

```text
go build ./...                                            PASS
go vet ./internal/ui/ ./cmd/talon-ui/                     PASS
go test ./internal/ui/ -run 'TestGetAudit|TestPatchNodeTags' -v
  TestGetAuditMapsEntries                                 PASS
  TestGetAuditPassesFilters                               PASS
  TestGetAuditHubDown                                     PASS
  TestPatchNodeTagsSendsPatch                             PASS
  TestPatchNodeTagsEmptyClears                            PASS
  TestPatchNodeTagsSurfacesError                          PASS
go test ./internal/ui/ ./cmd/talon-ui/                    PASS（现有测试全绿）
gofmt -l internal/ui/hub.go cmd/talon-ui/app.go            无输出
```

前端静态自检（两个改动页面）：

```text
PageHubNodes.uvue  template=1 script=1  无 div/span/table  callHost: ApproveNode,ListNodes,PatchNodeTags,RejectNode,RemoveNode
PageHubLogs.uvue   template=1 script=1  无 div/span/table  callHost: GetAudit,GetLogs,OpenLogFolder
```

`PatchNodeTags`、`GetAudit` 均在 `cmd/talon-ui/app.go` 中有对应绑定；未引入新依赖，未留下 `tmp/`。
