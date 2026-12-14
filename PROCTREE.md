# 进程树清理（PROCTREE）

本次修复解决 `shell.exec` 超时/取消时只杀直接子进程、孙进程脱管的问题，
并确认 `process.kill` 同样覆盖整棵进程树。

## 改动范围

| 文件 | 作用 |
|---|---|
| `internal/executor/proctree_windows.go` | Windows Job Object 实现 |
| `internal/executor/proctree_other.go` | Unix 进程组实现 |
| `internal/executor/executor.go` | `shellExec` 不再使用 `exec.CommandContext`，改为显式管理进程树 |
| `internal/executor/process.go`、`process_windows.go`、`process_other.go` | 未改动；后台进程此前已用 Job Object / 进程组托管 |

`shellExec` 的顺序固定为：
`newProcessTree()` → `prepare(cmd)` → `cmd.Start()` → `attach(cmd)` →
`go cmd.Wait()` → `select { done, runCtx.Done() }`。
超时或外部取消时先 `tree.kill()`，再 `<-done` 收掉 `Wait` 的返回值。
`defer tree.close()` 始终释放平台句柄。

## 平台实现差异

### Windows：Job Object

- `CreateJobObject(nil, nil)` 建 Job，`SetInformationJobObject` 设置
  `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`。
- `attach` 用 `OpenProcess(PROCESS_SET_QUOTA|PROCESS_TERMINATE, false, pid)`
  拿进程句柄（`AssignProcessToJobObject` 要句柄，不接受 PID），赋值后关闭
  临时句柄，Job 自己持有引用。
- 子进程创建时自动继承 Job 归属；`KILL_ON_JOB_CLOSE` 在内核里兜底，
  即使 node 异常退出、Job 句柄被动关闭，整棵树也会被终止。
- `kill` 调 `TerminateJobObject(job, 1)`，并额外保留直接子进程句柄做兜底：
  若 `AssignProcessToJobObject` 失败（进程已退出、宿主被不允许 breakaway
  的 Job 包住等），至少还能杀掉直接子进程，避免超时后 `Wait` 永久挂住。
  成功挂上 Job 时这次兜底 Kill 只会返回 already finished，无副作用。
- 注意：`close()` 关闭 Job 会触发 `KILL_ON_JOB_CLOSE`。因此命令正常退出
  后，它遗留的后台后代也会在 `shellExec` 返回前被清掉；这是本修复期望的
  无孤儿行为。

### Unix：独立进程组

- `prepare` 设置 `SysProcAttr{Setpgid: true}`，命令成为新进程组组长。
- `attach` 记录 `pgid = cmd.Process.Pid`。
- `kill` 向 `-pgid` 发 `SIGKILL`，覆盖整组进程。
- `close` 是空实现。Unix 没有与 Job 句柄等价的“父进程崩溃自动清树”机制；
  只有超时/取消路径会主动杀进程组。命令正常退出后遗留的后台子进程不会
  被清理（与旧行为一致）。

## `process.kill` 是否覆盖整棵树

覆盖，且无需本次改动。`process.start` 走的是既有的平台托管：

- Windows：`attachProcessToPlatform` 为每个后台进程建 Job Object 并设置
  `KILL_ON_JOB_CLOSE`；`platformProc.terminate` 调 `TerminateJobObject`，
  所以 `process.kill`（TERM 或 KILL）会杀掉该进程起的全部后代。
- Unix：`prepareProcessCommand` 在启动时设置 `Setpgid: true`；
  `platformProc.terminate` 向 `-pid` 发信号，整组退出；TERM 超时后升级
  KILL。

`shellExec` 与 `process.start` 使用两套彼此独立的 Job/进程组句柄，互不
共享生命周期。PTY 路径（`shell_pty.go`）未改动，仍由 `creack/pty` 自行
管理进程组。

已在 Windows 本地手动验证：`process.start` 启 PowerShell → `ping` 的树，
`process.kill` 返回后 1.5s 检查孙进程已消失，机器上无 `ping.exe` 残留。

## 已知边界与未测项

已由契约测试覆盖：

- `TestShellExecTimeoutKillsProcessTree`：Windows 上实际启动
  `powershell → Start-Process ping` 的三层树，超时后孙进程消失；测试后已
  确认机器上没有残留 `ping.exe`。
- `TestShellExecNormalExitUnaffected`：正常命令 exit 0、输出完整、
  `TimedOut=false`。
- `TestShellExecNonZeroExitStillReported`：exit 7 原样透传。

未覆盖/需要留意的边界：

- **Start 与 attach 的竞态**：命令可能在 `Start` 返回后、`attach` 完成前
  退出。此时 `OpenProcess` 可能失败，代码忽略 `attach` 错误（不能把已经
  成功跑完的命令改判为失败），超时时退回“只杀直接子进程”。极短命令即使
  已启动孙进程，也可能不在 Job 内。
- **Windows 嵌套 Job**：若 Talon node 本身运行在一个禁止 breakaway 的
  Job 中，`AssignProcessToJobObject` 可能被拒绝；当前会走上述直接子进程
  兜底，无法保证清理孙进程。
- **Unix daemon 化逃逸**：子进程如果自己 `setsid`/双重 fork 离开原进程组，
  `kill(-pgid)` 覆盖不到；这是进程组方案的固有限制。
- **正常退出后的后台后代**：Windows 会因关闭 Job 被清掉，Unix 不会。
  平台行为存在差异，契约未对此作断言。
- **TERM 语义**：Windows 没有可移植的 SIGTERM，后台进程的 TERM 与 KILL
  都直接终止整棵树，仅退出码不同；`shellExec` 超时则统一 `ExitCode=124`。
- 未在 Linux 真机跑契约测试；只做了 `GOOS=linux GOARCH=amd64 go build ./...`
  交叉编译验证。Unix helper 的编译与逻辑由该交叉编译覆盖。
