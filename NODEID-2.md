# NODEID-2：删除「同名离线候选回收」

## 结论

`migrationSourceLocked` 已收缩为**只迁移旧的主机名派生记录**，不再按 `name` 遍历离线记录兜底。
同名不同机的节点现在各登记一条记录，新机器不会继承离线旧机器的 `approved` 状态。

`PROTOCOL.md` §12 要求的派生 id 迁移路径、`rekeyNodeLocked`、配对令牌校验路径均未改动。

## 改动

| 文件 | 改动 |
|---|---|
| `internal/hub/identity.go` | 删除按 `name` 找唯一离线候选的逻辑；函数签名去掉 `name`；注释写明为什么不按 name 兜底 |
| `internal/hub/hub.go` | 唯一调用点 `h.migrationSourceLocked(name, derived, id)` → `h.migrationSourceLocked(derived, id)` |
| `internal/hub/identity_test.go` | 删除断言「离线旧记录会被回收」的旧用例，替换为「同名离线记录不得被回收」的回归用例；顺带修正在线同名用例里提到 fallback 的注释 |

没有改 `attachNode` 的 node_id 优先级、非法 id 警告、审计、`rekeyNodeLocked`，也没有改任何
`verify-*.py`（本轮未运行验收脚本）。

最终实现：

```go
// migrationSourceLocked returns the record to re-key to id: only the legacy
// hostname-derived record is ever migrated (PROTOCOL.md §12). Anything else —
// including a same-name offline record left by another machine — must be
// registered as its own identity.
//
// Do not fall back to matching by name: two machines with the same hostname are
// a legitimate scenario, so guessing by name would merge them into one record
// and could hand the newcomer the offline machine's approval.
//
// Caller must hold h.mu and must already have checked h.nodes[id] == nil.
func (h *Hub) migrationSourceLocked(derived, id string) *NodeRecord {
	if id == derived {
		return nil
	}
	return h.nodes[derived]
}
```

调用点：

```go
if id != derived && h.nodes[id] == nil {
	if source := h.migrationSourceLocked(derived, id); source != nil {
		migratedFrom = source.ID
		h.rekeyNodeLocked(migratedFrom, id)
	}
}
```

## 为什么删

原逻辑在派生 id 没有记录时，会遍历所有记录，找唯一一个同名且离线的记录并 re-key 过来。它有两处问题：

1. **违反 §12 的「同名不同机」**：两台机器 hostname 相同但 `node_id` 不同，本应是两条独立记录
   （`PROTOCOL.md` 第 409 行），原逻辑会在其中一台离线时把两条合并成一条。
2. **绕过人工批准闸门**：已批准机器离线后，另一台同名机器首次连接会接管这条 `approved` 记录，
   而它本应是 `pending`。这是安全缺口，不只是列表显示问题。

`name` 不是身份。同名不同机是合法场景，按 name 猜迁移源必然会把两台机器合并，所以这里不做任何
按 name 的兜底。除「派生 id 记录存在」外的一切情况，包括同名离线记录，都按新身份独立登记。

## 真实自测

环境：Windows，当前源码构建的 `.tmp/talon-nodeid2.exe`（测试后已删除），旧二进制
`C:/Programs/talon/talon.exe`，随机端口 56729，临时根目录
`C:/Projects/talon/.dsh-nodeid2-09110be1`（前缀 `.dsh-nodeid2-`，跑完已删除）。
探针为一次性脚本，不是 `verify-*.py`。

