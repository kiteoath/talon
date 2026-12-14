#!/usr/bin/env bash
# Talon — Linux .deb 构建
#
#   ./deploy/build-linux-deb.sh                     # linux/amd64
#   TALON_DEB_ARCHES="amd64 arm64" ./deploy/build-linux-deb.sh
#
# 产物：dist/talon_<version>_<arch>.deb
#   装入 /usr/local/bin/talon
#        /lib/systemd/system/talon-node.service
#        /etc/talon/（config.toml.example + README）
#   postinst 里 systemctl enable talon-node
#
# 打包器：
#   auto（默认） 有 dpkg-deb 就用它，否则用 python3 写一份格式等价的 ar+tar.gz
#   dpkg         强制 dpkg-deb
#   python       强制 python3（用于在 Windows 上出包，或对比两种打包结果）
#
# 环境变量：
#   TALON_DEB_ARCHES      空格分隔，默认 "amd64"
#   TALON_DEB_BUILDER     auto | dpkg | python
#   TALON_DEB_MAINTAINER  control 里的 Maintainer
#   TALON_DIST            产物目录，默认 <repo>/dist
#   GO / GOCACHE          同 build-linux-tarball.sh
#
# 幂等：每次重建 dist/.stage-deb/ 并覆盖同名 .deb；失败非 0 退出。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEPLOY="$ROOT/deploy"
OUT="${TALON_DIST:-$ROOT/dist}"
ARCHES="${TALON_DEB_ARCHES:-amd64}"
BUILDER="${TALON_DEB_BUILDER:-auto}"
VERSION_JSON="$DEPLOY/talon-version.json"
PACKAGE=talon
MAINTAINER="${TALON_DEB_MAINTAINER:-Talon Maintainers <talon@kites.zone>}"

say() { printf '%s\n' "$*"; }
die() {
  printf '\n[失败] %s\n' "$*" >&2
  exit 1
}
trap 'die "第 $LINENO 行出错（上一个命令退出码非 0）"' ERR

# ---------------------------------------------------------------- 前置检查
[ -f "$VERSION_JSON" ] || die "找不到版本文件：$VERSION_JSON"
[ -d "$ROOT/cmd/talon" ] || die "找不到 $ROOT/cmd/talon，脚本必须在 talon 仓库里跑"

VERSION="$(tr -d '\r\n' <"$VERSION_JSON" | sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')"
[ -n "$VERSION" ] || die "无法从 $VERSION_JSON 解析 version 字段"
case "$VERSION" in
  *[!0-9A-Za-z.+-]*) die "版本号里有异常字符：$VERSION" ;;
esac

GO_BIN="${GO:-}"
if [ -z "$GO_BIN" ]; then
  if command -v go >/dev/null 2>&1; then
    GO_BIN="$(command -v go)"
  elif [ -x /c/Programs/go/bin/go ]; then
    GO_BIN=/c/Programs/go/bin/go
  elif [ -x /usr/local/go/bin/go ]; then
    GO_BIN=/usr/local/go/bin/go
  else
    die "找不到 go。装 Go 或设置 GO=/path/to/go"
  fi
fi
export GOCACHE="${GOCACHE:-$ROOT/.gocache}"

case "$BUILDER" in
  auto)
    if command -v dpkg-deb >/dev/null 2>&1; then USE_DPKG=1; else USE_DPKG=0; fi
    ;;
  dpkg)
    command -v dpkg-deb >/dev/null 2>&1 || die "TALON_DEB_BUILDER=dpkg，但 PATH 里没有 dpkg-deb（apt install dpkg）"
    USE_DPKG=1
    ;;
  python) USE_DPKG=0 ;;
  *) die "TALON_DEB_BUILDER 只能是 auto / dpkg / python，现在是：$BUILDER" ;;
esac
if [ "$USE_DPKG" = 0 ] && ! command -v python3 >/dev/null 2>&1; then
  die "本机既没有 dpkg-deb 也没有 python3，无法打 .deb（Debian/Ubuntu 上 apt install dpkg 即可）"
fi

mkdir -p "$OUT" || die "无法创建产物目录 $OUT"
STAGE="$OUT/.stage-deb"
rm -rf "$STAGE"
mkdir -p "$STAGE"
OUT_NATIVE="$(cd "$OUT" && { pwd -W 2>/dev/null || pwd; })"
EPOCH="${TALON_SOURCE_DATE_EPOCH:-$(date +%s)}"

