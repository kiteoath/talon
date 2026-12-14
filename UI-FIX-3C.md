# UI-FIX-3C 交付说明（启动策略、更新选项、卸载入口）

> 范围：`AUDIT-UI.md` P1 #7（启动策略）、P1 #8（更新选项）、P2 #15（卸载入口）。
> 未改协议版本号、`/nodes` 返回结构、hub 管理 API、`executor.Run` 签名；
> 未新增 `minimize_to_tray` 配置键；未动 `cmd/talon-ui/frontend/dist/`。

## 1. 启动策略（#7）

### 配置

`internal/config/`：

- `Values` 新增 `CrashRestart`、`IdlePauseMinutes`、`StartupDelaySeconds`；
  `start_minimized` 继续作为「启动后只留托盘」的唯一配置键。
- `SaveStartupPolicy`（行级写入，保留其它键/注释）：
  - `crash_restart` 显式写 `true/false`；
  - `start_minimized = true` 或移除；
  - `idle_pause_minutes` 负数按 0 处理，0 移除键；
  - `startup_delay_seconds` 校验 `0-300`，越界返回错误且不修改文件。
- `Load`：手写配置里负数 `idle_pause_minutes` 归 0，越界 delay 夹到 300；
  `SaveNode` / `SaveHub` 保留启动策略与更新选项。

### 执行侧

- `internal/executor/idle.go`：原子变量记录最后调用时间与阈值；
  `Run` 入口在超时后拒绝非 `sys.info` 调用并返回
  `idle paused, wake by any sys.info call`；`sys.info` 始终放行并刷新时间戳。
- `cmd/talon`：`node` 支持 `--delay 0-300`，启动连接前可取消地等待；
  启动时应用 `idle_pause_minutes`；`crash_restart` 在不支持的平台/机制只
  记录一次「不支持自动重启」，不假装支持。
- 自启机制：
  - Linux：systemd 单元按配置写 `Restart=on-failure` / `Restart=no`，
    延迟写 `ExecStartPre=/bin/sleep N`；XDG/cron/profile 无法区分退出码，
    UI 明确报告不支持，非 systemd 机制的延迟通过 `--delay` 传递。
  - Windows：开启 `crash_restart` 时 `Run\TalonNode` 改为启动
    `<data-dir>/talon-node-supervisor.ps1`：节点退出码非 0 时 5 秒后重启，
    退出码 0 时停止；关闭时恢复直接启动节点。未开启时沿用原 Run 命令。
  - `deploy/talon-node.service`、`install-linux.sh` 的 `Restart` 同步改为
    `on-failure`，与「正常退出不重启」一致。

### 前端

`PageStartup.uvue` 在自启卡下方、服务状态上方新增「启动策略」卡：

- 崩溃后自动重启开关 + 「当前平台：支持 / 不支持（原因）」；
- 启动后只留托盘（文案由「启动时最小化」改为要求文案，仍写 `start_minimized`）；
- 空闲暂停分钟数、启动延迟秒数输入；
- 每项即时写 `config.toml`，下方提示「下次启动生效」。

## 2. 更新选项（#8）

### 配置与执行

- `Values` 新增 `AutoCheckUpdate`（缺省 true）、`UpdateChannel`
  （缺省 stable；`stable | beta`，非法值保存被拒绝）。
- `config.SaveUpdateOptions` 行级写入并保留其它键。
- `updatefeed` 新增渠道解析与 `ManifestURLForChannel`：stable 读
  `version.json`，beta 读 `version-beta.json`。
- CLI `talon update` 与 UI `CheckUpdate` 都按渠道选清单；beta 缺清单时返回
  「当前发布源没有测试版清单」，**不回退**到 stable；镜像选择与渠道正交。
- 节点启动 30 秒后异步检查一次更新（不阻塞连接），有新版只写日志并在托盘
  tooltip/状态行提示，不自动安装。

### 前端

- 新增 `UpdateCard.uvue`，放在「插件」页顶部：当前版本、更新源
  （GitHub / AtomGit，点击即写）、更新渠道（稳定版 / 测试版，点击即写）、
  自动检查开关、检查更新 / 执行更新、最近检查结果与确认弹窗。
- `PagePlugins.uvue` 移除底部重复的 `UpdateMirrorPicker`。
- `PageAbout.uvue` 保留「检查更新 / 执行更新」快捷操作，移除重复入口并加
  「更新源与渠道在「插件」页设置」提示。

## 3. 卸载入口（#15）

### 后端

- `internal/ui/uninstall*.go` 实现：
  - `GetUninstallInfo() → {Available, ScriptPath, Mode, Detail}`；
  - `RunUninstall(keepConfig bool) → ActionResult`。
