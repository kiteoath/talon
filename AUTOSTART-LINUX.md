# Linux 随系统启动：多机制探测与实现

本文对应 `internal/ui/app.go`、`internal/ui/autostart_linux.go`、
`internal/ui/autostart_linux_test.go` 和 `ui/components/PageStartup.uvue` 的改动。

## 1. 修复的 bug

`GetStartup` 原先在拿到平台状态后无条件执行：

```go
info.Supported = true
```

Linux 的 `platformAutostartStatus` 返回 `Supported: false`，这一行立刻把它改成
`true`。结果是设置页永远不显示“不支持”提示，开关却可以点击，点下去才报错。

现在删除该覆盖赋值，`Supported` 完全由平台实现决定：

- `autostart_windows.go` 在自己的 `platformAutostartStatus` 中返回
  `Supported: true`，Windows 行为不变。
- `autostart_linux.go` 根据五种机制的探测结果返回 `true` / `false`。
- 其余 Unix（`autostart_other.go`）仍然返回 `false`，其 build tag 调整为
  `!windows && !linux`，避免与 Linux 实现重复定义方法。

`StartupInfo` 新增：

```go
Mechanism      string `json:"mechanism"`
MechanismLabel string `json:"mechanismLabel"`
Detected       string `json:"detected"`
```

Windows 返回 `windows-run` / `Windows 注册表 Run 项`；Linux 返回探测到的机制、
中文标签和摘要。

同时修正了 `autostartCommand` 的节点程序查找：Windows 仍找 `talon.exe`，非
Windows 找同目录的 `talon`。这样 Linux 上不依赖外部传入 `--node-exe` 也能生成
`"<绝对路径>/talon" node --data-dir "<dataDir>"`。

## 2. 探测条件与优先级

探测函数：

```go
func detectAutostart(env autostartEnv) []autostartCandidate
```

返回值固定按以下优先级排列；只要有一个 `Available`，就不追加 `none`。

| 优先级 | Kind | Label | 可用条件 | 不可用原因示例 |
|---|---|---|---|---|
| 1 | `systemd-user` | systemd 用户单元 | `systemctl --user show-environment` 成功；`$XDG_RUNTIME_DIR` 非空且 `$XDG_RUNTIME_DIR/systemd/private` 存在 | `systemctl --user 不可用`、`$XDG_RUNTIME_DIR 未设置`、`systemd 用户实例未运行` |
| 2 | `systemd-system` | systemd 系统单元 | `os.Geteuid() == 0` 且 `systemctl is-system-running` 成功 | `需要 root 权限`、`systemctl 不可用或系统未由 systemd 管理` |
| 3 | `xdg-autostart` | XDG 桌面自启动 | `$XDG_CURRENT_DESKTOP` 非空；`$XDG_CONFIG_HOME/autostart`（或 `~/.config/autostart`）可写 | `无桌面环境（XDG_CURRENT_DESKTOP 为空）`、`... 不可写` |
| 4 | `cron` | cron @reboot | `crontab -l` 退出码为 0 或 1 | `crontab 不可用` |
| 5 | `profile` | Shell 登录脚本（兜底） | `~/.profile` 可写 | `... 不可写`、`$HOME 未设置` |
| — | `none` | 不支持 | 以上全部不可用 | `未检测到可用的开机自启机制` |

可写性使用 `syscall.Access(path, W_OK)` 判断。目标文件/目录不存在时，向上找到
最近的已存在祖先再判断，因为写入方会自行创建缺失目录。

### linger 检测

`systemd-user` 可用后，用以下顺序确定用户名：

1. `$USER`
2. `$LOGNAME`
3. `id -un`

然后执行：

```text
loginctl show-user <user> --property=Linger
```

输出包含 `Linger=yes` 时记为已开启。否则：

- `detectAutostart` 的 `Note` 为“未开启 linger，只在登录后启动”；
- `linuxAutostartStatus` 的 `Message` 为“未开启 linger，只在登录后启动；执行
  `loginctl enable-linger <user>` 可让节点开机即启动”。

命令失败、输出 `Linger=no` 都按“未开启”处理；无法确定用户名时按“无法确认
linger 状态”处理，机制仍然可用。

### 探测摘要

`Detected` 形如：

```text
systemd-user=yes(未开启 linger，只在登录后启动); systemd-system=no(需要 root 权限); xdg-autostart=no(无桌面环境（XDG_CURRENT_DESKTOP 为空）); cron=yes(追加 @reboot 任务); profile=yes(兜底方式，只在交互式登录的 shell 里生效)
```

可用项写 `yes(Note)`，不可用项写 `no(Reason)`，供设置页“探测结果”展示。

## 3. 优先级理由

1. **systemd-user**：无需 root，systemd 负责进程监管和失败重启，是最干净的
   用户级方案。唯一限制是未开 linger 时只在用户登录后启动，因此探测只把
   linger 作为提示，不因此降低可用性。
2. **systemd-system**：只在 root 下可行；能开机即启动，但权限要求高，而且
   需要写 `/etc`，所以排在用户单元之后。
3. **xdg-autostart**：桌面环境标准做法，但依赖图形会话，服务器/无桌面环境
   不可用，因此排在 systemd 之后。
4. **cron**：几乎在所有 Linux 上可用，但 `@reboot` 依赖 cron 守护进程，且没有
   systemd 那样的进程监管，作为第四选择。
5. **profile**：兜底方案。只在交互式登录 shell 中执行，图形登录、非登录
   shell、systemd 启动的服务都不会运行它，因此放最后。

## 4. 写入内容与幂等/删除

