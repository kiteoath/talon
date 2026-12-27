# 节点身份持久化（方案 C）+ hub/node 同机互斥

实现依据：`PROTOCOL.md` §12。节点身份不再由主机名派生；老节点不带
`node_id` 时仍走 `stableNodeID(name)` 兼容路径。

## 改动文件

| 文件 | 内容 |
|---|---|
| `internal/config/config.go` | `Values.NodeID`（`node_id`）；`Load`/`SaveNode` 读写；`SaveHub`/`SaveNodeToken`/UI 重写配置时保留已有 id |
| `internal/config/nodeid.go` | `GenerateNodeID`（`n_` + 12 位小写 hex，6 字节 `crypto/rand`）、`ValidNodeID`、`EnsureNodeID` |
| `internal/config/nodeid_test.go` | 生成格式、幂等、持久化失败返回空、配置重写保留 id、格式校验 |
| `internal/protocol/protocol.go` | `NodeInfo.NodeID`（`json:"node_id,omitempty"`，可选字段） |
| `internal/node/node.go` | `Config.NodeID`；hello 携带 `node_id` |
| `internal/hub/hub.go` | `attachNode` 优先采用合法 `node_id`；迁移在 `h.mu` 内完成并只落盘一次 |
| `internal/hub/identity.go` | 迁移源选择、记录/令牌哈希 re-key、审计追加 |
| `internal/hub/identity_test.go` | 优先 id、派生迁移、rejected 保持、同名不同 id、离线旧 id 回收、在线同名不抢占、非法 id warn |
| `cmd/talon/node_loopback.go` | 回环判定（只取字面主机，不做 DNS）与固定拒绝文案 |
| `cmd/talon/node_loopback_test.go` | 回环/非回环用例 |
| `cmd/talon/main.go` | `--allow-local-hub`；连接前的回环闸；启动时 `EnsureNodeID` 并写回 config |
| `verify*.py`（8 个） | 仅给本机 node 启动行加 `--allow-local-hub` |

## node 侧

`talon node` 启动顺序：

1. 读 `config.toml`，解析 `--hub`/`--token`/`--name`（flag 优先）。
2. **连接前**做同机互斥判定。
3. 建 data-dir、日志。
4. `config.EnsureNodeID(dataDir)`：
   - 已有非空 `node_id` → 原样返回；
   - 没有 → `crypto/rand` 生成 `n_` + 12 位小写 hex，立即写回
     `config.toml`；
   - 写回失败（目录/文件只读等）→ 返回 `("", err)`，`talon node` 只记日志，
     **继续启动**，hello 不携带 `node_id`，hub 退回 `stableNodeID(name)`。
5. 用同一个值 `SaveNode`（把本次的 hub/token/name 一并写入），然后进入
   `node.Run` 连接/重连循环。

`SaveNode` 在 `Values.NodeID` 为空时会继承文件里已有的 `node_id`。UI 的连接页、
配对页和 `SaveNodeToken` 都构造不带 `NodeID` 的 `Values`，因此不会把节点身份
抹掉。`SaveHub` 同样保留 `node_id`，避免同一 data-dir 切换角色时丢失。

## hub 侧迁移算法

`attachNode` 内，先算：

```
derived := stableNodeID(name)
id      := derived
claimed := strings.TrimSpace(hello.node.node_id)
if claimed != "" && ValidNodeID(claimed) { id = claimed }
if claimed != "" && !ValidNodeID(claimed) { 记 warn 审计；仍用 derived }
```

然后在 `h.mu` 锁内：

1. 若 `id != derived` 且 `h.nodes[id]` **不存在**，选迁移源：
   - `h.nodes[derived]` 存在 → 它（老节点升级路径，§12 明文规定）；
   - 否则按 `Name` 找**唯一一个离线**的旧记录（`Online == false` 且
     `h.conns[old] == nil`，排除 `local`/`Builtin`）。这是持久 id 节点改 id
     时的实际旧记录路径：它首次登记时就已经写在自己的 `node_id` 下，
     不会留在派生 id 下。
   - 有多个离线同名候选、或唯一候选仍在线 → 不迁移，按新节点登记。
2. `rekeyNodeLocked`：
   - `delete(h.nodes, old)`，把同一 `*NodeRecord` 的 `ID` 改成新 id 后放回
     `h.nodes[new]`（审批状态、标签、禁用能力、统计等整条保留）；
   - `h.nodeTokens[old]` 的哈希搬到 `h.nodeTokens[new]`，删除旧 key；
   - 不修改/关闭 `h.conns`，不向任何连接写帧：迁移只是登记表 re-key，老连接
     不会因为迁移被断开。
