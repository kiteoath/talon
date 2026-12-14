# Talon 自升级（`talon update`）

Talon 的升级只走**安装包**：下载发布包 → SHA256 校验 → 解压 → 脱离进程树的升级器替换
二进制 → 拉起新版本。不再使用 `curl | bash` / `irm | iex` 在线脚本。

## 用法

```
talon update [--check] [--force] [--data-dir <path>]
             [--mirror github|atomgit] [--base <url>]
```

| 参数 | 说明 |
|---|---|
| 无参数 | 检查 → 有新版就下载安装包 → 校验 → 解压 → 启动升级器 → 当前进程退出 |
| `--check` | 只查不装，输出「当前版本 / 最新版本 / 是否有更新 / 实际更新源」，成功退出码 0 |
| `--force` | 版本相同也重装；用于修复被破坏的安装 |
| `--data-dir <path>` | 数据目录，默认是 `talon` 可执行文件所在目录 |
| `--mirror <name>` | 更新源：`github`（默认）或 `atomgit`；覆盖 `config.toml` |
| `--base <url>` | 显式更新源根地址（调试用），优先级最高；不参与自动回退 |
| `--help` | 帮助 |

更新源优先级从高到低：

1. `--base <url>`（显式覆盖，调试用）
2. `--mirror github|atomgit`
3. `config.toml` 的 `update_mirror`
4. 默认 `github`

`<base>` 也可以由环境变量 `TALON_BASE` 指定，它是 `--base` 的旧写法，仅在既没有
`--base` 也没有 `--mirror` 时生效，避免旧环境变量悄悄覆盖显式选择的镜像源。

退出码：

- `0`：已是最新、检查成功，或升级器已成功启动；
- `1`：检查、下载、校验、解压、准备升级器或启动升级器失败；
- `2`：参数错误（包括 `--mirror` 给了不认识的值）。

### 切换更新源与更新渠道

`config.toml` 新增：

```toml
update_mirror = "github"   # github | atomgit
update_channel = "stable"  # stable | beta
```

- 缺省是 `github`；非法值（例如 `foo`）**不报错**，按 `github` 处理，
  `talon doctor` 会提示并列出可选值。
- 设置界面（node 的「插件 → 更新」、hub 的「配置 → 更新源」）点击即写入
  `config.toml`，没有额外保存按钮。
- 渠道与镜像正交：`stable` 读 `<base>/version.json`，`beta` 读
  `<base>/version-beta.json`；发布源没有测试版清单时明确报
  「当前发布源没有测试版清单」，**不会**回退到稳定版清单。
- 下载代理 `browser_proxy` 与更新源**相互独立**：选 AtomGit 不影响代理，反之亦然。

```powershell
talon.exe update --check                      # 默认 github
talon.exe update --check --mirror atomgit     # 只查 AtomGit
talon.exe update --check --base http://127.0.0.1:8080/talon-bin
talon.exe doctor                              # 看实际生效的更新源
```

主源在检查、下载或校验阶段失败时，会自动尝试另一个源，输出里会写明：

```text
github 失败（GET .../v0.6.0/version.json：HTTP 404），改用 atomgit
```

两个源都失败才以非 0 退出，错误信息同时包含两个源名和各自原因。`--base`
是显式覆盖，失败时不会再换源。`--check` 与 `--mirror` 组合只查询指定源
（失败时才按上面的规则回退）。

> 升级器是后台进程，`talon update` 返回 0 只代表「升级器已启动」。真正的替换结果看
> `<data-dir>/update/last-update.log`，失败时日志会写明原因，升级器自身以非 0 退出。

### 示例

```powershell
# Windows
talon.exe update --check
talon.exe update
talon.exe update --force
talon.exe update --check --mirror atomgit
talon.exe update --base http://127.0.0.1:8080/talon-bin
```

```bash
# Linux（通常需要 root，因为要写安装目录）
sudo talon update --check
sudo talon update
sudo talon update --mirror atomgit
sudo TALON_BASE=http://internal.example/talon-bin talon update
```