```
[env] exe=C:\Projects\talon\.tmp\talon-nodeid2.exe
[env] legacy=C:\Programs\talon\talon.exe
[env] root=C:\Projects\talon\.dsh-nodeid2-09110be1 port=56729
PASS  hub health  :: http://127.0.0.1:56729
PASS  hub token available  :: node_token read from config.toml

[1] same-name different-machine (A approved+offline, then B)
PASS  A registered under generated node_id  :: id=n_fa9a0c3e77ee online=True
PASS  A approved before going offline  :: status=approved
PASS  A is offline before B connects  :: online=False
PASS  B registered under its own generated node_id  :: id=n_423393c8c583 online=True
PASS  exactly two same-name records  :: count=2 ids=['n_423393c8c583', 'n_fa9a0c3e77ee']
PASS  A and B ids are distinct  :: A=n_fa9a0c3e77ee B=n_423393c8c583
PASS  A record untouched: approved and offline  :: {'id': 'n_fa9a0c3e77ee', 'name': 'same-name', 'platform': 'windows', 'online': False, 'status': 'approved', 'approved': True, 'last_seen': 1796910896, 'caps': ['sys.info', 'shell.exec', 'fs.list', 'fs.read', 'fs.write', 'process.manage', 'screen.snapshot', 'computer.act', 'notify'], 'disabled_caps': [], 'tags': [], 'stats': {'invocations': 0, 'succeeded': 0, 'failed': 0}}
PASS  B record independent: pending, not approved, online  :: {'id': 'n_423393c8c583', 'name': 'same-name', 'platform': 'windows', 'online': True, 'status': 'pending', 'approved': False, 'last_seen': 1796910896, 'caps': ['sys.info', 'shell.exec', 'fs.list', 'fs.read', 'fs.write', 'process.manage', 'screen.snapshot', 'computer.act', 'notify'], 'disabled_caps': [], 'tags': [], 'stats': {'invocations': 0, 'succeeded': 0, 'failed': 0}}
[1] /nodes:
    id=local              name=local                  status=approved  approved=True  online=True
    id=n_423393c8c583     name=same-name              status=pending   approved=False online=True
    id=n_fa9a0c3e77ee     name=same-name              status=approved  approved=True  online=False

[2] legacy binary registers derived id, new binary migrates it
PASS  old node registered under hostname-derived id  :: old_id=n_84dde814cf8d derived=n_84dde814cf8d
PASS  old derived record approved  :: status=approved
PASS  new binary got a fresh node_id and connected  :: new_id=n_e510f4374375 online=True
PASS  record re-keyed to new node_id  :: old_id=n_84dde814cf8d new_id=n_e510f4374375
PASS  migration preserved approved status  :: status=approved approved=True
PASS  old derived record is gone  :: old_id=n_84dde814cf8d present=False
[2] /nodes:
    id=local              name=local                  status=approved  approved=True  online=True
    id=n_e510f4374375     name=legacy-upgrade-node    status=approved  approved=True  online=True
    id=n_423393c8c583     name=same-name              status=pending   approved=False online=True
    id=n_fa9a0c3e77ee     name=same-name              status=approved  approved=True  online=False

[3] pairing token tln_p_ still works after node_id change
PASS  pair code issued  :: code=E139-E086
PASS  node obtained dedicated tln_p_ token  :: token_prefix=tln_p_...
PASS  pair token reconnected after node_id change  :: old_id=n_9c90baa020c4 new_id=n_aaaabbbbcccc online=True
[3] /nodes:
    id=local              name=local                  status=approved  approved=True  online=True
    id=n_e510f4374375     name=legacy-upgrade-node    status=approved  approved=True  online=True
    id=n_9c90baa020c4     name=pair-node              status=approved  approved=True  online=False
    id=n_aaaabbbbcccc     name=pair-node              status=pending   approved=False online=True
    id=n_423393c8c583     name=same-name              status=pending   approved=False online=True
    id=n_fa9a0c3e77ee     name=same-name              status=approved  approved=True  online=False

[result] ALL PASS
[cleanup] removed C:\Projects\talon\.dsh-nodeid2-09110be1 exists=False
[cleanup] port 56729 free
```

对应说明：

1. **同名不同机不合并**：A（`n_fa9a0c3e77ee`）先批准再停掉，确认 `online=False` 后才启动 B
   （`n_423393c8c583`）。`same-name` 恰好两条；A 仍是 `approved/offline` 且未被改动，B 是
   `pending/online`，没有继承批准状态。
2. **老节点升级仍迁移**：旧二进制在 `legacy-upgrade-node` 下登记派生 id
   `n_84dde814cf8d`，批准后停掉；新二进制用同一 data-dir 启动，生成
   `n_e510f4374375`，记录 re-key 到新 id，`approved` 保留，旧派生 id 消失。
