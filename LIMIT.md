# 输出与连接上限（AUDIT §1.6）

## 状态

已完成并验收。拦截全在 hub 层，node 与 executor 无感知。

## 参数

| 参数 | 默认 | 作用 |
|---|---|---|
| `--max-output-bytes` | 67108864（64 MiB） | 单次同步执行的累计输出上限（stdout+stderr 解码后字节） |
| `--max-connections` | 256 | 同时存在的已升级 WS 连接数上限 |

两者都支持 `<=0` 表示不限制。

## 行为

**输出超限**

```
HTTP 413
{"ok":false,"code":"OUTPUT_LIMIT","message":"execution output exceeded max_output_bytes",
 "detail":{"limit_bytes":67108864,"received_bytes":67112960}}
```

- 先向该执行发 `exec.signal TERM` 让 node 停下，再结束 run（`finishExec` 标记 `OUTPUT_LIMIT`）；
- `/invoke/stream` 走 SSE：`event: error` + 同一份 JSON，然后断开；
- 超限**不做截断后当成功返回**——半截输出比报错更危险。

**连接超限**

```
HTTP 503
{"ok":false,"code":"TOO_MANY_CONNECTIONS","message":"hub at max_connections",
 "detail":{"limit":256,"current":256}}
```

- 在 `websocket.Upgrade` **之前**拒绝，调用方拿到普通 503 而不是一条连上就被踢的连接；
- 检查与自增在同一把锁里，并发握手不会超卖；
- 连接结束（handler 返回）立即释放名额。

## 实现要点

| 点 | 做法 |
|---|---|
| 计数位置 | `ExecRun` 内累计解码后的字节数，`pushData` 时更新 |
| 终止 | `abortOutputLimit`：先 `signalExec(run,"TERM")`，再 `finishExec(..., "OUTPUT_LIMIT")` |
| 竞态 | 正常退出后**再查一次** `outputLimitError()`，防止输出与 exec.exit 同时到达时被当成成功 |
| 连接计数 | `Hub.wsConns` + `mu`；`acquireConn` / `releaseConn` |
| 默认值 | 64 MiB / 256，对现有测试全部无感（scripts/verify/verify.py 21/21） |

改动文件：`cmd/talon/main.go`、`internal/hub/{api.go,exec.go,hub.go,limit_test.go}`。

## 验收

`scripts/verify/verify-limit.py`（自起 4 个实例，随机端口 + exe 同级临时目录）：

```
12/12 通过  ALL PASS
  ✓ 默认实例启动（hub+node online）
  ✓ 默认参数 echo 正常
  ✓ 默认参数 4 KiB 输出不被限制
  ✓ /invoke 超限 → 413 OUTPUT_LIMIT
  ✓ detail 带 limit/received
  ✓ 超限后 hub 仍可执行
  ✓ /invoke/stream 超限 → event: error OUTPUT_LIMIT
  ✓ stream 正常输出不受影响
  ✓ 前 2 条连接成功、第 3 条 503
  ✓ 释放连接后可再连
  ✓ --max-output-bytes 0 不限制
  ✓ --max-connections 0 不限制
```

回归：`scripts/verify/verify.py` 21/21、`scripts/verify/verify-pty.py` 13/13、`scripts/verify/verify-proc.py` 14/14、
`scripts/verify/verify-lease.py` 14/14、`scripts/verify/verify-pair.py` 11/11、`go test ./...` 全绿、Linux 交叉编译通过。

生产冒烟（18790，默认参数）：hub 重启后三节点全上线，`/invoke` 返回 `PROD_OK`。

## 备注

- 验收脚本第一版把临时目录建在系统 Temp，本机目录策略让 hub 静默起不来（`/health` 一直超时）。
  项目里 `scripts/verify/verify.py` 一直是 `mkdtemp(dir=exe_dir)`，其余 6 个脚本已统一成同样做法。
- `scripts/verify/verify-computer.py` / `scripts/verify/verify-notify.py` 在 Hermes 会话里跑时，临时 node 继承受限令牌，
  GUI 用例会失败（`NOTIFY_UNAVAILABLE`、点击不生效）。生产部署（计划任务 / Highest）下
  实测通过：`notify` 返回 `bubble`，`computer.act type` 在记事本里成功写入 `HELLO123`，
  截图返回真实桌面。GUI 验收必须在生产布局下做。
