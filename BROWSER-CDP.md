# browser.cdp

第七期浏览器原语。通过 Chromium 的调试端口（默认 `http://127.0.0.1:9222`）按 DOM
操作页面，不走屏幕坐标，因此不受分辨率、窗口遮挡、页面滚动位置影响。

只实现七个原语，不做编排：

| op | 作用 |
|---|---|
| `targets` | 列出 `/json/list` 里的调试目标 |
| `navigate` | 导航并等 load 事件 |
| `snapshot` | 取辅助功能树（AX tree），返回可点击的 ref |
| `evaluate` | 执行 JavaScript |
| `click` | 按 ref 取盒模型中心并派发真实鼠标事件 |
| `type` | 按 ref 聚焦并插入文本 |
| `screenshot` | 页面截图（base64，不落盘） |
| `launch` | 代起一个带独立 profile 的浏览器（第二层） |
| `cookies` | 读完整 cookie 列表，包含 httpOnly（第二层） |
| `pdf` | 页面导出 PDF（第二层） |

`batch` / `wait --text` / `hover` / `drag` / `select` 仍不在本能力内，由调用方
用这些原语组合。`launch` / `cookies` / `pdf` 的细节见
[`BROWSER-CDP-L2.md`](BROWSER-CDP-L2.md)。

## 文件

- `internal/executor/browser_cdp.go`：参数、七个基础 op、cookie/pdf、AX 树
  扁平化与截断。
- `internal/executor/browser_launch.go`：`launch` 的可执行文件探测、profile
  准备、`/json/version` 轮询；`browser_launch_windows.go` /
  `browser_launch_other.go` 放平台 detached 标志。
- `internal/executor/browser_cdp_client.go`：`/json/list` 探测、目标选择、
  WebSocket JSON-RPC 传输。
- `internal/executor/executor.go`：`Run` 的 `case "browser.cdp"`，以及
  `composeCaps` 的基础能力行加入 `browser.cdp`。

零新增依赖：HTTP 用标准库，WebSocket 用 `go.mod` 里已有的
`github.com/gorilla/websocket`。

## 连接策略

1. `GET {endpoint}/json/list`，按 `type == "page"` 且
   `webSocketDebuggerUrl` 非空筛选；有 `target_id` 时按 id 精确匹配，
   匹配不到报 `CDP_NO_TARGET`。
2. 连这个**页面级** WebSocket（不是 `/devtools/browser/...`，browser 级
   连接不能直接执行 Page/Input 域命令）。
3. 每次调用重新探测、新建连接、`defer close`，不维护跨调用连接、target
   id、ref 或任何页面状态。`ref` 是 `backendDOMNodeId`，只在该页面当前
   生命周期内有效。
4. JSON-RPC：`{"id":N,"method":...,"params":...}`，读到 `id` 匹配的
   `result` / `error` 为止；等待期间读到的无 `id` 事件帧先缓存，供
   `navigate` 消费。
5. HTTP 探测失败（连接错误、非 200、响应不是目标数组）、WebSocket
   dial 失败、传输中断，统一包成 `CDP_UNREACHABLE`。

超时：HTTP 探测 10s，dial 10s，单条命令 20s（均受调用方 context 的
更短 deadline 约束）。`navigate` 等 `Page.loadEventFired` 最多 15s。

## 七个 op 的实现要点

### targets

只读 `/json/list`，不开 WebSocket。返回原列表的 `id` / `url` /
`title` / `type`，**不过滤 type**：`/json/list` 本来就可能同时包含
page、service worker、iframe，带上 `type` 让调用方自己挑。真正建立连接
的 op 才强制 `type == "page"`。`/json/list` 返回 `null` 时输出空数组而
不是 `null`。

### navigate

1. `Page.enable`（必须，否则收不到 load 事件）。
2. 清掉 `Page.enable` 期间缓存的事件，避免把上一次加载的
   `Page.loadEventFired` 当成本次。
3. `Page.navigate{url}`。结果里的 `errorText`（DNS 失败、被取消等）按
   `CDP_ERROR` 返回。
