# Talon {{VERSION}} — Linux {{ARCH}} 分发包

构建日期 {{DATE}}。二进制静态链接（`CGO_ENABLED=0`），不依赖 glibc：Debian / Ubuntu /
CentOS / Rocky / Alpine 都能直接跑。

## 里面有什么

```
talon-linux-{{ARCH}}      node / hub / doctor / pair 全部子命令（11 MB 左右）
talon                     同一个二进制的短名（硬链接，不额外占空间）
install-linux.sh          安装/升级脚本：写配置 + systemd（或 nohup）常驻 + 配对
verify-linux.sh           冒烟测试：起临时 hub/node 自测，不碰真 hub
talon-node.service        node 的 systemd 单元（参考件，install-linux.sh 自己也会写一份）
talon-hub.service         hub 的 systemd 单元（只给自建 hub 的机器用）
talon-version.json        版本清单（version / published_at / notes）
README.md                 本文件
SHA256SUMS                包内每个文件的 sha256
```

`talon-linux-{{ARCH}}` 的 sha256：`{{SHA256}}`

校验：

```bash
sha256sum -c SHA256SUMS
```

## 安装 A：安装包（推荐）

`install-linux.sh` **默认只从同目录的安装包取二进制，全程不联网**。在线下载只保留
`--online` 逃生口，不推荐使用。

```bash
tar xzf talon-{{VERSION}}-linux-{{ARCH}}.tar.gz
cd talon-{{VERSION}}-linux-{{ARCH}}
chmod +x install-linux.sh verify-linux.sh talon

# 先在 hub 侧生成一次性配对码（10 分钟有效），再在目标机：
sudo ./install-linux.sh --pair 'XXXX-XXXX'
```

root 身份安装时：优先挑持久盘（容器场景），找不到才退回 `/opt/talon`（数据 `/var/lib/talon`）；
有 systemd 就写 `talon-node.service` 并 enable，没有就 `nohup` + `crontab @reboot`。
普通用户安装到 `~/.talon`。

常用参数：

| 参数 / 变量 | 作用 |
|---|---|
| `--pair CODE` / `TALON_PAIR` | 一次性配对码（推荐），与 `TALON_TOKEN` 二选一 |
| `--upgrade` | 升级：保留数据与配置，只换二进制和 unit |
| `--online` | 显式允许在线下载二进制（逃生口，不推荐） |
| `TALON_TOKEN` | 已有节点令牌 `tln_...` |
| `TALON_NAME` | 节点显示名，默认 `hostname` |
| `TALON_HUB` | hub 地址，默认 `wss://dashboard.kites.zone/talon-hub` |
| `TALON_DIR` | 覆盖全新安装的安装目录（升级不使用） |
| `TALON_NO_START=1` | 只铺文件、写配置，不启动（先验证再切换） |
| `TALON_NO_UI=1` | 本包不含 `talon-ui`，此项恒为跳过 |

## 升级

推荐让节点自己升级（下载、SHA256 校验、替换、重启全自动）：

```bash
sudo talon update --check     # 只看当前/最新版本
sudo talon update             # 有新版就升级并重启
sudo talon update --force     # 版本相同也重装（修复损坏的安装）
```

升级包来自 `https://dashboard.kites.zone/talon-bin`，可用 `--base` 或 `TALON_BASE` 覆盖；
下载代理与 `browser.ensure` 一致（`config.toml` 的 `browser_proxy` → `HTTPS_PROXY` →
`HTTP_PROXY`）。详见仓库 `UPDATE.md`。

也可以离线用新安装包升级：

```bash
tar xzf talon-{{VERSION}}-linux-{{ARCH}}.tar.gz
cd talon-{{VERSION}}-linux-{{ARCH}}
sudo ./install-linux.sh --upgrade
```