统一命令（由 `quoteArg` 生成，含绝对路径）：

```text
"<nodeExe>" node --data-dir "<dataDir>"
```

### systemd-user

文件：`~/.config/systemd/user/talon-node.service`

```ini
[Unit]
Description=Talon Node
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart="<nodeExe>" node --data-dir "<dataDir>"
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
```

启用：

```text
systemctl --user daemon-reload
systemctl --user enable --now talon-node.service
```

删除：先 `systemctl --user disable --now talon-node.service`（容错，不因未启用
而失败），删除单元文件，再 `daemon-reload`。状态同时检查单元文件的
`ExecStart=` 和 `default.target.wants/talon-node.service` 是否已启用。

### systemd-system

文件：`/etc/systemd/system/talon-node.service`，内容同上，但
`WantedBy=multi-user.target`。

启用：

```text
systemctl daemon-reload
systemctl enable talon-node.service
```

删除：`systemctl disable --now`、删除单元文件、`daemon-reload`。状态检查
`multi-user.target.wants` 或 `default.target.wants`。

### xdg-autostart

文件：`$XDG_CONFIG_HOME/autostart/talon-node.desktop`，未设置
`XDG_CONFIG_HOME` 时使用 `~/.config/autostart/talon-node.desktop`。

```ini
[Desktop Entry]
Type=Application
Name=Talon Node
Comment=Talon node autostart
Exec="<nodeExe>" node --data-dir "<dataDir>"
Terminal=false
X-GNOME-Autostart-enabled=true
```

删除只删除这个 `.desktop` 文件。状态读取 `Exec=` 并检查文件存在。

### cron

使用标记：

```text
# talon-autostart
@reboot "<nodeExe>" node --data-dir "<dataDir>"
```

写入前执行 `crontab -l`（退出码 1 视为空 crontab），删除已有的本包标记行及
紧随其后的 `@reboot` 行，再追加新块，通过 `crontab -` 写回。其他行原样保留。
内容未变化时不执行写回。删除只移除本包标记及其 `@reboot` 行，不会覆盖无关
条目。

### profile

文件：`~/.profile`

```sh
# >>> talon autostart >>>
nohup "<nodeExe>" node --data-dir "<dataDir>" >/dev/null 2>&1 &
# <<< talon autostart <<<
```

- 已有标记块时先移除再追加，连续写入两次内容完全一致（幂等）。
- 删除只删除两个标记之间的内容，文件其他行原样保留；没有标记时不做任何写入。
- `Message` 会说明：“这是兜底方式，只在交互式登录的 shell 里生效”。

### 状态展示

`platformAutostartStatus` 每次重新探测：

- 选择最高优先级的可用机制；
- 读取该机制实际写入的命令；
- `AutostartEnabled` 表示该机制已写入/已启用；
- `AutostartMatches` 表示读回命令与期望命令一致；
- 全部不可用时 `Supported=false`、`Mechanism=none`、`Message` 包含每种机制
  的失败原因。

## 5. 设置页

`ui/components/PageStartup.uvue`：

- `info.mechanism === 'windows-run'` 时仍显示“注册表”“值名”；
- 其他机制显示“机制”（`info.mechanismLabel`）和“探测结果”（`info.detected`）；
- 开关仍以 `!info.supported` 禁用；
- 不支持提示条优先显示后端 `info.message`，没有再使用兜底文案；
- 原有“随系统登录自启”“启动时最小化”等文案未改回。

## 6. 测试

新增 `internal/ui/autostart_linux_test.go`（`//go:build linux`），全部通过
注入的假 `autostartEnv` / 临时目录覆盖：

- 全部机制不可用 → `detectAutostart` 追加 `none`，`Supported=false`，
  `Message` 有人话原因；
- 只有 cron 可用（`crontab -l` 退出码 1）→ 选择 cron；
- systemd-user 可用且 `Linger=yes` → 优先选择 systemd-user；
- systemd-user 可用但 `Linger=no` → 仍选择 systemd-user，`Note`/`Message`
  提示 linger；
- profile 连续写两次只有一份标记块和一份命令；
- profile 删除只删除标记段，前后的原有内容逐字节不变；
- cron 块重复 upsert 幂等，删除后恢复原始 crontab 内容。

本机验证结果：

```text
go build ./...                             通过
go vet ./internal/ui/                      通过
go test ./internal/ui/                     通过（Windows 现有测试全绿）
GOOS=linux GOARCH=amd64 go build ./...     通过
GOOS=linux GOARCH=amd64 go vet ./internal/ui/  通过
GOOS=linux GOARCH=amd64 go test -c ./internal/ui/  通过（仅交叉编译）
```

### 未执行/未覆盖的分支

- 本机 `wsl -l -q` 退出码 1（没有已安装的 WSL 发行版），也没有 docker，
  因此 **Linux 单测没有在真实 Linux 上运行**，只做了交叉编译。
- 作为补充，把上述纯函数（不含 `realAutostartEnv`/`syscall.Access` 等
  Linux 系统调用）抽到临时包，在 Windows 上运行了同一组测试，全部通过；
  这验证了探测/写入/删除逻辑，但不等于真实 Linux 集成测试。
- 真实的 `systemctl --user/systemctl` 启用、`loginctl` linger 状态、cron
  写回、桌面环境读取 `.desktop`、root 下写 `/etc/systemd/system` 都未在真实
  Linux 上做集成验证。
- 文件权限的边界情况（只读家目录、ACL、NFS）只通过可写性判断逻辑覆盖，
  没有在真实受限环境验证。
- 未运行 HBuilderX、`wails build`，UVue 仅做源码修改。