4. 等 `Page.loadEventFired`，最多 15s。**超时不报错**：关闭已失效的
   WebSocket（读超时后 gorilla 连接不可复用），重新探测并连一次，尽力取
   title 和当前 URL；重连也失败时直接返回请求的 URL 和空 title。
5. `title` 用 `Runtime.evaluate("document.title")`，失败给空串。
6. `url` 优先用 `Page.getFrameTree` 里的 `frame.url`（能反映重定向），
   取不到退回请求的 `url`。

### snapshot

1. `Accessibility.getFullAXTree`。
2. 丢弃 `ignored: true` 的节点；丢弃 `role` 为 `""` / `generic` /
   `none` / `InlineTextBox` 的节点。
3. 被丢弃节点的子节点**提升**到最近的保留祖先（深度不增加），否则表单
   标签、按钮文字这类常挂在 `generic` 容器里的内容会整片消失。
4. 按 `childIds` 做深度优先遍历；没有父节点的节点当根；服务端
   `childIds` 不完整时，最后把未访问节点当根兜底。带环/重复 nodeId 的
   情况用 visited 集合防死循环。
5. `nodes[]` 字段：`ref` = `backendDOMNodeId`（0 时省略）、`role` /
   `name` / `value` 分别取 AX 节点的 `role.value` / `name.value` /
   `value.value`。非字符串值（数字、布尔、对象）转成字符串。
6. `text` 是缩进两格的文本树，每行 `role "name" [ref=123]`；`name` 用
   Go 的 `strconv.Quote`，引号/换行会被安全转义。
7. `max_chars` 默认 8000，按 **rune** 截断 `text`（不切坏中文/emoji）
   并置 `truncated: true`。`nodes[]` 不截断，保证所有 ref 仍可点击。
8. `url` 取 `/json/list` 中目标的 URL；`title` 优先用页面
   `document.title`，取不到时退回目标元数据里的 title。

### evaluate

`Runtime.evaluate` 固定带四个参数：`expression` 原样传、`returnByValue:
true`、`awaitPromise: true`、`userGesture: true`。后三个缺一不可：
- 缺 `returnByValue` 只能拿到 remote object 引用；
- 缺 `awaitPromise` 拿不到 async 结果；
- 缺 `userGesture` 点击类副作用会被浏览器当作非用户手势拦下。

返回值取 `result.result.value` / `result.result.type`。`exceptionDetails`
非空时报 `CDP_ERROR`，描述优先取 `exceptionDetails.exception.description`，
其次 `text`，再其次 `exception.value`，最后是原始 JSON。值为 `undefined`
时输出 `{"value":null,"type":"undefined"}`。

### click

1. `ref` 解析成正整数（接受 JSON 字符串 `"123"` 和数字 `123`；非整数、
   0、负数报 `BAD_PARAMS`）。
2. `DOM.getBoxModel{backendNodeId}`，取 `model.content` 前 8 个数字
   （四角 `x1,y1,...,x4,y4`）。
3. 用四角的外接矩形算中心 `cx,cy`（比只平均顶点更抗旋转/斜切）。
4. 依次发 `Input.dispatchMouseEvent`：
   `mousePressed`、`mouseReleased`，均为 `button:"left"`、
   `clickCount:1`。

不使用 `Runtime.evaluate` 里的 `el.click()`：那是 `isTrusted:false` 的
合成事件，密码管理器和部分前端框架会忽略。

### type

1. `ref` 同样解析为正整数；`text` 必填（空串报 `BAD_PARAMS`）。
2. `DOM.focus{backendNodeId}`。
3. 失败时退回 `DOM.resolveNode{backendNodeId}` 取 `object.objectId`，
   再 `Runtime.callFunctionOn` 执行 `function(){ this.focus(); }`。
4. `Input.insertText{text}`。走真实输入管线，会触发
   `beforeinput` / `input`；不改 `el.value`。

`text_len` 是文本的 **rune 数**（`"你好"` 为 2），不是 UTF-8 字节数。

### screenshot

`Page.captureScreenshot`：
- `format` 默认 `png`，只接受 `png` / `jpeg`（大小写不敏感），其他值
  `BAD_PARAMS`；
