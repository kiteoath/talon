# 安装 Talon（安装包口径）

Talon 现在**只通过安装包安装和升级**。不再提供、也不再推荐：

```bash
# 已废弃，不要再用
curl -fsSL https://.../install-linux.sh | bash
irm https://.../install.ps1 | iex
```

在线一键脚本的问题很实际：网络不稳会装到一半、版本不可控、下载内容无法和发布清单
逐字节校验。安装包是唯一的发布物，升级也走同一个安装包。

## Windows

安装包：`talon-<version>-windows-amd64.zip`

```
talon.exe              CLI（hub / node / pair / doctor / ui / restart / update）
talond.exe             后台节点（GUI 子系统，登录自启不弹黑窗）
talon-ui.exe           设置窗口
talon-version.json     版本清单
install-windows.ps1    全新安装 / -Upgrade 升级
uninstall-windows.ps1  卸载
README.txt             包内说明
SHA256SUMS             每个文件的 sha256
```

### 全新安装

```powershell
# 解压后，在解压目录打开 PowerShell（建议管理员）
powershell -ExecutionPolicy Bypass -File install-windows.ps1
```

默认装到 `C:\Programs\talon`，可加 `-InstallDir "D:\Talon"`。装完用开始菜单
「Talon → 打开节点设置」填 Hub 地址与令牌/配对码，或：

```powershell
talon.exe node --data-dir C:\Programs\talon --pair 'XXXX-XXXX'
```

### 用安装包升级（保留配置）

```powershell
# 解压新版本 zip，在解压目录执行
powershell -ExecutionPolicy Bypass -File install-windows.ps1 -Upgrade
```

`-Upgrade` 的行为：

- 保留 `config.toml` 和 `logs\`；只替换 `talon.exe` / `talond.exe` / `talon-ui.exe` /
  `talon-version.json`。
- 旧文件先改名成 `.bak`；任意一步失败会把所有文件改回来，并以非 0 退出。
- **不重写自启项**，除非显式加 `-Autostart`。
- 不重建开始菜单快捷方式；不弹自启询问。

### 节点自升级（推荐）

```powershell
talon.exe update --check
talon.exe update
```

下载、SHA256 校验、替换、重启由 Talon 自己完成，不需要人工传文件。详见 `UPDATE.md`。

子进程会脱离 Talon 的进程树，因此即使 Talon 被 Job Object 清理，升级器也能跑完。

## Linux

安装包：`talon-<version>-linux-<arch>.tar.gz`（amd64 / arm64），或
`talon_<version>_<arch>.deb`。

### tar.gz 全新安装

```bash
tar xzf talon-0.5.0-linux-amd64.tar.gz
cd talon-0.5.0-linux-amd64
chmod +x install-linux.sh verify-linux.sh talon
sudo ./install-linux.sh --pair 'XXXX-XXXX'
```

默认**只使用同目录安装包里的二进制，不联网**。`--online` 只是显式逃生口，不再宣传。
root 装到 `/opt/talon`（数据 `/var/lib/talon`），普通用户装到 `~/.talon`。

### 用安装包升级

```bash
tar xzf talon-<new-version>-linux-amd64.tar.gz
cd talon-<new-version>-linux-amd64
sudo ./install-linux.sh --upgrade
```

`--upgrade`：

- 保留 `/var/lib/talon` 与 `/etc/talon`，不写 `config.toml`、不重新配对；
- 只替换 `/usr/local/bin/talon`（旧 tar 包布局则替换 `/opt/talon/talon`）和
  `talon-node.service`；
- 旧二进制备份为 `.bak`，替换失败回滚。

### .deb 安装 / 升级

```bash
sudo apt install ./talon_<version>_amd64.deb
# 未配置令牌时 postinst 只 enable 不启动：
sudo talon node --data-dir /var/lib/talon --pair 'XXXX-XXXX'   # 成功后 Ctrl-C
sudo systemctl start talon-node
```

升级可继续用 `sudo apt install ./talon_<new>.deb`；也可以让节点自己升级（见下）。

### 节点自升级（推荐）

```bash
sudo talon update --check
sudo talon update
```

升级器会停 systemd unit（如果有）→ 替换二进制 → 再启动；配置和日志原样保留。

## 校验安装包

每个包都有 `SHA256SUMS`：

```bash
# Linux
sha256sum -c SHA256SUMS

# Windows PowerShell
Get-FileHash .\talon.exe -Algorithm SHA256
# 与 SHA256SUMS 里对应行比对
```

`talon update` 在校验失败时**不会替换任何现有二进制**，并在
`<data-dir>/update/last-update.log` 留下原因。

## 装完自检

```powershell
talon.exe doctor --data-dir C:\Programs\talon
```

```bash
sudo talon doctor --data-dir /var/lib/talon
./verify-linux.sh ./talon
```

## 目录与数据

| 平台 | 程序 | 配置 | 日志 |
|---|---|---|---|
| Windows | `C:\Programs\talon` | `<安装目录>\config.toml` | `<安装目录>\logs\` |
| Linux tar.gz | `/opt/talon/talon` 或 `/usr/local/bin/talon` | `/var/lib/talon/config.toml` | `/var/lib/talon/logs/` |
| Linux .deb | `/usr/local/bin/talon` | `/var/lib/talon/config.toml`（模板在 `/etc/talon`） | `/var/lib/talon/logs/` |

升级永远不会删除 `config.toml` 或 `logs/`。`talon update` 的工作目录是
`<data-dir>/update/`，里面的 `last-update.log` 是排障入口。

## 卸载

### 设置窗口入口

节点设置窗口「关于 → 危险操作 → 卸载 Talon」提供图形化卸载入口（安装器提供
卸载脚本时才会显示按钮；绿色安装找不到脚本时只提示手工删除安装目录，不显示
假按钮）：

1. 第一次确认说明影响：删除程序文件、自启项、快捷方式并停止节点；默认保留
   `config.toml` 与 `logs/`，可选择「同时删除配置与日志」。
2. 第二次确认要求输入节点名或 `DELETE` 才会继续。
3. 实际卸载走安装器自带的卸载路径，不在 UI 里直接删文件：
   - Windows：以脱离进程树的方式调用安装目录的 `uninstall-windows.ps1`
     （必要时传 `-PurgeData`），设置窗口可能随后被关闭；
   - Linux（.deb）：`systemctl stop talon-node && apt remove talon`（不保留数据时
     用 `apt purge talon`）；
   - Linux（tar.gz 安装）：停止/禁用 `talon-node`、移除自启项与
     `/usr/local/bin/talon`；未检测到安装目录时提示手工卸载。

### 手工卸载

Windows：

```powershell
powershell -ExecutionPolicy Bypass -File uninstall-windows.ps1
# 连数据一起删：-PurgeData
```

Linux：

```bash
sudo systemctl disable --now talon-node
sudo rm -f /etc/systemd/system/talon-node.service
sudo systemctl daemon-reload
# .deb: sudo apt remove talon（purge 才删 /var/lib/talon）
sudo rm -rf /opt/talon /var/lib/talon
```

## 相关文档

- `UPDATE.md`：`talon update` 的完整用法、升级流程、校验规则、回滚与脱离子进程的坑。
- `DEPLOY.md`：构建安装包、部署布局、计划任务。
- `LINUX.md`：Linux 能力与已知边界。