3. **配对令牌仍有效**：配对节点拿到 `tln_p_` 后停掉，改 `node_id` 为
   `n_aaaabbbbcccc`，用原令牌重连成功。这里新 id 是独立 `pending` 记录（它不是派生 id，
   按 §12 本来就不该迁移审批状态）；本项只验证令牌校验路径没有被这次删除带坏。

补跑聚焦单测（包含新回归用例）：

```
$ go test -count=1 -run 'TestAttachNode' -v ./internal/hub
=== RUN   TestAttachNodeUsesPersistentNodeID
--- PASS: TestAttachNodeUsesPersistentNodeID (0.00s)
=== RUN   TestAttachNodeMigratesDerivedRecord
2026/12/10 21:58:12 talon hub: migrated n_16ce41e12bbf -> n_aaaabbbbcccc (legacy-box)
--- PASS: TestAttachNodeMigratesDerivedRecord (0.04s)
=== RUN   TestAttachNodeMigrationPreservesRejectedStatus
2026/12/10 21:58:12 talon hub: migrated n_9ecc9a80b8d1 -> n_999999999999 (rejected-box)
--- PASS: TestAttachNodeMigrationPreservesRejectedStatus (0.00s)
=== RUN   TestAttachNodeSameNameDifferentIDsAreIndependent
--- PASS: TestAttachNodeSameNameDifferentIDsAreIndependent (0.01s)
=== RUN   TestAttachNodeDoesNotReclaimOfflineSameNameRecord
--- PASS: TestAttachNodeDoesNotReclaimOfflineSameNameRecord (0.00s)
=== RUN   TestAttachNodeDoesNotStealOnlineSameNameRecord
--- PASS: TestAttachNodeDoesNotStealOnlineSameNameRecord (0.00s)
=== RUN   TestAttachNodeInvalidNodeIDFallsBackWithWarnAudit
2026/12/10 21:58:12 talon hub: warn: invalid node_id "NOPE" from bad-id-box ignored; using n_7f8c0aea3323
--- PASS: TestAttachNodeInvalidNodeIDFallsBackWithWarnAudit (0.00s)
PASS
ok  	talon/internal/hub	1.815s
```

## 构建 / 测试 / vet

```
$ go build ./...
(无输出)

$ go test -count=1 ./...
?   	talon/assets/tray	[no test files]
ok  	talon/cmd/talon	2.760s
ok  	talon/cmd/talon-ui	2.692s
?   	talon/cmd/uikit-demo	[no test files]
?   	talon/cmd/uikit-win	[no test files]
ok  	talon/internal/config	2.975s
ok  	talon/internal/cuaplugin	17.989s
ok  	talon/internal/executor	6.631s
ok  	talon/internal/hub	2.063s
?   	talon/internal/logging	[no test files]
ok  	talon/internal/mcp	2.646s
ok  	talon/internal/node	2.558s
ok  	talon/internal/protocol	0.902s
ok  	talon/internal/tray	1.161s
ok  	talon/internal/ui	3.392s
ok  	talon/internal/uikit/canvas	1.804s
ok  	talon/internal/uikit/layout	1.701s
ok  	talon/internal/uikit/present/win32	0.833s
ok  	talon/internal/uikit/uikit_test	1.099s
ok  	talon/internal/uikit/widget	0.813s

$ go vet ./...
(无输出)
```

## 关于 `NODEID.md`

`NODEID.md` 里「持久 id 节点改 id 时按唯一离线同名记录回收」的描述和「已知限制 1」已经过时，
以本文为准；本轮没有回头改那份历史交付文档。

## 临时目录清理

成功自测的根目录 `.dsh-nodeid2-09110be1` 已删除，端口已释放。第一次探针在创建临时根时用了
Python `tempfile.mkdtemp`（受保护的 0700 权限），进程异常退出后留下一个**空目录**
`.dsh-nodeid2-ibjx5q11`；当前低完整性受限令牌无法删除它，DSH 提权通道也不可用（没有审批通道）。
它不是 hub 数据，只有空目录本身。在有正常权限的终端执行：

```powershell
Remove-Item -LiteralPath 'C:\Projects\talon\.dsh-nodeid2-ibjx5q11' -Force
```

之后的正式自测改用普通 `os.makedirs`，已能在脚本内完整删除自己的临时根。
