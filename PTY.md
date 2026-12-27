# PTY 交互式会话（⑧a）

## 状态

已完成并验收。Windows 走 ConPTY，非 Windows 走管道近似实现。

## 接口

见 `PROTOCOL.md` 第 5.5 节与第 6 节 `/exec/*`：

```
POST /exec/start        {"host","action","params":{"pty":true},"timeout_ms":0}
GET  /exec/{id}/log?offset=
POST /exec/{id}/input   {"data":"<base64>"}
POST /exec/{id}/signal  {"signal":"TERM"|"KILL"}
```

WS 帧复用 `exec.input`（`{type,id,data(base64)}`），node 侧新增处理。

## 实现要点

| 点 | 做法 |
|---|---|
| ConPTY | `pty_windows.go` 直调 `golang.org/x/sys/windows`（`CreatePseudoConsole`），无 cgo，未加新依赖 |
| 输入时序 | `PTYInput` 在启动前创建，ConPTY 就绪后 `Bind`；早到的输入先缓冲再按序 flush，不会丢 |
| 两条路径 | `host=local` 由 hub 进程内直接写 session；远端节点走 `exec.input` 帧 |
| 注册顺序 | node 在 `exec.start` 分支里**先注册 session 再 `go handleExec`**，避免紧跟的 `exec.input` 抢跑 |
| 超时 | `params.timeout_ms<=0` = 不超时（交互）；`/exec/start` 请求级 `timeout_ms:0` 不套 `/invoke` 的 20 s 默认 |
| 保留 | 沿用 `h.execs` 的 128 条 / 64 MiB LRU，退出后仍可读日志 |

改动文件：`internal/executor/{executor.go,pty.go,pty_other.go,pty_windows.go,shell_pty.go}`、`internal/hub/{api.go,exec.go}`、`internal/node/node.go`。

## 验收

`scripts/verify/verify-pty.py`（随机端口 + 临时 data-dir，自起自清，不碰 18790 与 `C:\Programs\talon`）：

```
13/13 通过  ALL PASS
  hub 启动 / node 连上并批准
  POST /exec/start (pty) 200
  PTY banner、input 回显 verify-pty-ok
  exit → exited=true code=0
  已退出写输入 → 409 EXITED
  非 pty 写输入 → 409 NOT_PTY
  未知 exec → 404
  local 节点 PTY 输入回显
  PTY 会话 signal TERM → code=130
```

回归：`python scripts/verify/verify.py --exe …` → **21/21 ALL PASS**；`go build ./...`、`go vet ./...`、`go test ./...` 全过；Linux 交叉编译通过。

## 已知瑕疵

1. 未知 exec id 的响应状态码是 404，但错误体里的 `code` 是 `INTERNAL` 而不是 `NOT_FOUND`——语义不精确，功能不受影响，留到 ⑧b 一并收拾。
2. `pty_other.go`（非 Windows）只有管道近似实现，未在 Linux 实机验证。
