#!/usr/bin/env bash
# Talon Node — Linux 安装包安装 / 升级
#
# 安装（默认只从本地安装包安装，不联网下载二进制）：
#   tar xzf talon-<ver>-linux-<arch>.tar.gz
#   cd talon-<ver>-linux-<arch>
#   chmod +x install-linux.sh verify-linux.sh talon
#   sudo ./install-linux.sh --pair 'XXXX-XXXX'
#
# 升级（保留 /var/lib/talon 与 /etc/talon，只替换二进制和 systemd 单元）：
#   sudo ./install-linux.sh --upgrade
#   节点自己升级：sudo talon update
#
# 可选参数：
#   --pair CODE   一次性配对码（仅全新安装用）
#   --upgrade     升级语义：保留数据目录与配置，不写 config.toml/自启项
#   --online      显式允许从 TALON_BASE 下载二进制（逃生口，不推荐）
#   --help        显示本帮助
#
# 环境变量：
#   TALON_PAIR   一次性配对码（推荐，10 分钟有效，装完自动换本机专属令牌）
#   TALON_TOKEN  已有节点令牌 tln_...（与 TALON_PAIR 二选一）
#   TALON_NAME   节点显示名，默认用 hostname
#   TALON_HUB    hub 地址，默认 wss://dashboard.kites.zone/talon-hub
#   TALON_DIR    安装目录，默认 root 装 /opt/talon，普通用户装 ~/.talon
#   TALON_NO_UI  =1 跳过 talon-ui（设置窗口，依赖 WebKitGTK，体积 11MB）
#   TALON_NO_START=1 只铺文件、不启动（升级时同样生效）
set -euo pipefail

HUB="${TALON_HUB:-wss://dashboard.kites.zone/talon-hub}"
PAIR="${TALON_PAIR:-${TALON_PAIR_CODE:-}}"
TOKEN="${TALON_TOKEN:-}"
BASE="${TALON_BASE:-https://dashboard.kites.zone/talon-bin}"
NODE_NAME="${TALON_NAME:-$(hostname 2>/dev/null || echo talon-node)}"
NO_START="${TALON_NO_START:-0}"
UPGRADE=0
ONLINE=0

say() { printf '%s\n' "$*"; }
die() { printf '\n[失败] %s\n' "$*" >&2; exit 1; }

usage() {
  sed -n '2,27p' "$0" | sed 's/^# \{0,1\}//'
}

while [ $# -gt 0 ]; do
  case "$1" in
    --pair)
      [ $# -ge 2 ] || die "--pair 后面需要配对码"
      PAIR="$2"
      shift 2
      ;;
    --pair=*)
      PAIR="${1#--pair=}"
      shift
      ;;
    --upgrade)
      UPGRADE=1
      shift
      ;;
    --online)
      ONLINE=1
      shift
      ;;
    --help | -h)
      usage
      exit 0
      ;;
    *)
      die "未知参数：$1（支持 --pair CODE / --upgrade / --online / --help）"
      ;;
  esac
done

case "$HUB" in ws://* | wss://*) ;; *) die "TALON_HUB 必须以 ws:// 或 wss:// 开头" ;; esac

case "$(uname -m)" in
  x86_64 | amd64) ARCH=amd64 ;;
  aarch64 | arm64) ARCH=arm64 ;;
  *) die "不支持的架构：$(uname -m)" ;;
esac

# ---------------------------------------------------------------- 目录布局
if [ "$UPGRADE" = 1 ]; then
  [ "$(id -u)" -eq 0 ] || die "--upgrade 需要 root（要写 /usr/local/bin 与 systemd 单元）"
  # 优先跟随现有 unit 的 ExecStart，避免 /opt/talon 与 /usr/local/bin 同时存在时换错位置。
  CURRENT_UNIT_BIN=""
  if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
    CURRENT_UNIT_BIN="$(systemctl cat talon-node 2>/dev/null | sed -n 's/^ExecStart=\([^[:space:]]*\).*/\1/p' | head -n 1)"
  fi
  if [ -n "$CURRENT_UNIT_BIN" ] && [ -x "$CURRENT_UNIT_BIN" ]; then
    INSTALL_DIR="$(dirname "$CURRENT_UNIT_BIN")"
  elif [ -x /opt/talon/talon ] && [ ! -x /usr/local/bin/talon ]; then
    # 旧 tar.gz 装到 /opt/talon；.deb 装到 /usr/local/bin。
    INSTALL_DIR=/opt/talon
  else
    INSTALL_DIR=/usr/local/bin
  fi
  BIN_PATH="$INSTALL_DIR/talon"
  DATA_DIR=/var/lib/talon
  ROOT_MODE=1
  UNIT_PATH=/etc/systemd/system/talon-node.service
