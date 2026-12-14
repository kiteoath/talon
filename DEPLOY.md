# 部署与自启（Windows）

## 目录布局

```
C:\Programs\talon\            hub 数据目录 + 二进制
  talon.exe                   CLI（hub / node / pair / doctor / ui / restart）
  talon-ui.exe                node 本机 UI（Wails + WebView2）
  config.toml                 hub 配置（node_token）
  hub.json                    hub 状态（节点表、封禁表）
  logs\                       日志 talon-YYYYMMDD.log
  node\                       node 数据目录
    config.toml               hub / token / name
  run-hub.ps1                 自监督启动器（hub）
  run-node.ps1                自监督启动器（node）
  install-autostart.ps1       注册计划任务（幂等，可重复跑）
  talon-*.exe.bak             历史版本备份
```

## 计划任务

| 任务 | 触发 | 身份 | 行为 |
|---|---|---|---|
| `Talon Hub` | 登录后 30 秒 | Administrator / Interactive / Highest | `run-hub.ps1` |
| `Talon Node` | 登录后 45 秒 | Administrator / Interactive / Highest | `run-node.ps1` |

注册：`powershell -NoProfile -ExecutionPolicy Bypass -File C:\Programs\talon\install-autostart.ps1`

### 为什么是 Interactive 而不是服务

`screen.snapshot`、`computer.act`、`notify` 需要真实的交互桌面。服务永远跑在
Session 0，截图会得到黑屏、UIAutomation 枚举不到窗口。本机已开自动登录
（`AutoAdminLogon=1`），重启后会自行登录并触发 LogonTrigger，不需要人工介入。

代价：**注销会带走会话**，任务随之停止。RDP 断开不影响（会话仍在）。

### 两个必须的设置

- `ExecutionTimeLimit = PT0S`：前台常驻的 action 默认 72 小时会被任务计划杀掉
  （`LastTaskResult=267014`）。
- **自愈在 wrapper 内部**：`run-hub.ps1` / `run-node.ps1` 是 `while` 循环，进程退出
  5 秒后重新拉起。不能依赖任务计划的 RestartOnFailure——实测强杀后
  `LastTaskResult=4294967295 (0xFFFFFFFF)`，被视为"被终止"而不是"失败"，重启策略不触发。

### 幂等保护

`run-hub.ps1` 先探测 18790 是否已有人 LISTENING，是则 `exit 0`，避免和手工启动的
实例抢端口（Windows 下两个 hub 抢端口只会让后来的静默退 1）。

## 常用命令

```powershell
# 状态
Get-ScheduledTask -TaskName 'Talon*' | Select-Object TaskName, State
Get-ScheduledTaskInfo -TaskName 'Talon Hub' | Select-Object LastRunTime, LastTaskResult
powershell -NoProfile -Command "Get-CimInstance Win32_Process -Filter \"Name='talon.exe'\" | Select ProcessId,CommandLine"

# 重启（走任务，不要直接杀进程后手工起）
schtasks /end /tn "Talon Hub"; Start-Sleep 2; schtasks /run /tn "Talon Hub"
schtasks /end /tn "Talon Node"; Start-Sleep 2; schtasks /run /tn "Talon Node"

# 健康
curl http://127.0.0.1:18790/health
```

## 已验证（2026-12-07）

| 项 | 结果 |
|---|---|
| 任务拉起 hub | ✅ `/health` 200，PID 在 session 1 |
| 任务拉起 node + 三节点上线 | ✅ local / PC-QianYu / 0CADHJAE-VM9NFC |
| 桌面无残留控制台窗口 | ✅ `-WindowStyle Hidden` |
| GUI 能力 | ✅ 截图返回真实桌面（非黑屏） |
| 强杀 hub → 自愈 | ✅ 10 秒内恢复 |
| 强杀 node → 自愈 | ✅ 5 秒内恢复并重新上线 |

## 换版本时

首选节点自升级（下载、SHA256 校验、替换、重启全自动）：

```powershell
talon.exe update --check
talon.exe update
```