say "Talon Linux .deb 构建"
say "  仓库     $ROOT"
say "  版本     $VERSION"
say "  架构     $ARCHES"
say "  包名     $PACKAGE"
say "  产物目录 $OUT"
say "  打包器   $([ "$USE_DPKG" = 1 ] && echo "dpkg-deb ($(dpkg-deb --version 2>/dev/null | head -1))" || echo "python3（本机没有 dpkg-deb）")"
say ""

# ---------------------------------------------------------------- python 打包 + 自检
# 与 dpkg-deb 输出同一层格式：!<arch> + debian-binary + control.tar.gz + data.tar.gz。
# Windows 上 chmod 无效，所以权限在这里显式写死（0755 二进制、0644 其余）。
deb_build_python() {
  local pkgroot="$1" out="$2" expect_pkg="$3" expect_ver="$4" expect_arch="$5" bin_size="$6"
  python3 - "$pkgroot" "$out" "$EPOCH" "$expect_pkg" "$expect_ver" "$expect_arch" "$bin_size" <<'PY'
import gzip, hashlib, io, os, sys, tarfile

pkgroot, out, epoch = sys.argv[1], sys.argv[2], int(sys.argv[3])
expect_pkg, expect_ver, expect_arch, bin_size = (sys.argv[4], sys.argv[5],
                                                 sys.argv[6], int(sys.argv[7]))
DEBIAN = os.path.join(pkgroot, "DEBIAN")


def ti(name, mode=0o644, kind=tarfile.REGTYPE, size=0):
    t = tarfile.TarInfo(name)
    t.uid = t.gid = 0
    t.uname = t.gname = "root"
    t.mtime = epoch
    t.mode = mode
    t.type = kind
    t.size = size
    return t


def collect(base, skip=None):
    items = []
    for dirpath, dirnames, filenames in os.walk(base):
        if skip:
            dirnames[:] = [d for d in dirnames if os.path.join(dirpath, d) != skip]
        dirnames.sort()
        rel_dir = os.path.relpath(dirpath, base)
        for d in dirnames:
            items.append((os.path.join(rel_dir, d), True) if rel_dir != "." else (d, True))
        for f in sorted(filenames):
            items.append((os.path.join(rel_dir, f), False) if rel_dir != "." else (f, False))
    return sorted(items, key=lambda x: x[0].replace(os.sep, "/"))


def write_targz(path, base, data_tar):
    with open(path, "wb") as raw:
        gz = gzip.GzipFile(filename="", mode="wb", fileobj=raw, mtime=epoch, compresslevel=9)
        tf = tarfile.open(fileobj=gz, mode="w", format=tarfile.GNU_FORMAT)
        tf.addfile(ti("./", 0o755, tarfile.DIRTYPE))
        for rel, is_dir in collect(base, DEBIAN if data_tar else None):
            arc = "./" + rel.replace(os.sep, "/")
            if is_dir:
                tf.addfile(ti(arc + "/", 0o755, tarfile.DIRTYPE))
                continue
            full = os.path.join(base, rel)
            if data_tar:
                mode = 0o755 if arc == "./usr/local/bin/talon" else 0o644
            else:
                mode = 0o755 if os.path.basename(rel) in (
                    "postinst", "preinst", "prerm", "postrm", "config") else 0o644
            with open(full, "rb") as fh:
                payload = fh.read()
            tf.addfile(ti(arc, mode, tarfile.REGTYPE, len(payload)), io.BytesIO(payload))
        tf.close()
        gz.close()


control_tgz = os.path.join(os.path.dirname(out), ".control.tar.gz")
data_tgz = os.path.join(os.path.dirname(out), ".data.tar.gz")
write_targz(control_tgz, DEBIAN, False)
write_targz(data_tgz, pkgroot, True)


def ar_header(name, size):
    return ("%-16s%-12d%-6d%-6d%-8s%-10d`\n" % (name, epoch, 0, 0, "100644", size)).encode("ascii")


members = [("debian-binary", b"2.0\n")]
for name, path in (("control.tar.gz", control_tgz), ("data.tar.gz", data_tgz)):
    with open(path, "rb") as fh:
        members.append((name, fh.read()))

with open(out, "wb") as fh:
    fh.write(b"!<arch>\n")
    for name, payload in members:
        hdr = ar_header(name, len(payload))
        assert len(hdr) == 60, len(hdr)
        fh.write(hdr)
        fh.write(payload)
        if len(payload) % 2:
            fh.write(b"\n")


# ---------------------------------------------------------------- 自检
# 1) ar 结构；2) control 必填字段；3) data.tar.gz 路径与权限；4) md5sums 与内容一致。
def read_ar(path):
    data = open(path, "rb").read()
    assert data[:8] == b"!<arch>\n", "ar 魔数不对"
    pos, members = 8, {}
    while pos + 60 <= len(data):
        hdr = data[pos:pos + 60]
        if hdr[58:60] != b"`\n":
            break
        name = hdr[0:16].decode().strip().rstrip("/")
        size = int(hdr[48:58].decode().strip())
        body = data[pos + 60:pos + 60 + size]
        assert len(body) == size, "成员 %s 被截断" % name
        members[name] = body
        pos += 60 + size + (size % 2)
    assert pos == len(data), "ar 尾部有多余字节"
    return members


ar = read_ar(out)
assert list(ar.keys()) == ["debian-binary", "control.tar.gz", "data.tar.gz"], list(ar.keys())
assert ar["debian-binary"] == b"2.0\n", ar["debian-binary"]

with tarfile.open(fileobj=io.BytesIO(ar["control.tar.gz"]), mode="r:gz") as tf:
    names = tf.getnames()
    assert "./control" in names, names
    control = tf.extractfile("./control").read().decode()
    md5sums = tf.extractfile("./md5sums").read().decode() if "./md5sums" in names else ""
    for script in ("postinst", "prerm", "postrm"):
        assert "./" + script in names, names
        assert tf.getmember("./" + script).mode & 0o111, script + " 不可执行"

fields = {}
for line in control.splitlines():
    if ":" in line and not line.startswith(" "):
        k, v = line.split(":", 1)
        fields[k.strip()] = v.strip()
assert fields["Package"] == expect_pkg, fields.get("Package")
assert fields["Version"] == expect_ver, fields.get("Version")
assert fields["Architecture"] == expect_arch, fields.get("Architecture")
for req in ("Maintainer", "Description", "Installed-Size"):
    assert fields.get(req), "control 缺字段 " + req

with tarfile.open(fileobj=io.BytesIO(ar["data.tar.gz"]), mode="r:gz") as tf:
    data_names = tf.getnames()
    for req in ("./usr/local/bin/talon",
                "./lib/systemd/system/talon-node.service",
                "./etc/talon/config.toml.example",
                "./etc/talon/README"):
        assert req in data_names, "data.tar.gz 缺 " + req
    m = tf.getmember("./usr/local/bin/talon")
    assert m.mode & 0o111, "二进制没有执行位：%o" % m.mode
    assert m.size == bin_size, "二进制大小不符：%d != %d" % (m.size, bin_size)
    unit = tf.extractfile("./lib/systemd/system/talon-node.service").read().decode()
    assert "ExecStart=/usr/local/bin/talon node --data-dir /var/lib/talon" in unit, unit
    for line in (md5sums or "").splitlines():
        digest, _, path = line.partition("  ")
        path = path.lstrip("*")
        member = tf.extractfile("./" + path)
        got = hashlib.md5(member.read()).hexdigest()
        assert got == digest, "md5 不符：%s" % path

size = os.path.getsize(out)
print("OK  %s  %d 字节" % (out, size))
print("    %s %s %s；data.tar.gz 里 %d 个条目，control 里 %d 个" %
      (fields["Package"], fields["Version"], fields["Architecture"], len(data_names), len(names)))
PY
}

