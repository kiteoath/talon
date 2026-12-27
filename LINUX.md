# Linux 节点

Linux 节点与 Windows 节点**能力完全对齐**（9 项），实现走 X11 + D-Bus，不依赖 cgo、不调用任何外部命令。

## 能力与依赖

| 能力 | 实现 | 依赖 |
|---|---|---|
| `sys.info` / `shell.exec` / `fs.*` / `process.manage` | Go 标准库 | — |
| `screen.snapshot` | X11 `GetImage`（ZPixmap → RGBA） | X11 显示 |
| `computer.act` | XTest `FakeInput` | X11 显示 |
| `notify` | D-Bus `org.freedesktop.Notifications` | D-Bus 会话总线 |
| PTY（`shell.exec` 的 `pty:true`） | `openpty`（`/dev/ptmx`） | — |

## 平台探测与降级

启动时判定，决定 `Caps` 里出不出现 GUI 能力：

1. `DISPLAY` 环境变量；为空则扫 `/tmp/.X11-unix/X*` 取编号最小的；
2. `XAUTHORITY`：环境变量 → `$HOME/.Xauthority` → `/tmp/.Xauthority`；
3. 能连上并完成 X 握手 → 声明 `screen.snapshot` + `computer.act`，否则不声明；
4. `notify` 同理，看能否连上 D-Bus 会话总线。

连不上时不是 panic，而是明确错误：

```
{"error":"DESKTOP_UNAVAILABLE"}
{"error":"NOTIFY_UNAVAILABLE"}
```

纯服务器（无 X11）装上去就只有 5 项能力，`doctor` 里能直接看到。

## 坐标与按键

- 坐标是**根窗口绝对坐标**，与 Windows 的虚拟桌面坐标同语义；
- `type` 优先用系统键盘映射里**已有**的 keycode（ASCII 不需要改映射）；
- 中文等不在映射里的字符：Unicode keysym（`0x01000000 | codepoint`）临时映射到一个空闲 keycode。

### 中文输入的两个坑（都已修，别改回去）

1. **必须用 legacy keysym 命中已有 keycode**：系统键盘映射里 ASCII 存的是 `0x61`，而 `x11KeysymForRune` 给的是 `0x01000061`，拿后者去查永远查不到，所有字符都会退化成临时映射。
2. **临时映射的还原时机**：按键发出后要等 **60ms** 再还原，然后才映射下一个字符。
   - 还原太早（<20ms）：客户端还没处理按键，映射已变回 `NoSymbol` → 字符被丢弃；
   - 还原太晚 / 不还原：下一个字符的映射抢先改写同一条映射 → 客户端拿后一个字符的解析前一个按键，整段错位（实测 `中文输入` 变成 `文输入入`）。

代价是中文输入约 95ms/字符（10 个字 ~1 秒），可接受。

## 已知限制

- **只支持 X11**。Wayland 下 `XGetImage` 与 `XTest` 都不可用，节点不会声明这两项能力（当前实现在 Wayland 会话里表现为能力缺失，不是崩溃）。
- `type` 走 XTest 注入，目标应用必须接受 XTest 事件；极少数应用会过滤合成事件。
- 无 systemd 的环境（容器）用 `nohup` 常驻，容器重建后需重新拉起。

## 设置窗口 talon-ui

托盘菜单里的「打开设置」调的就是它。它是 Wails + WebKitGTK 壳，打包的是同一份 H5 前端，**与 node 分开构建、分开发布**：

- 文件名固定 `talon-ui`（无扩展名），`findUIBinary` 只在 `<talon 所在目录>/talon-ui` 这类位置找；
- 找不到时菜单项自动置灰（`CanOpenConfig=false`，启动时判定一次，所以补上二进制后**要重启 node** 才会变亮）；
- 缺它不影响节点任何能力，只少一个图形设置入口。

### 构建（必须在 Linux 上做）

Wails 依赖 cgo + 系统 WebKitGTK，**不能交叉编译**。Debian 13 / Ubuntu 24.04 一类发行版：

```bash
sudo apt install -y build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev
# Go 1.27.4 + wails CLI
curl -fsSL -o go.tgz https://mirrors.aliyun.com/golang/go1.27.4.linux-amd64.tar.gz
sudo rm -rf /usr/local/go && sudo tar -C /usr/local -xzf go.tgz
export PATH=/usr/local/go/bin:$HOME/go/bin:$PATH GOPROXY=https://goproxy.cn,direct
go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.1

cd cmd/talon-ui
wails build -platform linux/amd64 -tags webkit2_41 -clean
# 产物 build/bin/talon-ui，约 11.7 MB
```

**`-tags webkit2_41` 不能省。** Wails v2 默认按 `webkit2gtk-4.0` 调 pkg-config，而 Debian 13 只提供 4.1，漏掉这个 tag 会直接报 `Package webkit2gtk-4.0 was not found`。前端用 `frontend/dist` 的预构建产物（`wails.json` 里 install/build 都是空串），不需要 npm。

### 部署与分发

```bash
install -m 755 build/bin/talon-ui /opt/talon/talon-ui    # 与 talon 同目录
```

分发件在 `https://dashboard.kites.zone/talon-bin/talon-ui-linux-amd64`，`install-linux.sh` 默认随之拉取（`TALON_NO_UI=1` 可跳过）。二进制动链 `libwebkit2gtk-4.1.so.0` / `libgtk-3.so.0`，目标机只需运行时库（装过 `libwebkit2gtk-4.1-dev` 的机器一定具备，纯服务器上可只装 `libwebkit2gtk-4.1-0`）。

**离线包**：脚本优先用**同目录**的 `talon-linux-$ARCH` / `talon-ui-linux-$ARCH`，找不到才走 `TALON_BASE` 下载——把二进制和脚本一起 scp 过去就是完整离线安装，一个字节都不联网（`TALON_BASE` 指到死地址也能装成，已实测）。

真机实测（Debian 13 + XFCE + Xvnc）：窗口 900×640，六个页面全部渲染正常，节点头显示 `rcoder-app-builder-518-0`、Hub 与令牌状态均正确。

## 验收

```bash
python scripts/verify/verify-linux-caps.py            # 连生产 hub，对 Linux 节点逐项验证
python scripts/verify/verify-linux-caps.py --node <名字>
```

覆盖 29 项，含：能力表对齐、截图尺寸与非黑判定、jpeg 缩放、fs 读写回读、
process 全流程、**真开 xterm 窗口点进去打中文再读回文件**、notify、
**PTY 真 TTY（`/dev/pts/N` + `[ -t 0 ]`）**、参数校验。

真机结果：**29/29 ALL PASS**（Debian 13 + XFCE + Xvnc 1400x1050）。
