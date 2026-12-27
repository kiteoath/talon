# 后台进程托管（⑧b）

## 状态

已完成并验收。能力名 `process.manage`，一个能力覆盖四个 action。

## 接口

见 `PROTOCOL.md` 第 5.6 节：

```
process.start  → {"process_id","pid","started_at","name"}
process.list   → {"processes":[...]}
process.log    → 按字节 offset 增量，1 MiB 环形缓冲
process.kill   → TERM / KILL
```

`session` 由 hub 注入到 `params`（`executor.Run` 签名未动）。

## 实现要点

| 点 | 做法 |
|---|---|
| 孤儿兜底 | **每个进程一个 Job Object**（`KILL_ON_JOB_CLOSE`）：既能单杀整棵树，node 死时内核也会杀干净 |
| 能力映射 | `caps` 只加 `process.manage`；`checkCapability` 把 `process.*` 映射到它，禁用该能力时四个 action 一起失效 |
| session 隔离 | `start` 记录 session，`list/log/kill` 只认同 session；跨 session 一律 `process not found` |
| 上限 | 单 node 32 个并发后台进程，超出 `TOO_MANY_PROCESSES` |
| 日志 | 每进程 1 MiB 环形缓冲，退出后保留，最多 64 条已退出记录 |
| 非 Windows | 进程组 + `kill(-pgid)` 近似；孤儿保证弱于 Windows，二期再说 |

改动文件：`internal/executor/{executor.go,process.go,process_windows.go,process_other.go}`、`internal/hub/{api.go,exec.go}`。

## 验收

`scripts/verify/verify-proc.py`（随机端口 + 临时目录，自起自清）：

```
14/14 通过  ALL PASS
  start 立即返回 process_id/pid
  list 字段齐全
  log 首次有输出、增量不重复
  kill 后 running=false
  异 session list 看不到、kill 返回 not found
  同 session kill 成功
  32 上限在第 33 个触发
  杀掉 node 后子进程 PID 消失（Job Object 生效）
```

生产冒烟（连 18790）：`process.start/list/log/kill` 在远端节点全通，`18/18 ALL PASS`。

回归：`scripts/verify/verify.py` 21/21、`scripts/verify/verify-pty.py` 13/13、`go build/vet/test` 全绿、Linux 交叉编译通过。

## 一并修掉

`/exec/*` 未知 id 的错误体 `code` 从 `INTERNAL` 改为 `NOT_FOUND`（状态码本来就是 404）。

## 已知限制

1. 进程退出后再 `kill` 返回 `already_exited:true`，不算错误。
2. Linux 的孤儿保证依赖进程组，node 被 `SIGKILL` 时子进程可能存活——Windows 是本阶段目标平台。