## 更新源格式

### 命名源（`github` / `atomgit`）

两个平台都按 Release tag 组织附件：

```text
<source-root>/<tag>/version.json
<source-root>/<tag>/talon-<ver>-<platform>-<arch>.<ext>
```

| 源 | `<source-root>` | 最新 tag 查询 |
|---|---|---|
| github | `https://github.com/kiteoath/talon/releases/download` | `https://api.github.com/repos/kiteoath/talon/releases/latest` |
| atomgit | `https://atomgit.com/kiteoath/talon/releases/download` | `https://api.atomgit.com/api/v5/repos/kiteoath/talon/releases/latest` |

两个 API 都返回 `tag_name`，CLI 用该 tag 拼出 `<source-root>/<tag>/version.json`。
GitHub 额外支持 `.../releases/latest/download/<file>`，CLI 在 GitHub API 不可用时
会退到这个别名；AtomGit **不支持**该别名（`/releases/latest/download/...` 会返回
200 的网页 HTML，而不是附件），所以 AtomGit 必须走上面的 API + tag 路径。

> 实测结论：AtomGit 的附件 URL 与 GitHub 同为
> `https://atomgit.com/<owner>/<repo>/releases/download/<tag>/<file>`。这是用
> AtomGit 公开仓库的实际 Release 附件核对的，不是照搬 GitHub 的假设。
>
> 实现时 `kiteoath/talon` 在两个平台都还没有 Release 附件，无法对 Talon 自身做
> 端到端下载；上述规则是用两个平台的公开仓库真实 Release 核对出来的。发布首个
> Release 时，每个 tag 下必须同时上传 `version.json` 与对应平台的安装包，否则
> `talon update --check` 会明确报「没有 Release」或 `HTTP 404`。

### `version.json`

```json
{
  "version": "0.6.0",
  "published_at": "2026-01-02",
  "notes": "本次更新内容"
}
```

版本号按点分数字比较，允许 `v` 前缀与 `-rc1`/`+build` 后缀（后缀不参与排序）。
非法版本串会直接报错，不会猜测。

安装包文件名由版本与平台推导：

| 平台 | 包名 | 升级器关心的内容 |
|---|---|---|
| windows/amd64 | `talon-<ver>-windows-amd64.zip` | `talon.exe` / `talond.exe` / `talon-ui.exe` / `talon-version.json` / `SHA256SUMS` |
| linux/amd64 | `talon-<ver>-linux-amd64.tar.gz` | `talon` / `install-linux.sh` / service 文件 / `SHA256SUMS` |
| linux/arm64 | `talon-<ver>-linux-arm64.tar.gz` | 同上 |

`version.json` 里的 `url` 字段不参与 CLI 升级；包名固定，避免发布清单和实际产物漂移。

### 显式 `--base`（调试/私有源）

`--base <url>` 保持旧的“目录清单”格式，不再查询 Release API：

```text
<base>/version.json
<base>/<package>
```

它可以指向任意静态文件服务器，也可以同时用 `TALON_BASE` 环境变量指定。
因为这是显式覆盖，主源失败时**不会**自动换到 `github`/`atomgit`。

## 代理

下载代理与 `browser.ensure` 完全一致，复用同一套纯函数与 HTTP client 构造：

1. `config.toml` 的 `browser_proxy`（显式配置优先）；
2. `HTTPS_PROXY`；
3. `HTTP_PROXY`。

显式配置为空时回退环境变量；三者都没有就是直连。代理 URL 非法会直接报错，并在错误里
指出是代理配置问题。代理与 `update_mirror` 正交：Release API、`version.json` 和安装包
都走同一套代理。

## 升级流程

1. `talon update` 按优先级确定源。命名源先查最新 Release tag，再读取
   `<source-root>/<tag>/version.json`，与当前 `protocol.Version` 比较；主源失败时
   自动尝试另一个源。`--base` 直接读 `<base>/version.json`。
