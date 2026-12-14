#!/usr/bin/env bash
# Talon — Linux tar.gz 分发包构建
#
# 在仓库根目录或任意目录执行：
#   ./deploy/build-linux-tarball.sh                    # linux/amd64 + linux/arm64
#   TALON_ARCHES=amd64 ./deploy/build-linux-tarball.sh # 只出一个架构
#
# 产物（默认在 dist/）：
#   talon-linux-<arch>                     单独二进制（显式 --online 逃生口用）
#   talon-<version>-linux-<arch>.tar.gz    分发包（二进制 + systemd 单元 + 安装脚本 + README + SHA256SUMS）
#
# 环境变量：
#   TALON_ARCHES            空格分隔，默认 "amd64 arm64"
#   TALON_DIST              产物目录，默认 <repo>/dist
#   GO                      go 可执行文件，默认 PATH 里的 go
#   GOCACHE                 Go 构建缓存，默认 <repo>/.gocache
#   TALON_SOURCE_DATE_EPOCH tar 条目的 mtime（默认用二进制自身的 mtime，便于复现）
#
# 幂等：每次运行重建 dist/.stage/talon-<version>-linux-<arch>/ 并覆盖同名产物；
# 任何一步失败都以非 0 退出（set -euo pipefail + die）。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEPLOY="$ROOT/deploy"
OUT="${TALON_DIST:-$ROOT/dist}"
ARCHES="${TALON_ARCHES:-amd64 arm64}"
VERSION_JSON="$DEPLOY/talon-version.json"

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
    die "找不到 go。装 Go 或设置 GO=/path/to/go（Windows 上也可 export PATH=\"/c/Programs/go/bin:\$PATH\"）"
  fi
fi
export GOCACHE="${GOCACHE:-$ROOT/.gocache}"

mkdir -p "$OUT" || die "无法创建产物目录 $OUT"

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    python3 -c 'import hashlib,sys;print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "$1"
  fi
}

size_of() { wc -c <"$1" | tr -d ' '; }

# ELF 头检查：e_machine 在偏移 18，小端。3e00=x86-64，b700=AArch64。
elf_machine() { od -An -tx1 -j18 -N2 "$1" | tr -d ' \n'; }

expect_machine() {
  case "$1" in
    amd64) echo 3e00 ;;
    arm64) echo b700 ;;
    *) echo "" ;;
  esac
}

say "Talon Linux 分发包构建"
say "  仓库     $ROOT"
say "  版本     $VERSION"
say "  架构     $ARCHES"
say "  产物目录 $OUT"
say "  go       $GO_BIN ($("$GO_BIN" version 2>/dev/null | awk '{print $3}'))"
say ""

STAGE_ROOT="$OUT/.stage"
rm -rf "$STAGE_ROOT"
mkdir -p "$STAGE_ROOT"

HAVE_PY3=0
command -v python3 >/dev/null 2>&1 && HAVE_PY3=1

