# 屏幕租约（二期 ③）

## 状态

已完成并验收。租约只存在 hub 内存，node 无感知。

## 接口

见 `PROTOCOL.md` 第 5.9 节：

```
POST   /lease                  {"resource":"screen","session":"main","ttl_ms":300000}
DELETE /lease/{id}?session=    → {"ok":true}
GET    /lease                  → {"leases":[...]}
```

调用 `screen.snapshot` / `computer.act` 时可带 `params.lease_id`；不带则 hub 自动发 30 秒一次性租约，**行为与加租约前完全一致**。

## 实现要点

| 点 | 做法 |
|---|---|
| 存储 | `h.leases map[string]*lease`，纯内存，hub 重启即清空 |
| 拦截点 | 只在 hub 的 `/invoke` 与 `/invoke/stream`，node 侧不知道租约存在 |
| 向后兼容 | 不带 `lease_id` 且无人持有时自动建 30 秒租约、调用结束即释放 |
| 同 session | 不互斥；重复申请幂等并续期 |
| 跨 session | 409 `LEASE_HELD`（带持有者与到期时间）；用别人的租约 409 `LEASE_INVALID` |
| TTL | 默认 300000，范围 5000~1800000，越界 400 |
| 过期 | 惰性清理，租约端点和每次受保护调用时触发 |
| 错误体 | 租约错误用嵌套结构 `{"error":{"code","message"}}`，其余 API 保持原扁平结构 |

改动文件：`internal/hub/{api.go,exec.go,hub.go,lease.go,lease_test.go}`。

## 验收

`scripts/verify/verify-lease.py`（随机端口 + 临时目录）：

```
14/14 通过  ALL PASS
  ✓ 不带 lease_id 正常执行（兼容）
  ✓ POST /lease → 201
  ✓ 他人 session → 409 LEASE_HELD
  ✓ 持有者带 lease_id → 成功
  ✓ 他人用别人租约 → 409 LEASE_INVALID
  ✓ 同 session 重复申请幂等
  ✓ TTL 4000 / 2000000 → 400
  ✓ screen.snapshot 同样受保护
  ✓ DELETE 后他人立即可用
  ✓ TTL 5000 过期后自动释放
```

生产冒烟（连 18790）：申请租约 → 他人 409 → 持有者成功 → DELETE → 他人成功。

回归：`scripts/verify/verify.py` 21/21、`scripts/verify/verify-pty.py` 13/13、`scripts/verify/verify-proc.py` 14/14、`scripts/verify/verify-computer.py` 12/12、`scripts/verify/verify-pair.py` 11/11、`scripts/verify/verify-notify.py` 9/9、`go test ./...` 全绿。

## 备注

验收脚本第一版有 6 项"失败"，是我自己解析错了：`/invoke` 在 409 时返回的是 `{"error":{"code",...}}`（没有 `output` 字段），且 `DELETE /lease` 需要带 `?session=`。改验收脚本后全过——实现本身没问题。