- 只有 `jpeg` 才带 `quality`，默认 80，合法范围 1–100；png 不带该字段；
- 返回 `data` 原样（base64 字符串），不写盘、不做二次编码。

## 错误码

错误串一定以码开头，`jsonResult` 写成 `{"error":"..."}`：

| 码 | 场景 |
|---|---|
| `CDP_UNREACHABLE` | `/json/list` 探测失败（连接错误、非 200、非目标数组）、WebSocket dial/读写出错、命令超时 |
| `CDP_NO_TARGET` | 没有 `type == "page"` 且带 `webSocketDebuggerUrl` 的目标；`target_id` 未匹配到这样的目标 |
| `CDP_ERROR` | CDP 响应带 `error` 字段；`Runtime.evaluate` 的 `exceptionDetails` 非空；`Page.navigate` 返回 `errorText`；CDP 结果结构不合法 |
| `BAD_PARAMS` | 未知 op、必填字段缺失（url / expression / ref / text）、ref 不是正整数、screenshot 的 format/quality 不合法、launch 端口越界、cookies 的 urls 无 host、params 不是合法 JSON |
| `CDP_LAUNCH_FAILED` | launch 找不到可执行文件、profile 创建失败、进程非零退出或 10s 内 `/json/version` 不就绪 |

示例：

```
CDP_UNREACHABLE: GET http://127.0.0.1:9222/json/list: Get "http://127.0.0.1:9222/json/list": dial tcp 127.0.0.1:9222: connectex: No connection could be made because the target machine actively refused it.
CDP_NO_TARGET: no page target with webSocketDebuggerUrl in /json/list
CDP_ERROR: DOM.getBoxModel: Could not find node with given id
BAD_PARAMS: ref must be a positive integer, got "abc"
```

## 覆盖情况

契约测试（`internal/executor/browser_contract_test.go`）覆盖：targets 列表、
navigate 走 `Page.navigate`、evaluate 三个布尔参数、click 盒模型中心与
按下/抬起、type 先聚焦再插入、screenshot base64、snapshot 的 ref、三类
失败（不可达 / 无 page 目标 / 未知 op）。

实现过程中额外自测过、但**没有留在仓库里**的分支：

- snapshot 对 `ignored` / `generic` / `InlineTextBox` 的过滤与子节点提升；
- `max_chars` 按 rune 截断且 `truncated: true`；
- `exceptionDetails` 的 `CDP_ERROR` 与描述提取；
- `type` 在 `DOM.focus` 失败时退回 `DOM.resolveNode` +
  `Runtime.callFunctionOn`；
- jpeg 默认 quality=80、png 不带 quality、未知 format 的 `BAD_PARAMS`；
- navigate 的 title 提取与 `Page.navigate` 的 CDP error。

**未覆盖 / 需要真机确认**：

- 真实 Chromium 上 `Page.loadEventFired` 超时后的重连降级路径（契约测试的
  假服务端总是立即推事件）。逻辑上超时后关闭旧连接、重新探测、尽力取
  title/URL；重连失败时返回请求 URL + 空 title，不报错。
- 真实页面上的 `DOM.getBoxModel` 对 iframe / shadow DOM / 零尺寸元素的
  行为。iframe 内元素需要先拿到对应 frame 的目标，本能力不做跨 frame
  编排；零尺寸元素 Chrome 会返回错误，按 `CDP_ERROR` 透出。
- 真实 Chrome 的 `Page.captureScreenshot` 大页面耗时与体积；能力本身
  不设额外大小上限，由 node/hub 的传输层限制兜底。
- `targets` 对非 page 目标（service worker、iframe）只做列示，不做连接；
  按 type 选择目标由调用方负责。
- `type` 对 contenteditable / 富文本的行为只依赖 `Input.insertText`，未做
  逐字符 key 事件；需要快捷键或组合键的场景不属于本能力。
- Windows 之外平台的实机联调（代码本身无平台分支，已交叉编译
  linux/amd64、darwin 的 executor 包）。