# ---------------------------------------------------------------- 打包
# tar 里的 uid/gid/权限必须显式给定：Windows（MSYS）上 chmod 基本是空操作，
# 直接 `tar czf` 会把二进制记成 0644，解包后 `./talon` 不可执行。
# 所以优先用 python3 的 tarfile 写死 0755/0644 与 root:root，且同名硬链接只存一份。
pack_with_python() {
  local stage="$1" out="$2"
  python3 - "$stage" "$out" <<'PY'
import gzip, os, sys, tarfile

stage, out = sys.argv[1], sys.argv[2]
base = os.path.basename(stage)
epoch = int(os.environ.get("TALON_SOURCE_DATE_EPOCH") or 0)


def mode_for(rel, is_dir):
    if is_dir:
        return 0o755
    name = os.path.basename(rel)
    if name == "talon" or name.startswith("talon-linux-") or name.endswith(".sh"):
        return 0o755
    return 0o644


def norm(rel):
    return base if rel in ("", ".") else base + "/" + rel.replace(os.sep, "/")


seen = {}
raw = open(out, "wb")
# gzip 头里的 mtime 也固定成 epoch（默认 0），否则即使内容一致，两次构建的字节也不同。
gz = gzip.GzipFile(filename="", mode="wb", fileobj=raw, mtime=epoch, compresslevel=9)
tf = tarfile.open(fileobj=gz, mode="w", format=tarfile.GNU_FORMAT)
try:
    root = tf.gettarinfo(stage, arcname=base)
    root.type = tarfile.DIRTYPE
    root.mode = 0o755
    root.uid = root.gid = 0
    root.uname = root.gname = "root"
    root.mtime = epoch or int(os.stat(stage).st_mtime)
    tf.addfile(root)
    for dirpath, dirnames, filenames in os.walk(stage):
        dirnames.sort()
        filenames.sort()
        rel_dir = os.path.relpath(dirpath, stage)
        rel_dir = "" if rel_dir == "." else rel_dir
        if rel_dir:
            ti = tf.gettarinfo(dirpath, arcname=norm(rel_dir))
            ti.type = tarfile.DIRTYPE
            ti.mode = 0o755
            ti.uid = ti.gid = 0
            ti.uname = ti.gname = "root"
            ti.mtime = epoch or int(os.stat(dirpath).st_mtime)
            tf.addfile(ti)
        for fn in filenames:
            full = os.path.join(dirpath, fn)
            rel = os.path.join(rel_dir, fn) if rel_dir else fn
            st = os.stat(full)
            key = (st.st_dev, st.st_ino)
            ti = tarfile.TarInfo(norm(rel))
            ti.uid = ti.gid = 0
            ti.uname = ti.gname = "root"
            ti.mtime = epoch or int(max(st.st_mtime, os.stat(stage).st_mtime))
            if st.st_nlink > 1 and key in seen:
                ti.type = tarfile.LNKTYPE
                ti.linkname = seen[key]
                ti.size = 0
                ti.mode = mode_for(rel, False)
                tf.addfile(ti)
                continue
            seen[key] = norm(rel)
            ti.type = tarfile.REGTYPE
            ti.size = st.st_size
            ti.mode = mode_for(rel, False)
            with open(full, "rb") as fh:
                tf.addfile(ti, fh)
finally:
    tf.close()
    gz.close()
    raw.close()
print("packed", out)
PY
}

pack_with_tar() {
  local stage="$1" out="$2"
  say "      注意：没有 python3，改用 tar 打包；权限取自磁盘，Windows 上二进制可能是 0644"
  tar czf "$out" --owner=0 --group=0 --numeric-owner -C "$(dirname "$stage")" "$(basename "$stage")"
}

render_readme() {
  local arch="$1" dest="$2" sha="$3"
  sed -e "s|{{VERSION}}|$VERSION|g" \
    -e "s|{{ARCH}}|$arch|g" \
    -e "s|{{DATE}}|$(date +%Y-%m-%d)|g" \
    -e "s|{{SHA256}}|$sha|g" \
    "$DEPLOY/README-linux-tarball.md" >"$dest"
}