2. 选定新版本后，下载到 `<data-dir>/update/<pkg>`（先写 `.part` 再改名）。
3. 解压到 `<data-dir>/update/staging/`，解压前后做校验（见下）。
4. 把当前 `talon` 复制成 `<data-dir>/update/talon-updater[.exe]`。**升级器不能从安装目录
   运行**：Windows 会锁住正在运行的镜像，替换 `talon.exe` 会失败。
5. 用脱离进程树的通道启动升级器：
   `talon update --apply --staging <dir> --data-dir <dir> --install-dir <dir> --parent-pid <pid> --version <ver>`。
6. 父进程 `talon update` 退出。升级器等待父 PID 消失，然后停掉旧进程（Windows 的
   `run-node.ps1` / `run-hub.ps1` wrapper 也会先停，Linux 先 `systemctl stop`）。
7. 逐个替换程序文件：旧文件改名为 `.bak`，新文件写入临时名后原子改名。
8. 拉起新版本：
   - Windows：原来由 wrapper 跑的，重新起 wrapper；否则优先 `talond.exe`，没有则
     `talon.exe`，按旧进程的 `node` / `hub` 角色与 `--port` 参数启动。
   - Linux：停过的 systemd unit 重新 `systemctl start`；否则用新二进制 `setsid` 起
     `node` / `hub`。
9. 成功：删除 `.bak`，日志写「升级完成」；失败：回滚 `.bak` 并尝试拉起旧版本，日志写
    「失败」，升级器退出码 1。
10. `config.toml` 与 `logs/` 在升级过程中既不读取重写也不删除；升级器只碰程序文件。

## 校验规则

- **Windows zip**：包内有 `SHA256SUMS` 时，除 `SHA256SUMS` 自身的每个普通文件都必须在
  清单里，且 sha256 一致。少一个文件、多一个未列文件、哈希不符都会中止。
- **Linux tar.gz**：`SHA256SUMS` 里列出的每个文件都要存在且 sha256 一致；兼容旧包只列
  `talon-linux-<arch>` 的清单。
- **没有 `SHA256SUMS`**：降级为「主程序大小合理（>= 1 MB）+ 解压成功 + 必需主程序存在」，
  不阻塞升级，但发布流程应始终生成 `SHA256SUMS`。
- 安装包解压拒绝绝对路径、`..` 逃逸与符号链接；tar 硬链接延迟到普通文件解压后再建立。

校验失败时**不会启动升级器**，因此现有二进制不会被替换。`cmd/talon/update_test.go`
覆盖了「假包 sha 不符 → 旧二进制内容不变」。

## 失败与回滚

| 失败点 | 行为 |
|---|---|
| 版本检查 / 下载 | `talon update` 非 0，写日志，当前安装不动 |
| SHA256 / 解压 | 同上；staging 可能残留供排查，安装目录不动 |
| 准备/启动升级器 | 同上 |
| 替换某个文件 | 已替换的文件全部回滚 `.bak`，升级器非 0 |
| 新版本启动失败 | 回滚全部程序文件，尝试重新启动旧版本，升级器非 0 |
| `install-windows.ps1 -Upgrade` | 替换失败立即恢复所有 `.bak`，脚本非 0 |
| `install-linux.sh --upgrade` | 二进制先备份 `.bak`，`mv` 失败时改回 |

任何失败都会写 `<data-dir>/update/last-update.log`，不会做成静默成功。

## 脱离子进程：为什么不能用 `Start-Process` / `cmd /c start`

Talon 的 `processTree` 在 Windows 上用 Job Object（`KILL_ON_JOB_CLOSE`）管理命令：
父进程退出、崩溃或主动 kill 时，Job 里的整棵树会被内核杀掉。`Start-Process`、
`cmd /c start`、PowerShell 后台 job 都只是普通子进程，仍然继承 Job，升级器会在父进程
退出的瞬间一起消失——这正是升级机器时反复踩到的坑。