else
  if [ -n "${TALON_DIR:-}" ]; then
    INSTALL_DIR="$TALON_DIR"
    DATA_DIR="$INSTALL_DIR"
    ROOT_MODE=1
  elif [ "$(id -u)" -eq 0 ]; then
    # 容器里 /opt 和 /var 通常是 overlay 层，重建就没了。优先找持久盘：
    # 只认 fstype 不是 overlay 的可写目录，装在那上面重启才不会丢。
    PERSIST=""
    for d in /home/user/data /home/user/518 /mnt/workspace /data /workspace /opt/persist; do
      [ -d "$d" ] && [ -w "$d" ] || continue
      fs="$(findmnt -n -o FSTYPE -T "$d" 2>/dev/null || true)"
      [ "$fs" = "overlay" ] && continue
      [ -n "$fs" ] || continue
      PERSIST="$d/talon"
      break
    done
    if [ -n "$PERSIST" ]; then
      INSTALL_DIR="$PERSIST"
      DATA_DIR="$PERSIST"
    else
      INSTALL_DIR=/opt/talon
      DATA_DIR=/var/lib/talon
    fi
    ROOT_MODE=1
  else
    INSTALL_DIR="$HOME/.talon"
    DATA_DIR="$INSTALL_DIR"
    ROOT_MODE=0
  fi
  BIN_PATH="$INSTALL_DIR/talon"
  UNIT_PATH=/etc/systemd/system/talon-node.service
fi

mkdir -p "$INSTALL_DIR" "$DATA_DIR" 2>/dev/null || die "无法创建目录 $INSTALL_DIR"
chmod 755 "$INSTALL_DIR" 2>/dev/null || true

OS_NAME="$(grep '^PRETTY_NAME=' /etc/os-release 2>/dev/null | cut -d= -f2- | tr -d '"')"
OS_NAME="${OS_NAME:-$(uname -s)}"

say "Talon 节点$([ "$UPGRADE" = 1 ] && echo '升级' || echo '安装')"
say "  系统    $OS_NAME"
say "  架构    $ARCH"
say "  程序    $BIN_PATH"
say "  数据    $DATA_DIR"
say "  节点名  $NODE_NAME"
say "  Hub     $HUB"
say "  systemd $(command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ] && echo 有 || echo 无（将用 nohup 常驻）)"
say ""

# ---------------------------------------------------------------- 取二进制
# 默认只认安装包同目录里的二进制。`--online` 是显式逃生口；不再宣传、
# 也不再默认走 curl | bash。
SRC_DIR=""
if [ -n "${BASH_SOURCE[0]:-}" ]; then
  SRC_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" 2>/dev/null && pwd || echo "")"
fi
LOCAL_TALON=""
LOCAL_UI=""
if [ -n "$SRC_DIR" ] && [ -f "$SRC_DIR/talon" ]; then
  LOCAL_TALON="$SRC_DIR/talon"
elif [ -n "$SRC_DIR" ] && [ -f "$SRC_DIR/talon-linux-$ARCH" ]; then
  LOCAL_TALON="$SRC_DIR/talon-linux-$ARCH"
fi
if [ -n "$SRC_DIR" ] && [ -f "$SRC_DIR/talon-ui-linux-$ARCH" ]; then
  LOCAL_UI="$SRC_DIR/talon-ui-linux-$ARCH"
fi

if [ "$UPGRADE" = 1 ] && [ -z "$LOCAL_TALON" ] && [ "$ONLINE" != 1 ]; then
  die "安装包目录里没有 talon 二进制。请解压完整 tar.gz 后执行 ./install-linux.sh --upgrade；如确需在线下载，显式加 --online（不推荐）"
fi

TMP="$INSTALL_DIR/talon.download"
rm -f "$TMP"
say "[1/5] 取二进制"
if [ -n "$LOCAL_TALON" ]; then
  say "      本地安装包：$LOCAL_TALON"
  cp -f "$LOCAL_TALON" "$TMP" || die "复制 $LOCAL_TALON 失败"
elif [ "$ONLINE" = 1 ]; then
  URL="$BASE/talon-linux-$ARCH"
  say "      在线下载（--online）：$URL"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --connect-timeout 15 --retry 2 --retry-delay 2 --max-time 300 "$URL" -o "$TMP" \
      || die "下载失败。先确认这台机器能访问 $URL（curl -I $URL）"
  elif command -v wget >/dev/null 2>&1; then
    wget -q -O "$TMP" "$URL" || die "下载失败。先确认这台机器能访问 $URL"
  else
    die "系统里没有 curl 也没有 wget，装一个再来（apt install curl / yum install curl）"
  fi
