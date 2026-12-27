# 配对码（二期 ①）

## 状态

后端已完成并验收：hub 侧生成码、node 用码接入、自动批准、换发专属令牌并持久化。

## 接口

见 `PROTOCOL.md` 3.5 节与第 6 节：

```
POST /pair/code                 → {"code":"7F3A-9C2E","expires_at":...}
talon node --pair XXXX-XXXX     → 握手头 X-Talon-Pair
talon pair --data-dir <hub>     → 本地运维：直接打印一个码
welcome 帧                       → 增加 "node_token":"tln_p_xxx"
```

## 实现要点

| 点 | 做法 |
|---|---|
| 码格式 | 8 位十六进制大写 `XXXX-XXXX`，10 分钟过期，一次性 |
| 上限 | 同时最多 8 个未使用码，超出淘汰最早的 |
| 自动批准 | 用码接入的节点直接 `approved`，跳过人工批准 |
| 专属 token | `tln_p_` + 32 字节随机；hub 只存 SHA-256，按 node_id 持久化在 `data/hub.json` |
| 重启存活 | hub 重启后 hash 仍在，专属 token 继续有效 |
| 重新配对 | 覆盖旧 token，旧的立即失效 |
| 兼容 | 共享 `node_token` 照旧可用；管理 API 仍只认共享 token |
| 安全 | 错误码不透露原因，失败计入现有封禁；码本身不写日志 |

改动文件：`cmd/talon/{main.go,pair.go}`、`internal/config/config.go`、`internal/hub/{api.go,hub.go,pair.go,store.go}`、`internal/node/node.go`、`internal/protocol/protocol.go`（welcome 加字段）。

## 验收

`scripts/verify/verify-pair.py`（随机端口 + 临时目录）：

```
11/11 通过  ALL PASS
  ✓ POST /pair/code、TTL 600s
  ✓ 配对码接入 → 自动 approved
  ✓ node 落到 config.toml 的 tln_p_ token（长度 49）
  ✓ hub.json 里没有明文 token（只有 hash）
  ✓ 同一个码第二次被拒
  ✓ hub 重启后专属 token 仍可连
  ✓ 共享 token 仍可连
```

生产冒烟（连 18790）：生成码 → 临时 node 接入 → 自动批准 → 清理测试节点，`5/5 ALL PASS`。

回归：`scripts/verify/verify.py` 21/21、`scripts/verify/verify-pty.py` 13/13、`scripts/verify/verify-proc.py` 14/14、`scripts/verify/verify-computer.py` 12/12。

## 尚未覆盖

无。node UI 连接页的配对码入口已补上（`TASK-UI-PAIR.md`），真实窗口验收见 [`BLOCKED-UI-PAIR.md`](BLOCKED-UI-PAIR.md) 顶部的「已解除」说明与 `docs/ui/node-pair-success-20261205.png`。