deb_build_dpkg() {
  local pkgroot="$1" out="$2"
  local extra=""
  if dpkg-deb --help 2>&1 | grep -q -- '--root-owner-group'; then
    extra="--root-owner-group"
  fi
  # dpkg-deb 从磁盘读权限：Linux 上 chmod 有效，确保二进制可执行
  chmod 755 "$pkgroot/usr/local/bin/talon" "$pkgroot/DEBIAN/postinst" \
    "$pkgroot/DEBIAN/prerm" "$pkgroot/DEBIAN/postrm" 2>/dev/null || true
  # shellcheck disable=SC2086
  dpkg-deb $extra -Zgzip --build "$pkgroot" "$out" >/dev/null
}

# ---------------------------------------------------------------- 主循环
BUILT=()
for ARCH in $ARCHES; do
  case "$ARCH" in
    amd64 | arm64) ;;
    *) die "不支持的架构：$ARCH（只支持 amd64 / arm64）" ;;
  esac
  say "[$ARCH] go build"
  mkdir -p "$STAGE/bin-$ARCH"
  ( cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" "$GO_BIN" build \
      -trimpath -buildvcs=false -ldflags "-s -w -buildid=" -o "$OUT_NATIVE/.stage-deb/bin-$ARCH/talon" ./cmd/talon ) \
    || die "go build linux/$ARCH 失败"
  BIN="$STAGE/bin-$ARCH/talon"
  [ -s "$BIN" ] || die "构建产物为空：$BIN"
  BIN_SIZE="$(wc -c <"$BIN" | tr -d ' ')"
  say "       $BIN_SIZE 字节"

  PKG="$STAGE/pkgroot-$ARCH"
  rm -rf "$PKG"
  mkdir -p "$PKG/usr/local/bin" "$PKG/lib/systemd/system" "$PKG/etc/talon" \
    "$PKG/usr/share/doc/talon" "$PKG/DEBIAN"
  cp -f "$BIN" "$PKG/usr/local/bin/talon" || die "复制二进制失败"

  # unit 直接取自 deploy/talon-node.service：只换 ExecStart 路径、去掉占位 Documentation，
  # 免得两份 unit 各自漂移。
  # `$a\` 补一个行尾换行：源文件最后一行没有换行符，systemd 虽能忍，但别的工具会当成
  # "no newline at EOF" 报警。
  sed -e 's|^ExecStart=.*|ExecStart=/usr/local/bin/talon node --data-dir /var/lib/talon|' \
    -e '/^Documentation=/d' -e '$a\' \
    "$DEPLOY/talon-node.service" >"$PKG/lib/systemd/system/talon-node.service"
  grep -q '^ExecStart=/usr/local/bin/talon node --data-dir /var/lib/talon$' \
    "$PKG/lib/systemd/system/talon-node.service" || die "unit 里的 ExecStart 没替换成功"

  cat >"$PKG/etc/talon/config.toml.example" <<'EOF'
# Talon node 配置模板
#
# talon 只从 <data-dir>/config.toml 读配置，而这个包的数据目录是 /var/lib/talon，
# 所以本文件是**模板**，真正生效的是 /var/lib/talon/config.toml。
#
# 用法一（推荐）：让 talon 自己写 —— 用配对码换令牌
#   sudo talon node --data-dir /var/lib/talon --pair 'XXXX-XXXX'
#   看到 "dedicated token saved to config.toml" 后 Ctrl-C
#
# 用法二：手工铺
#   sudo install -d -m 755 /var/lib/talon
#   sudo install -m 600 -o root -g root /etc/talon/config.toml.example /var/lib/talon/config.toml
#   然后编辑 /var/lib/talon/config.toml，填上 token
#
# 注意：token 是节点凭据，文件权限必须是 600。

hub  = "wss://dashboard.kites.zone/talon-hub"
name = "my-node"            # 缺省取 hostname
# token = "tln_..."         # 已有令牌填这里；没有就用 --pair

# 可选：浏览器运行时（browser.cdp）
# browser_runtime = "chromium"        # chromium | playwright | 留空自动探测
# browser_sandbox = false             # true 时保留 Chromium 自带沙箱
# browser_executable = "/usr/bin/chromium"
# browser_profile_dir = "/var/lib/talon/browser-profile"
EOF

  cat >"$PKG/etc/talon/README" <<'EOF'
Talon 节点（Debian 包）—— 装了什么、配置在哪

文件
  /usr/local/bin/talon                     二进制（hub / node / doctor / pair 子命令）
  /lib/systemd/system/talon-node.service   常驻单元，装完已 enable（没有令牌时不会启动）
  /etc/talon/config.toml.example           配置模板（见本目录）
  /etc/talon/README                        本文件

运行时状态（/var/lib/talon/）
  config.toml    600 权限，hub / name / token / node_id —— 令牌在这里
  logs/          按天滚动：talon-YYYYMMDD.log
  node.id        节点身份（首次启动生成，别删）

为什么配置不在 /etc/talon
  talon 只读 <data-dir>/config.toml，数据目录是 /var/lib/talon。
  所以 /etc/talon 放模板，真正生效的是 /var/lib/talon/config.toml。
  （把 unit 的 --data-dir 改成 /etc/talon 也能跑，但日志会写进 /etc，不推荐。）

首次配对
  sudo talon node --data-dir /var/lib/talon --pair 'XXXX-XXXX'   # 成功后 Ctrl-C
  sudo systemctl start talon-node
  systemctl status talon-node
  journalctl -u talon-node -n 50 --no-pager

自检
  /usr/local/bin/talon doctor --data-dir /var/lib/talon

升级 / 重装
  apt install ./talon_<version>_<arch>.deb
  dpkg 会把 /var/lib/talon（令牌、node_id、日志）原样保留。
  也可以让节点自己升级：sudo talon update --check && sudo talon update

卸载
  sudo apt remove talon        # 停服务、删二进制与单元，保留 /var/lib/talon
  sudo apt purge talon         # 连 /var/lib/talon 一起删（令牌没了，需要重新配对）

安全说明
  node 的职责就是执行 hub 下发的任意命令，所以 unit 只开 NoNewPrivileges=true，
  没有 ProtectSystem / PrivateTmp / SystemCallFilter —— 那些会让 fs.write、
  编译、容器类命令失效。需要 sudo 的话连 NoNewPrivileges 也一起注释掉。
EOF

  cat >"$PKG/usr/share/doc/talon/README.md" <<'EOF'
# Talon（Debian 包）

Talon node 连上 hub 后执行 hub 转发的命令：shell.exec（含 PTY）、fs.*、
process.manage、sys.info，X11 下的 screen.snapshot / computer.act，D-Bus 的 notify，
以及 browser.cdp 的一组浏览器原语。

安装位置与配置说明见 `/etc/talon/README`，配置模板见
`/etc/talon/config.toml.example`。本包只装 node；`talon-ui`（设置窗口，依赖
WebKitGTK）与 Web 面板不在包内。

常用命令：

```bash
talon doctor --data-dir /var/lib/talon        # 自检：平台、能力表
systemctl status talon-node
journalctl -u talon-node -f
talon hub --port 18790 --data-dir /var/lib/talon-hub   # 需要就地起 hub 时
```
EOF

  cat >"$PKG/usr/share/doc/talon/copyright" <<'EOF'
This package is part of the Talon project. See the project repository for the
licensing terms that apply to the Talon source and binaries.
EOF

  cat >"$PKG/DEBIAN/control" <<EOF
Package: $PACKAGE
Version: $VERSION
Architecture: $ARCH
Maintainer: $MAINTAINER
Installed-Size: INSTALLED_SIZE_PLACEHOLDER
Section: admin
Priority: optional
Homepage: https://dashboard.kites.zone/
Description: Talon node - execution endpoint for a Talon hub
 Talon node dials a hub over WebSocket and executes the commands the hub
 forwards: shell.exec (with PTY), fs.*, process.manage, sys.info,
 screen.snapshot and computer.act on X11, notify over D-Bus, and the
 browser.cdp browser primitives.
 .
 The same binary also provides the hub (talon hub) and the doctor / pair
 subcommands. The node runs as root by design: it is an execution endpoint,
 so filesystem and namespace sandboxing is deliberately not enabled.
EOF

  cat >"$PKG/DEBIAN/postinst" <<'EOF'
#!/bin/sh
# Talon node：装完把服务 enable 上；只有已经配好令牌才启动，
# 否则 Restart=on-failure 会对着空配置空转失败。
set -e

if [ "$1" = "configure" ]; then
  mkdir -p /var/lib/talon
  chmod 755 /var/lib/talon

  if command -v systemctl >/dev/null 2>&1; then
    systemctl daemon-reload >/dev/null 2>&1 || true
    systemctl enable talon-node.service >/dev/null 2>&1 || true
    if [ -f /var/lib/talon/config.toml ] &&
      grep -qE '^[[:space:]]*token[[:space:]]*=[[:space:]]*"[^"]+"' /var/lib/talon/config.toml 2>/dev/null; then
      systemctl restart talon-node.service >/dev/null 2>&1 || true
    else
      echo "talon: talon-node.service 已 enable，但还没有节点令牌，暂不启动。"
      echo "talon: 配对：sudo talon node --data-dir /var/lib/talon --pair 'XXXX-XXXX'"
      echo "talon: 成功后 Ctrl-C，再：sudo systemctl start talon-node"
    fi
  else
    echo "talon: 这台机器没有 systemd，手工运行：talon node --data-dir /var/lib/talon"
  fi

  # 应用菜单入口：只在装了 talon-ui 时建（deb 默认是服务端包，不带 UI）。
  # 系统级包不写用户桌面，桌面图标由用户自己从应用菜单拖，或装 tar.gz 版。
  for ui in /usr/local/bin/talon-ui /opt/talon/talon-ui; do
    [ -x "$ui" ] || continue
    mkdir -p /usr/share/applications
    cat > /usr/share/applications/talon-ui.desktop <<DESKTOP
[Desktop Entry]
Type=Application
Name=Talon 设置
Name[en]=Talon Settings
Comment=配置 Talon 节点：Hub 地址、令牌、开机自启
Comment[en]=Configure the Talon node: hub address, token, autostart
Exec=$ui
Icon=preferences-system-network
Terminal=false
Categories=Utility;Network;
StartupWMClass=talon-ui
DESKTOP
    chmod 644 /usr/share/applications/talon-ui.desktop
    command -v update-desktop-database >/dev/null 2>&1 && \
      update-desktop-database /usr/share/applications >/dev/null 2>&1 || true
    echo "talon: 已写入应用菜单入口 /usr/share/applications/talon-ui.desktop"
    break
  done
fi

exit 0
EOF

  cat >"$PKG/DEBIAN/prerm" <<'EOF'
#!/bin/sh
set -e

if [ "$1" = "remove" ] || [ "$1" = "deconfigure" ]; then
  if command -v systemctl >/dev/null 2>&1; then
    systemctl stop talon-node.service >/dev/null 2>&1 || true
    systemctl disable talon-node.service >/dev/null 2>&1 || true
  fi
fi

exit 0
EOF

  cat >"$PKG/DEBIAN/postrm" <<'EOF'
#!/bin/sh
set -e

if command -v systemctl >/dev/null 2>&1; then
  systemctl daemon-reload >/dev/null 2>&1 || true
fi

if [ "$1" = "purge" ]; then
  # remove / upgrade 不动数据目录：令牌与 node_id 要留着
  rm -rf /var/lib/talon
  rmdir /etc/talon 2>/dev/null || true
fi

exit 0
EOF

  cat >"$PKG/DEBIAN/conffiles" <<'EOF'
/etc/talon/config.toml.example
/etc/talon/README
EOF

  # dpkg 只认 "hash  path"（两个空格）。Windows/MSYS 的 md5sum 会输出 "hash *path"，
  # 不归一化的话 dpkg 装包时会报 malformed md5sums。
  ( cd "$PKG" && find . -type f ! -path './DEBIAN/*' | sed 's|^\./||' | LC_ALL=C sort | \
      while IFS= read -r f; do md5sum "$f"; done | sed 's/ \*/  /' ) >"$PKG/DEBIAN/md5sums"
  if grep -q ' \*' "$PKG/DEBIAN/md5sums"; then
    die "md5sums 里仍有 * 标记，dpkg 会拒收"
  fi

  INSTALLED_KB="$(du -sk "$PKG" | awk '{print $1}')"
  sed -i "s/^Installed-Size: .*/Installed-Size: $INSTALLED_KB/" "$PKG/DEBIAN/control"

  DEB="$OUT/talon_${VERSION}_${ARCH}.deb"
  rm -f "$DEB"
  if [ "$USE_DPKG" = 1 ]; then
    deb_build_dpkg "$PKG" "$OUT_NATIVE/talon_${VERSION}_${ARCH}.deb" || die "dpkg-deb 打包失败"
    say "       dpkg-deb --info："
    dpkg-deb --info "$DEB" | sed 's/^/         /'
    say "       dpkg-deb --contents："
    dpkg-deb --contents "$DEB" | sed 's/^/         /'
  else
    deb_build_python "$OUT_NATIVE/.stage-deb/pkgroot-$ARCH" "$OUT_NATIVE/talon_${VERSION}_${ARCH}.deb" \
      "$PACKAGE" "$VERSION" "$ARCH" "$BIN_SIZE" || die "python 打包失败"
    rm -f "$OUT/.control.tar.gz" "$OUT/.data.tar.gz"
    say "       （本机没有 dpkg-deb，用 python3 写了格式等价的 ar 包；结构已自检）"
  fi
  [ -s "$DEB" ] || die "产物为空：$DEB"
  BUILT+=("$DEB")
done

rm -rf "$STAGE"

say ""
say "── 产物 ──"
for DEB in "${BUILT[@]}"; do
  say "  $DEB"
  say "    $(wc -c <"$DEB" | tr -d ' ') 字节"
done