3. 审计：内存 `audits` 追加一条 `Action="migrated"`、
   `ParamsDigest="<old> -> <new>"`，同时日志打印
   `talon hub: migrated <old> -> <new> (<name>)`。
4. 迁移后走正常登记更新；**只有未迁移的记录**才执行原有的
   `rejected/"" → pending` 重置，所以迁移不会改变 `Status`。
5. 全部修改完成后只调用一次 `h.saveLocked()`（`data/hub.json` 原子替换）。

幂等性：第二次用同一新 id 连接时 `h.nodes[id]` 已存在，迁移分支不进入；
不会再次写审计、不会复活旧 key、不会产生第二条记录。单测
`TestAttachNodeMigratesDerivedRecord` 显式二次 attach 并断言审计条数不变。

同名不同机：两条记录的 `node_id` 不同，第二次连接时旧记录仍 `Online`（或
仍有 `h.conns`），按名回退拒绝抢占，直接为新 id 建独立记录。

## 同机互斥

- `--allow-local-hub` 默认 false。
- `isLoopbackHub` 只解析 URL 的字面 host（`net/url` 的 `Hostname()`，不解析
  DNS）；`127.0.0.1`、`localhost`（大小写不敏感）、`::1`/`[::1]` 视为回环。
- 命中且未放行：在建 data-dir、写日志、dial 之前，向 stderr 打印
  `talon node: hub 自带 local 节点，本机不需要再跑 node；测试请加 --allow-local-hub`
  并 `os.Exit(2)`。没有重连循环。
- 显式放行后完全走原逻辑。

## 现有验收脚本

只在本机 node 的启动参数里加了 `--allow-local-hub`，未改任何断言：

- `scripts/verify/verify.py`（3 处：spawn helper + 两次直接 Popen）
- `scripts/verify/verify-pty.py`
- `scripts/verify/verify-proc.py`
- `scripts/verify/verify-computer.py`
- `scripts/verify/verify-pair.py`（4 处）
- `scripts/verify/verify-notify.py`
- `scripts/verify/verify-lease.py`
- `scripts/verify/verify-limit.py`

`scripts/verify/verify-mcp.py`、`scripts/verify/verify-exec-cli.py`、`scripts/verify/verify-nodeid.py`、
`verify-linux-caps.sh` 未改。

## 构建 / 测试 / vet

```
$ go build ./...
(无输出)

$ go test -count=1 ./...
?       talon/assets/tray       [no test files]
ok      talon/cmd/talon         2.336s
ok      talon/cmd/talon-ui      3.155s
?       talon/cmd/uikit-demo    [no test files]
?       talon/cmd/uikit-win     [no test files]
ok      talon/internal/config   3.097s
ok      talon/internal/cuaplugin        16.693s
ok      talon/internal/executor 5.283s
ok      talon/internal/hub      1.292s
?       talon/internal/logging  [no test files]
ok      talon/internal/mcp      2.851s
ok      talon/internal/node     2.461s
ok      talon/internal/protocol 0.963s
ok      talon/internal/tray     0.997s
ok      talon/internal/ui       3.002s
ok      talon/internal/uikit/canvas    1.392s
ok      talon/internal/uikit/layout    1.360s
ok      talon/internal/uikit/present/win32     0.835s
ok      talon/internal/uikit/uikit_test        1.034s
ok      talon/internal/uikit/widget    0.924s

$ go vet ./...
(无输出)
```

## 真实自测输出（五项）

环境：Windows，随机空闲端口 53918，临时目录
`C:/Projects/talon/.dsh-nodeid-selftest`（跑完删除），二进制
`.tmp/talon-nodeid.exe`。探针不是验收脚本，已删除。