else
  die "安装包目录里没有 talon 二进制。请先下载完整安装包，解压后执行 ./install-linux.sh"
fi
SIZE=$(wc -c <"$TMP" | tr -d ' ')
[ "$SIZE" -gt 3000000 ] || die "二进制不完整（$SIZE 字节），检查安装包"
chmod 755 "$TMP"

if [ "$UPGRADE" = 1 ]; then
  # 先把旧二进制备份成 .bak；替换失败（例如跨文件系统、权限）就改回来。
  if [ -f "$BIN_PATH" ]; then
    cp -p "$BIN_PATH" "$BIN_PATH.bak" 2>/dev/null || die "备份 $BIN_PATH 失败"
  fi
  if ! mv -f "$TMP" "$BIN_PATH"; then
    if [ -f "$BIN_PATH.bak" ]; then
      mv -f "$BIN_PATH.bak" "$BIN_PATH"
    fi
    die "替换 $BIN_PATH 失败，已回滚"
  fi
else
  mv -f "$TMP" "$BIN_PATH"
fi
say "      $(ls -lh "$BIN_PATH" | awk '{print $5}')  $BIN_PATH"

# talon-ui = 托盘菜单里的「打开设置」。它是 Wails + WebKitGTK 壳，跟 node 分开发；
# 缺了不影响节点运行，只是托盘那一项变灰。升级不碰它。
UI_NOTE=""
if [ "$UPGRADE" = 1 ]; then
  UI_NOTE="（升级不动 talon-ui）"
elif [ "${TALON_NO_UI:-0}" = "1" ]; then
  UI_NOTE="（TALON_NO_UI=1，跳过）"
else
  UI_TMP="$INSTALL_DIR/talon-ui.download"
  rm -f "$UI_TMP"
  UI_GET=""
  if [ -n "$LOCAL_UI" ]; then
    cp -f "$LOCAL_UI" "$UI_TMP" 2>/dev/null && UI_GET="local"
  fi
  if [ -z "$UI_GET" ] && [ "$ONLINE" = 1 ]; then
    curl -fsSL --connect-timeout 15 --retry 2 --retry-delay 2 --max-time 300 "$BASE/talon-ui-linux-$ARCH" -o "$UI_TMP" 2>/dev/null \
      && UI_GET="remote"
  fi
  if [ -n "$UI_GET" ]; then
    UI_SIZE="$(wc -c <"$UI_TMP" | tr -d ' ')"
    if [ "$UI_SIZE" -gt 8000000 ]; then
      chmod 755 "$UI_TMP"
      mv -f "$UI_TMP" "$INSTALL_DIR/talon-ui"
      UI_NOTE="OK $(ls -lh "$INSTALL_DIR/talon-ui" | awk '{print $5}')"
    else
      rm -f "$UI_TMP"
      UI_NOTE="（不完整 ${UI_SIZE} 字节，跳过）"
    fi
  else
    rm -f "$UI_TMP"
    UI_NOTE="（包内没有 talon-ui，托盘「打开设置」不可用）"
  fi
fi
say "      talon-ui $UI_NOTE"

# ---------------------------------------------------------------- 配置
say "[2/5] 配置"
if [ "$UPGRADE" = 1 ]; then
  # 升级语义：config.toml 在 $DATA_DIR，模板在 /etc/talon；两者都原样保留。
  say "      保留 $DATA_DIR/config.toml 与 /etc/talon（不重写、不删除）"
  if [ ! -f "$DATA_DIR/config.toml" ]; then
    say "      警告：$DATA_DIR/config.toml 不存在；本次只换程序文件，不创建配置"
    NO_START=1
  fi
  if [ -n "$PAIR$TOKEN" ]; then
    say "      检测到 --pair/TALON_TOKEN；升级流程不会重写已有凭据"
  fi