- Windows：检测安装目录（或数据目录）的 `uninstall-windows.ps1`；
  通过 `executor.StartDetached` 脱离进程树启动 PowerShell，延迟 800ms 后
  用 `Start-Process ... -Wait` 执行卸载脚本，传 `-InstallDir`，不保留数据时
  加 `-PurgeData`。脚本同步扩为停止 `talon.exe/talond.exe/talon-ui.exe`。
- Linux：.deb 走 `systemctl stop talon-node && apt-get -y remove/purge talon`；
  tar.gz 安装停用服务/移除自启与二进制；检测不到安装则提示手工卸载。
- 找不到脚本时 `Available=false`，`Detail` 为
  「未找到卸载脚本（可能是绿色安装），请手工删除安装目录：<dir>」。

### 前端

`PageAbout.uvue` 底部新增「危险操作 → 卸载 Talon」：

- 无脚本时不显示按钮，只显示提示；
- 第一次确认说明影响并可选「同时删除配置与日志」；
- 第二次确认要求输入节点名或 `DELETE`；
- 调用 `RunUninstall(keepConfig)` 并显示结果。

## 4. 新建测试

- `internal/config/startup_policy_test.go`：启动策略/更新选项读写、越界 delay
  拒绝且不改文件、负数 idle 归 0、手写配置宽松加载、`SaveNode`/`SaveHub`
  保留新键。
- `internal/executor/idle_test.go`：超时拒绝非 `sys.info` 并给出唤醒提示、
  `sys.info` 放行并刷新唤醒、0/负数关闭暂停。
- `internal/ui/update_options_test.go`：`auto_check_update` / `update_channel`
  读写与非法渠道拒绝；beta 缺少清单不回退 stable（并断言未请求 `version.json`）。
- `internal/ui/startup_policy_test.go`：启动策略保存/越界拒绝/负数 idle、
  `start_minimized` 合并且无 `minimize_to_tray` 键、Windows 期望命令含
  `--delay` 与平台支持说明。
- `internal/ui/uninstall_windows_test.go`：有/无 `uninstall-windows.ps1` 的
  `GetUninstallInfo` 返回；`RunUninstall` 参数（`-File`/`-InstallDir`/
  `-PurgeData`）与无脚本拒绝。
- `internal/ui/autostart_linux_policy_test.go`（Linux）：systemd
  `Restart=on-failure`/`Restart=no`、`ExecStartPre=/bin/sleep`，非 systemd
  如实报告不支持。
- `internal/updatefeed/channel_test.go`、`cmd/talon/update_channel_test.go`：
  渠道清单 URL、beta 缺失不回退 stable、beta 清单正常比对。

## 5. 自测与真机验证

已通过：

```bash
go build ./...
go vet ./...
go test ./... -count=1
GOOS=linux GOARCH=amd64 go build ./...
GOOS=linux GOARCH=amd64 go test -c ./internal/ui
node ui/lib/00-all.test.mjs
# 使用 HBuilderX 自带 @vue/compiler-sfc 解析并编译 PageStartup/PagePlugins/
# PageAbout/UpdateCard：全部通过
```

真机验证（均使用临时 data-dir、临时端口，跑完已清理）：

1. `idle_pause_minutes = 1` 起真实 hub + node：立即 `fs.list` 成功；等待 65 秒
   后 `fs.list` 返回退出码 1 / `idle paused, wake by any sys.info call`；
   `sys.info` 成功并带 Hostname；随后 `fs.list` 恢复正常。
2. `SaveStartupPolicy(..., startupDelaySeconds=400)` 被拒绝（message 含
   `0-300`），配置文件未被修改（测试断言原文不变）。
3. 配置 `update_channel = "beta"` 接本地只提供 `version.json` 的 HTTP 源执行
   真实 `talon.exe update --check`：退出码 1，stderr 明确提示
   「当前发布源没有测试版清单（...version-beta.json：HTTP 404）」，请求日志
   只有 `/release/version-beta.json`，没有回退请求 `version.json`。
4. `GetUninstallInfo` 在有/无 `uninstall-windows.ps1` 的临时目录返回
   `Available=true / ScriptPath` 与 `Available=false / manual + 手工卸载提示`；
   `RunUninstall` 的 detached 参数经注入启动器验证。

## 6. 说明

- 未生成新的前端产物（`cmd/talon-ui/frontend/dist/` 未动）；Wails 源绑定
  `cmd/talon-ui/frontend/wailsjs/` 已同步新增方法，主 agent 重新构建即可。
- Windows 崩溃重启采用「Run 项 + 守护脚本」实现，原因是低权限环境无法创建
  计划任务；它同样按退出码区分（非 0 重启、0 停止），且已写进 README。