```
[env] exe=C:\Projects\talon\.tmp\talon-nodeid.exe
[env] root=C:\Projects\talon\.dsh-nodeid-selftest port=53918
[hub] token=(redacted)

[1] 首次启动
    config node_id = n_48ac7edbadfd
    /nodes record  = n_48ac7edbadfd status=pending online=True
PASS  1 node_id 落盘且 /nodes id 一致  :: cfg=n_48ac7edbadfd hub=n_48ac7edbadfd

[2] 改 node_id 后重启
    new id = n_0123456789ab status=approved online=True old_id_present=False
    all /nodes ids = ['local', 'n_0123456789ab']
PASS  2 hub 用新 id 且审批状态仍 approved  :: {"id": "n_0123456789ab", "name": "id-test-node", "platform": "windows", "online": true, "status": "approved", "approved": true, "last_seen": 1796909884, "caps": ["sys.info", "shell.exec", "fs.list", "fs.read", "fs.write", "process.manage", "screen.snapshot", "computer.act", "notify"], "disabled_caps": [], "tags": [], "stats": {"invocations": 0, "succeeded": 0, "failed": 0}}
PASS  2b 旧 id 记录已删除  :: old=n_48ac7edbadfd

[3] 同 name 不同 node_id
    node2 config node_id = n_4052128f1d4d
    /nodes = [{"id": "n_0123456789ab", "name": "id-test-node", "online": true}, {"id": "n_4052128f1d4d", "name": "id-test-node", "online": true}]
PASS  3 两条独立记录  :: ids=['n_0123456789ab', 'n_4052128f1d4d']

[4] 配对令牌 + 改 node_id
    pair code = 7579-D6C0
    token prefix = tln_p_… old id = n_a1e22dc3b770 new id = n_aaaabbbbcccc
    /nodes = {"id": "n_aaaabbbbcccc", "status": "approved", "online": true}
PASS  4 配对令牌在 node_id 变更后仍可连  :: online=True

[5] 回环 hub 无 --allow-local-hub
    exit = 2
    stderr = talon node: hub 自带 local 节点，本机不需要再跑 node；测试请加 --allow-local-hub
PASS  5 退出码 2 且提示正确  :: exit=2

[final] /nodes:
    id=local            name=local            status=approved  online=True
    id=n_0123456789ab   name=id-test-node     status=approved  online=True
    id=n_4052128f1d4d   name=id-test-node     status=pending   online=True
    id=n_aaaabbbbcccc   name=pair-node        status=approved  online=True
[cleanup] dir removed=True port freed=True

RESULT: ALL PASS
```

对应说明：

1. 首次启动生成 `n_48ac7edbadfd` 写进 config，hub 记录 id 与之一致。
2. 停止后手改为 `n_0123456789ab`，hub 记录迁移到新 id，`status` 仍
   `approved`，旧 id 记录消失。
3. 两个 data-dir、同一 `--name`、不同持久 id → 两条在线记录。
4. `tln_p_` 配对令牌节点改 id 后，原令牌仍能连上；迁移同时搬走令牌哈希。
5. 不带 `--allow-local-hub` → 退出码 2，stderr 文案与 §12 完全一致。

同一探针随后连续重复 3 次，全部 `RESULT: ALL PASS`（含“改 id 后迁移保留
approved”这条最依赖时序的检查），未出现一次 pending。

## 已知限制

1. **按名回收旧记录只在无歧义时生效。** 持久 id 节点改 id 时，hub 无法从
   协议里知道“上一条记录”是哪一个；同名且离线是唯一可用线索。若同名节点
   有多条离线记录，或旧记录仍被 hub 判为在线（例如进程被杀后 hub 还没来得及
   detach），则不做迁移，新 id 会以 `pending` 独立登记。正常的停止/重启
   （连接先断开）不受影响。
2. 迁移的派生 id 路径严格按 §12：只要 `h.nodes[stableNodeID(name)]` 存在就会
   re-key，即使它当前仍在线。这是老节点升级的兼容路径；迁移本身不关闭连接。
3. 老节点（不带 `node_id`）继续以 hostname 派生身份工作。同名老节点仍会共用
   一条记录，这是保留兼容路径的固有行为。
4. 节点配置里已有但格式非法的 `node_id` 不会被节点自动重写；它会照常发送，
   由 hub 忽略并记 warn，退回派生 id。
5. 同机互斥只识别字面 `127.0.0.1`、`localhost`、`::1`/`[::1]`，不做 DNS，
   也不把其它 `127.0.0.0/8` 地址当作回环（按 §12 的清单）。
6. UI 的“重启节点”若配置指向本机 hub，同样会被新闸拒绝（它最终执行
   `talon node`）；这是同机互斥的预期结果，需要显式放行时应在命令行加
   `--allow-local-hub`。
7. `scripts/verify/verify-nodeid.py` 第 244 行用
   `((pc or {}).get("code") or {}).get("code")` 读取配对码，而仓库既有的
   `POST /pair/code` 返回 `{"code":"XXXX-XXXX",...}`（字符串，`scripts/verify/verify-pair.py`
   也按字符串使用）。该表达式会抛 `AttributeError`。按硬约束未修改任何
   `verify-*.py`，第 4 项行为改由上面的独立探针验证。