else
  LEGACY_CFG=""
  for old in /var/lib/talon /opt/talon "$HOME/.talon"; do
    if [ -f "$old/config.toml" ] && grep -qE '^token[[:space:]]*=[[:space:]]*"[^"]+"' "$old/config.toml" 2>/dev/null; then
      LEGACY_CFG="$old/config.toml"
      break
    fi
  done
  if [ -n "$LEGACY_CFG" ]; then
    # 这台机器上已经有可用令牌：忽略环境里可能残留的 TALON_PAIR/TALON_TOKEN。
    # 否则一次重装会把好配置换成一个空令牌（node 启动时会先写 config，
    # 空的 token = "" 也会落盘，看起来像配对成功，实际连不上）。
    PAIR=""
    TOKEN=""
  else
    [ -n "$PAIR$TOKEN" ] || die "需要 TALON_PAIR（推荐）或 TALON_TOKEN（这台机器上也没找到已有令牌）"
  fi
  umask 077
  if [ -n "$LEGACY_CFG" ]; then
    cp "$LEGACY_CFG" "$DATA_DIR/config.toml"
    chmod 600 "$DATA_DIR/config.toml"
    say "      沿用已有凭据：$LEGACY_CFG"
  else
    {
      printf '# Talon node 配置 —— 由 install-linux.sh 生成\n'
      printf 'hub  = "%s"\n' "$HUB"
      printf 'name = "%s"\n' "$NODE_NAME"
      if [ -n "$TOKEN" ]; then
        printf 'token = "%s"\n' "$TOKEN"
      fi
    } >"$DATA_DIR/config.toml"
    chmod 600 "$DATA_DIR/config.toml"
  fi
fi

# ---------------------------------------------------------------- 停旧进程
if [ "$NO_START" = "1" ] && [ "$UPGRADE" != 1 ]; then
  say "[3/5] 跳过停旧进程（TALON_NO_START=1）"
else
  say "[3/5] 停掉旧进程"
  if [ "$UPGRADE" = 1 ] && command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
    # 必须先停服务：Restart=on-failure 会在换文件期间把旧版本拉起来。
    systemctl stop talon-node >/dev/null 2>&1 || true
    sleep 1
  fi
  pkill -f "talon node --data-dir" 2>/dev/null || true
  if [ "$UPGRADE" = 1 ]; then
    pkill -f "$BIN_PATH node" 2>/dev/null || true
  fi
  sleep 1
fi

# ---------------------------------------------------------------- 配对
if [ "$UPGRADE" = 1 ]; then
  say "[4/5] 跳过配对（升级保留 config.toml）"
elif [ "$NO_START" = "1" ]; then
  say "[4/5] 跳过配对（TALON_NO_START=1）"
elif [ -n "$PAIR" ]; then
  say "[4/5] 用配对码连接（最多等 45 秒）"
  timeout 45 "$BIN_PATH" node --data-dir "$DATA_DIR" --pair "$PAIR" \
    >"$INSTALL_DIR/pair.log" 2>&1 || true
  if grep -qE '^token[[:space:]]*=[[:space:]]*"[^"]+"' "$DATA_DIR/config.toml" 2>/dev/null; then
    say "      配对成功，已换发本机专属令牌并写入 config.toml"
  else
    say "      配对未完成，日志如下："
    tail -n 20 "$INSTALL_DIR/pair.log" 2>/dev/null || true
    pkill -f "$BIN_PATH node" 2>/dev/null || true
    die "配对失败。最常见的两个原因：配对码过期（10 分钟），或这台机器访问不了 $HUB"
  fi
  pkill -f "$BIN_PATH node" 2>/dev/null || true
  sleep 1
else
  say "[4/5] 使用已有节点令牌"
fi

# ---------------------------------------------------------------- 常驻
if [ "$NO_START" = "1" ]; then
  say "[5/5] 跳过启动（TALON_NO_START=1）"
  MODE=none
else
  say "[5/5] 注册常驻"
  if [ "$ROOT_MODE" = 1 ] && [ "$(id -u)" -eq 0 ] && command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
    mkdir -p "$(dirname "$UNIT_PATH")"
    cat >"$UNIT_PATH" <<EOF
[Unit]
Description=Talon Node — 接受 hub 指令的执行端点
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=$BIN_PATH node --data-dir $DATA_DIR
Restart=on-failure
RestartSec=5s
KillMode=mixed
TimeoutStopSec=10s
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
EOF
    systemctl daemon-reload
    systemctl enable talon-node >/dev/null 2>&1 || true
    systemctl restart talon-node || true
    MODE=systemd
  else
    nohup "$BIN_PATH" node --data-dir "$DATA_DIR" \
      >"$INSTALL_DIR/talon.log" 2>&1 &
    MODE=nohup
    if command -v crontab >/dev/null 2>&1 && [ "$UPGRADE" != 1 ]; then
      LINE="@reboot $BIN_PATH node --data-dir $DATA_DIR >> $INSTALL_DIR/talon.log 2>&1"
      (crontab -l 2>/dev/null | grep -vF "talon node --data-dir" || true; echo "$LINE") | crontab - 2>/dev/null || true
      say "      已写入 crontab @reboot"
    elif ! command -v crontab >/dev/null 2>&1; then
      say "      没有 crontab，重启后需要手动再跑一次本脚本"
    fi
  fi
