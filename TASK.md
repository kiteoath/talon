# 任务书 · Talon 阶段一（最小闭环）

## 你是谁、要做什么

你是本项目的实现方。项目叫 **Talon**：一个 Go 写的跨机器执行层。
`talon hub` 跑在服务器上管连接，`talon node` 跑在目标机器上执行命令。
本阶段只做**最小闭环**，不做 UI、不做 PTY、不做截图。

## 工作目录

```
C:\Projects\talon
```

已存在：
- `PROTOCOL.md` —— **契约，必读**。字段名、路径、错误码以它为准，不许自己发明。
- `verify.py` —— **验收脚本，禁止修改**。

## 阶段一交付物

一个能编译的 Go 项目，产出 `talon.exe`，支持两个子命令：

```
talon.exe hub  --port <int> --data-dir <path> --hub-token <string>
talon.exe node --hub <ws://host:port/hub> --token <string> --data-dir <path> --name <string>
```

实现 `PROTOCOL.md` 第 4~6 节里**这些**内容（其余可留空）：

| 必须实现 | 说明 |
|---|---|
| WS 握手 + `hello` / `welcome` / `pending` | 见协议第 4 节 |
| 心跳 `ping` / `pong` | 10s 间隔，3 次不回判离线 |
| `exec.start` / `exec.data` / `exec.exit` | 流式，stdout 分帧推送 |
| 能力：`sys.info`、`shell.exec` | 其余能力可先返回 `CAP_NOT_SUPPORTED` |
| HTTP：`/health`、`/nodes`、`/nodes/{id}`、`/nodes/{id}/approve`、`/invoke`、`/invoke/stream`(SSE) | 见协议第 6 节 |
| Bearer token 鉴权 | `/nodes` 等管理接口必须校验；`/health` 放行 |
| 节点未批准时只能收 `pending` | 批准后才可以执行 |
| 内置 `local` 节点 | hub 启动时自动注册，永远在线，允许被 `/invoke` 调用 |

**不做**：UI、配对码、SQLite（内存 + JSON 文件即可）、租约、PTY、截图、`fs.*`。

## 硬约束（违反即判失败）

0. **所有决策你自己定，不要问我问题。** 这是无人值守运行，停下来提问等于失败。
   拿不准的选择，选简单的那个，并在总结里写明你选了什么。
1. **不许修改 `verify.py`**。它是验收标准，改了就等于作弊。
2. **不许修改 `PROTOCOL.md`**。发现协议有问题，停下来报告，不要自己改。
3. **不许把测试写进生产代码**（不要在 main 里判断 `if os.Getenv("TEST")`）。
4. 依赖尽量少：`github.com/gorilla/websocket`（或 `github.com/coder/websocket`）+ 标准库即可。
5. 必须能：`go build -o talon.exe ./cmd/talon`。

## 验收方式

```bash
cd C:\Projects\talon
go build -o talon.exe ./cmd/talon
python verify.py
```

**11 项全 PASS、退出码 0 才算完成。**

`verify.py` 会自己起 hub 和 node、自己清理，不需要你手工准备环境。

## 环境

- Go 1.27.4，已装：`C:\Programs\go\bin\go.exe`（已在用户 PATH）
- `GOPROXY=https://goproxy.cn,direct` 已配好，拉依赖走国内镜像
- Python 3.14，`python` 命令可用
- 平台：Windows Server 2022，x64

## 工作方式

1. 先读 `PROTOCOL.md` 和 `verify.py`（后者能告诉你 hub 要返回什么形状的 JSON）。
2. 设计目录结构，`go mod init talon`。
3. 写代码 → `go build` → `python verify.py` → 根据失败项修 → 再跑。
4. **循环直到全绿**。
5. 跑不通就停下来，把「卡在哪一项、报什么错、你试过什么」写进 `BLOCKED.md`，然后结束。

## 结束时输出

一份简短总结，包含：
- 最终 `python verify.py` 的完整输出（贴原文）
- 目录结构
- 用到的第三方依赖
- 已知限制（哪些是硬编码的、哪些没做完）

不要粉饰。跑不通就说跑不通。