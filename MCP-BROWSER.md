# talon_browser（MCP → browser.cdp）

MCP 出口新增 `talon_browser`，参数形状对齐 OpenClaw 的
`browser action=... kind=... ref=...`，内部映射到节点侧 `browser.cdp` 的
七个原语。工具放在 `talon_computer` 之后，catalog 现在是 12 个工具。

- `internal/mcp/catalog.go`：工具名、描述、`inputSchema`。
- `internal/mcp/tools.go`：`execute` 分发；`toolBrowser` 及截图/错误辅助函数。

## 参数 → hub params

所有请求固定发到 hub 的 `browser.cdp` action；`endpoint` / `target_id`
只在调用方给出时附带（空串省略），默认值由节点侧决定：
endpoint 默认 `http://127.0.0.1:9222`，target 默认第一个 page。

| MCP action | 必填参数 | 发给 hub 的 params |
|---|---|---|
| `tabs` / `list` | — | `{"op":"targets", endpoint?, target_id?}` |
| `open` / `navigate` | `url` | `{"op":"navigate","url":..., endpoint?, target_id?}` |
| `snapshot` | — | `{"op":"snapshot", max_chars?, endpoint?, target_id?}` |
| `screenshot` | — | `{"op":"screenshot", format?, quality?, endpoint?, target_id?}` |
| `evaluate` | `expression` | `{"op":"evaluate","expression":..., endpoint?, target_id?}` |
| `act` + `kind=click` | `ref` | `{"op":"click","ref":"...", endpoint?, target_id?}` |
| `act` + `kind=type` | `ref` + `text` | `{"op":"type","ref":"...","text":..., endpoint?, target_id?}` |

细节：

- `action` / `kind` 大小写不敏感；`list` 与 `open` 是别名。
- `ref` 无论调用方传字符串还是数字，统一转成字符串再发。
- `screenshot` 的 `format` 默认 `png`，只接受 `png` / `jpeg`；
  `quality` 仅在调用方给出时透传，合法范围 1–100。
- `max_chars` 仅 `snapshot` 使用，必须 `>= 0`；0 表示让节点用默认值。
- 以下情况在 MCP 层直接返回 `isError: true` / `INVALID_PARAMS`，
  **不会发请求到 hub**：未知 `action`、`act` 缺/未知 `kind`、缺 `ref`、
  `kind=type` 缺 `text`、`open`/`navigate` 缺 `url`、`evaluate` 缺
  `expression`、`format`/`quality`/`max_chars` 不合法、参数类型不对。

## 返回形态

### 普通 action（tabs / open / navigate / snapshot / evaluate / click / type）

走 `invokeResponse` / `invokeOutput` 那套：

```json
{
  "content": [{ "type": "text", "text": "<节点返回的 JSON>" }],
  "structuredContent": { "...": "节点返回的对象" },
  "isError": false
}
```

节点返回的不是 JSON 对象时，`text` 原样透传，`structuredContent` 为空对象。

### screenshot

参照 `talon_screenshot`，返回两条 content：

```json
{
  "content": [
    { "type": "image", "data": "<base64>", "mimeType": "image/png" },
    { "type": "text", "text": "1280x720 54321" }
  ],
  "structuredContent": {
    "width": 1280, "height": 720, "format": "png", "bytes": 54321
  },
  "isError": false
}
```

- jpeg 的 `mimeType` 为 `image/jpeg`。
- `bytes` 优先用节点返回的 `bytes`，没有就按 base64 解码后的长度算。
- `width` / `height` 优先用节点字段；没有就从 PNG IHDR / JPEG SOF 头解析，
  解析不出来时是 `0x0`（text 仍带字节数）。
- 不落盘、不二次编码，base64 原样交给 MCP 客户端。

### 失败

- 传输错误 → 现有 `hubErrorResult`（如 `HUB_UNREACHABLE` / `UNAUTHORIZED`）。
- `exit_code != 0` → 现有 `execFailureResult`（`isError: true`，
  `structuredContent.code` 按现有约定提取）。
- `exit_code == 0` 但顶层 `ok=false` → `browserFailure`，同样走
  `isError: true` + `structuredContent.code`，不会变成 JSON-RPC error。
- MCP 层参数错误 → `s.invalidParams`，`structuredContent.code =
  INVALID_PARAMS`。

## 没覆盖 / 需要真机确认的边界

- **不启动、不关闭浏览器**：工具只连已有调试端口；端口不通会得到节点的
  `CDP_UNREACHABLE`，不会代启 Chrome。
- 只暴露节点侧已有的七个原语；`hover` / `drag` / `select` / `pdf` /
  `cookies` / `batch` / `wait --text` 等编排不在本工具内，需要调用方用
  snapshot + evaluate / act 组合。
- `ref` 的生命周期完全由页面决定：来自某次 snapshot 的
  `backendDOMNodeId` 只在该页面当前文档内有效；导航后旧 ref 可能失效，
  需要重新 snapshot。工具不缓存 ref，也不做失效重试。
- 不处理跨 frame / shadow DOM 编排；iframe 内元素需要先选中对应目标，
  当前工具只把 `target_id` 原样传给节点。
- 默认目标由节点选第一个 page；多标签页场景需要调用方自己从
  `tabs` 结果里取 `id` 并传 `target_id`。
- 截图不设 MCP 层大小上限；大页面截图的耗时和体积由节点/hub 传输层与
  `--max-output` 兜底。极端大图可能在 hub/客户端侧被截断或拒绝。
- PNG/JPEG 尺寸解析只覆盖标准头部；截断或非标准图片会显示 `0x0`，
  但图片 data 仍会返回。
- 节点的 `BAD_PARAMS`（例如 ref 不是正整数、text 为空）仍可能出现在
  hub 失败里；MCP 层只做“参数存在/类型/枚举”的校验，不复刻节点侧的
  正整数解析。
- 没有对真实浏览器做 MCP 端到端联调；契约测试用假 hub 验证映射与返回
  形态，节点侧 `browser.cdp` 由 `internal/executor/browser_contract_test.go`
  覆盖。