fi

sleep 4

# ---------------------------------------------------------------- 快捷方式
say ""
say "── 桌面与应用菜单 ──"
if [ -x "$INSTALL_DIR/talon-ui" ]; then
  APPS_DIR="$HOME/.local/share/applications"
  DESKTOP_DIR="$(xdg-user-dir DESKTOP 2>/dev/null || true)"
  [ -n "$DESKTOP_DIR" ] || DESKTOP_DIR="$HOME/Desktop"
  mkdir -p "$APPS_DIR" 2>/dev/null || true
  ENTRY="$APPS_DIR/talon-ui.desktop"
  cat >"$ENTRY" <<EOF
[Desktop Entry]
Type=Application
Name=Talon 设置
Name[en]=Talon Settings
Comment=配置 Talon 节点：Hub 地址、令牌、开机自启
Comment[en]=Configure the Talon node: hub address, token, autostart
Exec=$INSTALL_DIR/talon-ui
Icon=preferences-system-network
Terminal=false
Categories=Utility;Network;
StartupWMClass=talon-ui
EOF
  chmod +x "$ENTRY" 2>/dev/null || true
  say "  应用菜单：$ENTRY"

  if mkdir -p "$DESKTOP_DIR" 2>/dev/null; then
    cp -f "$ENTRY" "$DESKTOP_DIR/talon-ui.desktop" 2>/dev/null || true
    chmod +x "$DESKTOP_DIR/talon-ui.desktop" 2>/dev/null || true
    # GNOME 需要显式标记可信，否则桌面上显示为「不受信任的启动器」
    if command -v gio >/dev/null 2>&1; then
      gio set "$DESKTOP_DIR/talon-ui.desktop" metadata::trusted true 2>/dev/null || true
    fi
    say "  桌面：$DESKTOP_DIR/talon-ui.desktop"
  else
    say "  桌面目录不可写，跳过桌面图标（应用菜单仍可用）"
  fi

  # 刷新应用菜单缓存（有就刷，没有不影响）
  command -v update-desktop-database >/dev/null 2>&1 \
    && update-desktop-database "$APPS_DIR" >/dev/null 2>&1 || true
else
  say "  跳过（未安装 talon-ui；设置窗口只能命令行 talon ui 启动）"
fi

# ---------------------------------------------------------------- 校验
say ""
say "── 自检 ──"
"$BIN_PATH" doctor --data-dir "$DATA_DIR" 2>&1 | sed 's/^/  /' || true

if [ "$MODE" = none ]; then
  say ""
  say "文件已就位（未启动）。确认无误后用这条切过去："
  say "  pkill -f 'talon node --data-dir'; sleep 1; setsid nohup $BIN_PATH node --data-dir $DATA_DIR > $INSTALL_DIR/talon.log 2>&1 &"
  exit 0
fi

say ""
say "── 最近日志 ──"
if [ "$MODE" = systemd ]; then
  journalctl -u talon-node -n 12 --no-pager 2>/dev/null | sed 's/^/  /' || true
  SVC_OK=$(systemctl is-active talon-node 2>/dev/null || true)
else
  tail -n 12 "$INSTALL_DIR/talon.log" 2>/dev/null | sed 's/^/  /' || true
  SVC_OK=$(pgrep -f "$BIN_PATH node" >/dev/null 2>&1 && echo active || echo inactive)
fi

if [ "$SVC_OK" = active ]; then
  say ""
  if [ "$UPGRADE" = 1 ]; then
    say "升级完成。数据目录 $DATA_DIR 与 /etc/talon 原样保留。"
  else
    say "完成。节点「$NODE_NAME」应该已经出现在 hub 的节点列表里（首次可能需要批准）。"
  fi
else
  die "进程没起来，看上面对应的日志"
fi

say ""
say "常用命令："
if [ "$MODE" = systemd ]; then
  say "  systemctl status talon-node"
  say "  journalctl -u talon-node -f"
  say "  systemctl restart talon-node"
else
  say "  tail -f $INSTALL_DIR/talon.log"
  say "  pkill -f '$BIN_PATH node'"
  say "  $BIN_PATH node --data-dir $DATA_DIR"
fi
say "  后续升级：sudo talon update（或解压新包后 ./install-linux.sh --upgrade）"