`--upgrade` 会保留 `/var/lib/talon`（令牌、node_id、日志）与 `/etc/talon`，只替换
`/usr/local/bin/talon`（旧 tar 包安装在 `/opt/talon` 时替换那里的二进制）和
`talon-node.service`。旧二进制会先备份为 `.bak`，替换失败会改回来。

## 安装 B：手工（已有令牌）

```bash
sudo install -m 755 talon /opt/talon/talon
sudo install -d -m 755 /var/lib/talon
sudo install -m 600 /dev/null /var/lib/talon/config.toml
sudo tee /var/lib/talon/config.toml >/dev/null <<'EOF'
hub  = "wss://dashboard.kites.zone/talon-hub"
name = "my-node"
token = "tln_..."
EOF
sudo install -m 644 talon-node.service /etc/systemd/system/talon-node.service
sudo systemctl daemon-reload && sudo systemctl enable --now talon-node
```

`config.toml` 必须 600：里面有节点令牌。`talon node` 只从 `<data-dir>/config.toml` 读配置。

## 装完先自测

```bash
sudo /opt/talon/talon doctor --data-dir /var/lib/talon   # platform=linux + 能力表
./verify-linux.sh /opt/talon/talon                       # 六组端到端（需要 python3）
```

`verify-linux.sh` 自己起一个临时 hub 和临时 node（127.0.0.1 随机端口），跑完自己清理，
不接触真 hub。输出全绿说明这个平台的执行能力是真的可用。

## .deb 安装（可选）

同一套代码另有 Debian 包（`talon_<version>_<arch>.deb`），装入
`/usr/local/bin/talon`、`/lib/systemd/system/talon-node.service`、`/etc/talon/`：

```bash
sudo apt install ./talon_{{VERSION}}_{{ARCH}}.deb
# 未配置令牌时 postinst 只 enable 不启动：
sudo talon node --data-dir /var/lib/talon --pair 'XXXX-XXXX'   # 配对成功后 Ctrl-C
sudo systemctl start talon-node
```

两个包是同一份二进制，只是安装位置不同：tar.gz 装到 `/opt/talon`（数据 `/var/lib/talon`），
.deb 装到 `/usr/local/bin/talon`（数据同样是 `/var/lib/talon`），且 .deb 的 unit 在 postinst
里已经 enable。两种布局都支持 `talon update`。

## 卸载

```bash
sudo systemctl disable --now talon-node
sudo rm -f /etc/systemd/system/talon-node.service
sudo systemctl daemon-reload
sudo rm -rf /opt/talon /var/lib/talon
```

## 没包含什么

- **`talon-ui`**（设置窗口，Wails + WebKitGTK）：动态链接 `libwebkit2gtk-4.1`，只在有桌面的
  机器上才有意义，单独发布。缺了不影响 node 运行，只是托盘菜单里的「打开设置」置灰。
- **hub 的 Web 面板**：hub 只提供管理 API（默认绑 127.0.0.1:18790）。

## 已知边界

- 只支持 **X11** 的 `screen.snapshot` / `computer.act`；Wayland 下这两项不声明（正常降级）。
- 纯服务器（无 X11 / 无 D-Bus）只上报 5 项能力，不是装坏了。
- systemd 单元只开 `NoNewPrivileges=true`：node 的职责就是执行任意命令，`ProtectSystem` /
  `PrivateTmp` 会让 `fs.write`、编译类命令失效。需要 `sudo` 时把它也注释掉。
- 令牌错误时 node 会以退出码 1 退出，`Restart=on-failure` 会反复拉起 → 先 `systemctl stop`，
  改好 `config.toml` 再 `start`。
- `talon update` 需要写安装目录与数据目录；Linux 上通常要 `sudo`。升级过程只替换程序文件，
  不删除 `config.toml` 和 `logs/`。

更多细节见仓库的 `INSTALL.md`、`UPDATE.md`、`DEPLOY.md`（含「Linux 安装包构建」一节）与 `LINUX.md`。