# ---------------------------------------------------------------- 主循环
BUILT_TGZ=()
for ARCH in $ARCHES; do
  case "$ARCH" in
    amd64 | arm64) ;;
    *) die "不支持的架构：$ARCH（只支持 amd64 / arm64）" ;;
  esac
  WANT_MACHINE="$(expect_machine "$ARCH")"
  BIN="$OUT/talon-linux-$ARCH"
  # go / python 是原生程序：Windows 上不认 /c/... 形式的路径，给它们 C:/... 形式
  # （MSYS 的 `pwd -W` 正好输出这个；Linux 上没有 -W，退回普通 pwd）。
  OUT_NATIVE="$(cd "$OUT" && { pwd -W 2>/dev/null || pwd; })"
  say "[$ARCH] go build"
  ( cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" "$GO_BIN" build \
      -trimpath -buildvcs=false -ldflags "-s -w -buildid=" -o "$OUT_NATIVE/talon-linux-$ARCH" ./cmd/talon ) \
    || die "go build linux/$ARCH 失败"
  [ -s "$BIN" ] || die "构建产物为空：$BIN"
  [ "$(head -c 4 "$BIN" | od -An -c | tr -d ' \n')" = "177ELF" ] || die "$BIN 不是 ELF 文件"
  GOT_MACHINE="$(elf_machine "$BIN")"
  [ "$GOT_MACHINE" = "$WANT_MACHINE" ] || die "$BIN 架构不对：e_machine=$GOT_MACHINE，期望 $WANT_MACHINE"
  say "       $BIN  $(size_of "$BIN") 字节"

  STAGE="$STAGE_ROOT/talon-$VERSION-linux-$ARCH"
  rm -rf "$STAGE"
  mkdir -p "$STAGE"
  cp -f "$BIN" "$STAGE/talon-linux-$ARCH" || die "复制二进制失败"
  # 同目录再放一个短名 `talon`：tar 层用硬链接记录（只占一份体积），解包后两个名字都能用。
  ln "$STAGE/talon-linux-$ARCH" "$STAGE/talon" 2>/dev/null \
    || cp -f "$STAGE/talon-linux-$ARCH" "$STAGE/talon"
  cp -f "$DEPLOY/install-linux.sh" "$STAGE/install-linux.sh" || die "复制 install-linux.sh 失败"
  cp -f "$DEPLOY/verify-linux.sh" "$STAGE/verify-linux.sh" || die "复制 verify-linux.sh 失败"
  cp -f "$DEPLOY/talon-node.service" "$STAGE/talon-node.service" || die "复制 talon-node.service 失败"
  cp -f "$DEPLOY/talon-hub.service" "$STAGE/talon-hub.service" || die "复制 talon-hub.service 失败"
  cp -f "$VERSION_JSON" "$STAGE/talon-version.json" || die "复制 talon-version.json 失败"
  BIN_SHA="$(sha256_of "$STAGE/talon-linux-$ARCH")"
  render_readme "$ARCH" "$STAGE/README.md" "$BIN_SHA"
  # SHA256SUMS 覆盖包内除自身以外的每个文件：talon update 解压后逐条比对。
  # 用 find + sort 保证顺序稳定；tar 里的同名硬链接也算独立条目。
  (
    cd "$STAGE"
    find . -type f ! -name SHA256SUMS | sed 's|^\./||' | LC_ALL=C sort |
      while IFS= read -r f; do printf '%s  %s\n' "$(sha256_of "$f")" "$f"; done >SHA256SUMS
  ) || die "生成 SHA256SUMS 失败"

  TGZ="$OUT/talon-$VERSION-linux-$ARCH.tar.gz"
  rm -f "$TGZ"
  if [ "$HAVE_PY3" = 1 ]; then
    # python3 也是原生程序：路径统一给 C:/... 形式（Linux 上两者相同）
    pack_with_python "$OUT_NATIVE/.stage/$(basename "$STAGE")" "$OUT_NATIVE/talon-$VERSION-linux-$ARCH.tar.gz" \
      || die "打包失败：$TGZ"
  else
    pack_with_tar "$STAGE" "$TGZ" || die "打包失败：$TGZ"
  fi
  [ -s "$TGZ" ] || die "产物为空：$TGZ"
  BUILT_TGZ+=("$TGZ")
  say "       打包完成 $(size_of "$TGZ") 字节"
done

rm -rf "$STAGE_ROOT"

# ---------------------------------------------------------------- 结果
say ""
say "── 产物 ──"
for TGZ in "${BUILT_TGZ[@]}"; do
  say "  $TGZ"
  say "    $(size_of "$TGZ") 字节  sha256=$(sha256_of "$TGZ")"
  say "    内容："
  tar tzf "$TGZ" | sed 's/^/      /'
done
for ARCH in $ARCHES; do
  say "  $OUT/talon-linux-$ARCH  $(size_of "$OUT/talon-linux-$ARCH") 字节（单独二进制，--online 逃生口用）"
done