也可以手工用安装包升级（保留 `config.toml` 与 `logs\`）：

```powershell
# 解压新版本 zip 后
powershell -ExecutionPolicy Bypass -File install-windows.ps1 -Upgrade
```

只有排障时才按下面的旧流程手工停任务、换文件：

1. 停任务：`schtasks /end /tn "Talon Hub"` / `"Talon Node"`；
2. 确认 talon.exe 没被占用（wrapper 会立刻重启它，所以先 end 任务再换文件）；
3. 备份旧版为 `talon-<版本>-<特性>.exe.bak`，覆盖新二进制；
4. `schtasks /run` 起回来，跑一遍对应的 `verify-*.py` 与生产冒烟。

---

# Linux 安装包构建

Linux 运行侧（装到哪、systemd、能力降级、排查）见 `LINUX.md`；这里只讲**怎么把仓库变成可分发的东西**。
版本号只有一个来源：`deploy/talon-version.json` 的 `version` 字段，两个脚本都从那里读，改版本只改这一处。

## 两个脚本

| 脚本 | 产物 | 谁用 |
|---|---|---|
| `deploy/build-linux-tarball.sh` | `dist/talon-<version>-linux-<arch>.tar.gz`（amd64 + arm64）+ `dist/talon-linux-<arch>` | 离线机器、安装包安装/升级；不再用于在线一键脚本 |
| `deploy/build-linux-deb.sh` | `dist/talon_<version>_<arch>.deb` | Debian / Ubuntu，`apt install ./xxx.deb` |

两个脚本都是**幂等**的：重建 `dist/.stage*/` 里的暂存目录、覆盖同名产物；任何一步失败都非 0 退出。
交叉编译不需要 Linux 机器，Windows 也能跑。克隆下来若没有执行位，先
`chmod +x deploy/build-linux-tarball.sh deploy/build-linux-deb.sh`（或直接 `bash deploy/...`）。

```bash
# Windows（git-bash）
export PATH="/c/Programs/go/bin:$PATH"
export GOCACHE="C:/Projects/talon/.gocache"
./deploy/build-linux-tarball.sh                       # amd64 + arm64
./deploy/build-linux-deb.sh                           # amd64

# Linux / macOS
./deploy/build-linux-tarball.sh
./deploy/build-linux-deb.sh
```

只出一个架构 / 换产物目录：

```bash
TALON_ARCHES=amd64 ./deploy/build-linux-tarball.sh
TALON_DEB_ARCHES="amd64 arm64" ./deploy/build-linux-deb.sh
TALON_DIST=/tmp/talon-dist ./deploy/build-linux-tarball.sh
```

要**逐字节可复现**（两次构建 sha256 相同），把时间戳钉死：

```bash
TALON_SOURCE_DATE_EPOCH=1765000000 ./deploy/build-linux-tarball.sh
TALON_SOURCE_DATE_EPOCH=1765000000 ./deploy/build-linux-deb.sh
```

不设置时用文件自身 mtime / 当前时间，产物内容一致但字节不同（幂等 ≠ 逐字节相同）。

## tar.gz 里有什么

```
talon-<version>-linux-<arch>/
  talon-linux-<arch>      go build -trimpath -ldflags "-s -w"，CGO_ENABLED=0，静态链接
  talon                   同一 inode 的硬链接（tar 里是 link 条目，不占第二份体积）
  install-linux.sh        安装/升级脚本（默认只从本地包取二进制）
  verify-linux.sh         冒烟测试（临时 hub + 临时 node）
  talon-node.service      node 单元参考件
  talon-hub.service       hub 单元参考件
  talon-version.json      版本清单
  README.md               本包专属说明（由 deploy/README-linux-tarball.md 渲染，含 sha256）
  SHA256SUMS              包内每个文件的校验和