真正的脱离通道在 `internal/executor/detach_windows.go` / `detach_linux.go`：

- **Windows**：
  - 首选 `CreateProcess` 带 `CREATE_BREAKAWAY_FROM_JOB (0x01000000)` +
    `DETACHED_PROCESS (0x8)`。
  - 若 Job Object 不允许 breakaway（`CreateProcess` 拒绝），退回
    `schtasks.exe /Create /SC ONCE ... /Z` + `/Run`：Task Scheduler 从自己的服务创建
    进程，不可能继承调用方的 Job。计划任务兜底不继承调用方环境变量，升级器需要的参数
    全部走命令行。
- **Linux**：`exec.Cmd.SysProcAttr{Setsid: true}`，子进程成为新 session 的 leader，
  没有控制终端；升级器自己写日志，不依赖父进程的 stdio，等价于 `setsid nohup ... &`。

这条通道单独可测：`internal/executor/detach_windows_test.go` 把 helper 进程塞进一个
kill-on-close 的 Job，helper 用 `StartDetached` 启动 `cmd.exe /c ping ...` 后退出；
测试关闭 Job 句柄，再确认孙进程仍存活，最后清理。

### 为什么升级器要先等父进程

Windows 不允许替换正在运行的 `talon.exe`。升级器拿到 `--parent-pid` 后先等待父进程退出
（最多 60 秒），再停旧 node、改文件名。升级器自身是 `<data-dir>/update/` 下的副本，
不在安装目录里，所以它不会锁住要替换的文件。

### systemd 的顺序

Linux 上如果先杀 node 而不停 unit，`Restart=always` 会立刻把旧版本拉起来，和替换过程
打架。升级器先 `systemctl stop talon-node`（以及检测到的 `talon-hub`），等进程退出后
再换文件，最后 `systemctl start`。

## 排障

先看日志：

```text
<data-dir>/update/last-update.log
```

常见原因：

- **网络不通**：错误里会明确写 `网络错误（GET <url>）`，并带上底层原因（DNS、TLS、
  超时等）。先确认 `--mirror` 选的是哪个源，再检查 `browser_proxy` / `HTTPS_PROXY`。
- **HTTP 403 / 404**：命名源先检查 Release 是否真的有对应 tag 与 `version.json` 附件；
  `--base` 模式则检查 `<base>/version.json` 与包名。
- **版本没比对成**：错误会写 `版本号比对失败` 或 `版本清单解析失败`，与网络错误区分开。
- **sha256 不匹配**：包在传输中损坏，或发布时 `SHA256SUMS` 与文件不是同一次构建。
- **代理失败**：在设置页填 `browser_proxy`，或设置 `HTTPS_PROXY`；错误信息会显示
  使用的是哪个代理（只显示 host:port，不带凭据）。
- **Windows 替换被占用**：确认没有手工启动的 `talon.exe` / `talond.exe` / `talon-ui.exe`
  仍在安装目录；升级器会枚举并停止它们，但外部锁（杀软、调试器）仍可能阻止改名。
- **Linux 权限不足**：`/usr/local/bin` 与 `/var/lib` 通常需要 root。
- **升级器没跑起来**：检查 `<data-dir>/update/talon-updater*` 是否存在、是否有执行权限；
  Windows 计划任务兜底可用 `schtasks /Query /TN TalonUpdate-*` 排查。

## 测试

```bash
go test ./cmd/talon -run 'Update|Detach' -count=1
go test ./internal/executor -run Detach -count=1
go test ./internal/config -run UpdateMirror -count=1
go test ./internal/ui -run UpdateMirror -count=1
```

`cmd/talon/update_mirror_test.go` 用两个 `httptest` 假源覆盖：`--mirror` 覆盖
`config.toml`、`--base` 覆盖 `--mirror`、主源 404 自动回退、主源包校验失败自动
回退、两个都失败时错误含两个源名，以及网络失败与版本比对失败的区分。

测试全部用 `httptest` 和临时目录，不访问真实站点，不碰生产 data-dir。