```

顶层就是一个 `talon-<version>-linux-<arch>/` 目录，解包不会把文件撒到当前目录。

**为什么用 python3 打 tar 而不是 `tar czf`**：Windows 上 MSYS 的 `chmod` 基本是空操作，
`tar czf` 会把二进制记成 `0644`，解包后 `./talon` 不可执行。脚本用 `python3` 的 `tarfile`
显式写死 `0755`（二进制与 `*.sh`）/`0644`（其余）和 `root:root`；没有 python3 时退回
`tar`，并在输出里提示权限可能不对。

## .deb 里有什么

```
/usr/local/bin/talon                       0755
/lib/systemd/system/talon-node.service     ExecStart=/usr/local/bin/talon node --data-dir /var/lib/talon
/etc/talon/config.toml.example             配置模板（0644）
/etc/talon/README                          装了什么、配置在哪、怎么配对（0644）
/usr/share/doc/talon/README.md             包内说明
/usr/share/doc/talon/copyright
```

- `postinst`：建 `/var/lib/talon`，`systemctl daemon-reload` + `enable talon-node`；
  **只有 `/var/lib/talon/config.toml` 里已经有 token 才 `restart`**，否则只提示怎么配对——
  避免 `Restart=always` 对着空配置反复失败。
- `prerm`：`stop` + `disable`；`postrm`：`daemon-reload`，只有 `purge` 才删 `/var/lib/talon`。
- `conffiles`：`/etc/talon/config.toml.example`、`/etc/talon/README`。
- unit 由 `deploy/talon-node.service` 经 sed 换掉 `ExecStart` 路径生成，不维护第二份。

打包器：

- 有 `dpkg-deb` → `dpkg-deb --root-owner-group -Zgzip --build`，并用 `--info` / `--contents` 打印；
- 没有 `dpkg-deb`（本机 Windows 就是这种情况）→ 脚本用 `python3` 直接写 ar 容器
  （`debian-binary` + `control.tar.gz` + `data.tar.gz`，与 dpkg-deb 同格式），权限同样写死，
  打完后**自己回读解包自检**：ar 成员顺序与长度、control 必填字段、四个关键路径、二进制
  执行位与字节数、`md5sums` 与实际内容逐条比对。任一项不符非 0 退出。
- 强制指定：`TALON_DEB_BUILDER=dpkg|python`。

⚠️ 在没有 `dpkg-deb` 的机器上生成的 .deb 只做过结构自检，**没有真的 `dpkg -i` 过**；
第一次上生产前，建议在目标发行版上跑一遍 `sudo apt install ./talon_<version>_<arch>.deb`，
确认 `systemctl status talon-node` 与 `talon doctor --data-dir /var/lib/talon`。

## 装 / 验 / 卸

```bash
# tar.gz
tar tzf dist/talon-0.5.0-linux-amd64.tar.gz           # 看结构
tar xzf dist/talon-0.5.0-linux-amd64.tar.gz -C /tmp
cd /tmp/talon-0.5.0-linux-amd64
sudo ./install-linux.sh --pair 'XXXX-XXXX'

# 升级（保留 /var/lib/talon 与 /etc/talon）
sudo ./install-linux.sh --upgrade
# 或让节点自动检查、下载、校验、替换、重启
sudo talon update --check && sudo talon update

# deb
sudo apt install ./dist/talon_0.5.0_amd64.deb
sudo talon node --data-dir /var/lib/talon --pair 'XXXX-XXXX'   # 配对成功后 Ctrl-C
sudo systemctl start talon-node
talon doctor --data-dir /var/lib/talon

# 卸载
sudo apt remove talon      # 保留 /var/lib/talon（令牌、node_id）
sudo apt purge talon       # 连数据目录一起删
```

## 构建脚本的已知边界

- `dist/talon-linux-<arch>` 是单独二进制，保留给显式的 `install-linux.sh --online` 逃生口；
  默认安装与 `talon update` 都只使用安装包。只跑 `build-linux-deb.sh` 不会更新它。
- `.deb` 装到 `/usr/local/bin` 不符合 Debian Policy（policy 建议 `/usr/bin`），这是需求指定的
  路径；包名 `talon` 足够独特，暂不担心冲突。
- 两个包都**不含 `talon-ui`**（Wails + WebKitGTK，动态链接，单独发）。
- `verify-linux.sh` 依赖 `python3`（不需要 jq）。
