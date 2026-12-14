#!/usr/bin/env bash
# Talon Linux 冒烟测试 —— 在目标 Linux 机上跑，验证这个平台的实现真的能用。
#
#   ./verify-linux.sh                      # 用同目录的 talon-linux-amd64
#   ./verify-linux.sh /opt/talon/talon     # 用已安装的二进制
#
# 只依赖 bash + python3（解析 JSON）。不依赖 jq。
# 全部通过退出码 0；有失败退出码 1，并列出失败项。
set -uo pipefail

EXE="${1:-}"
if [ -z "$EXE" ]; then
  case "$(uname -m)" in
    x86_64|amd64)  EXE="$(dirname "$0")/talon-linux-amd64" ;;
    aarch64|arm64) EXE="$(dirname "$0")/talon-linux-arm64" ;;
  esac
fi
EXE="$(cd "$(dirname "$EXE")" && pwd)/$(basename "$EXE")"

PASS=0; FAIL=0; FAILED_ITEMS=()
ok()   { PASS=$((PASS+1)); printf '  PASS  %s   %s\n' "$1" "${2:-}"; }
bad()  { FAIL=$((FAIL+1)); FAILED_ITEMS+=("$1  ${2:-}"); printf '  FAIL  %s   %s\n' "$1" "${2:-}"; }

command -v python3 >/dev/null || { echo "需要 python3" >&2; exit 2; }
[ -x "$EXE" ] || { echo "二进制不可执行：$EXE" >&2; exit 2; }

PORT=$(python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1]);s.close()')
BASE="http://127.0.0.1:$PORT"
WORK="$(mktemp -d /tmp/talon-verify.XXXXXX)"
trap 'kill $HUB_PID $NODE_PID 2>/dev/null; wait $HUB_PID $NODE_PID 2>/dev/null; rm -rf "$WORK"' EXIT
HUB_PID=""; NODE_PID=""

json() { python3 -c "import sys,json;d=json.load(sys.stdin);
import functools
p='$1'
for k in p.split('.'):
    if not k: continue
    d=d[int(k)] if k.isdigit() else d.get(k)
print(d if d is not None else '')" 2>/dev/null; }

api() { # method path [token] [body]
  local m="$1" p="$2" t="${3:-}" b="${4:-}"
  local args=(-s -X "$m" "$BASE$p")
  [ -n "$t" ] && args+=(-H "Authorization: Bearer $t")
  [ -n "$b" ] && args+=(-H "Content-Type: application/json" -d "$b")
  curl "${args[@]}"
}

echo
echo "[1] 二进制自检"
OUT="$("$EXE" doctor --data-dir "$WORK/doctor" 2>&1)"
if echo "$OUT" | grep -q "platform: linux"; then
  ok "doctor 报告 linux"  "$(echo "$OUT" | grep '^platform:')"
else
  bad "doctor 报告 linux"  "$(echo "$OUT" | head -3 | tr '\n' ' ')"
fi
if echo "$OUT" | grep -q "capabilities:"; then
  ok "能力表可读"  "$(echo "$OUT" | grep 'capabilities:')"
else
  bad "能力表可读"
fi

echo
echo "[2] 启动 hub"
HUB_TOKEN="verify-hub-$(date +%s)"
"$EXE" hub --port "$PORT" --data-dir "$WORK/hub" --hub-token "$HUB_TOKEN" \
  >"$WORK/hub.log" 2>&1 &
HUB_PID=$!

for _ in $(seq 1 40); do
  sleep 0.25
  H=$(api GET /health)
  echo "$H" | grep -q '"ok"' && break
done
if echo "$H" | grep -q '"ok": *true\|"ok":true'; then
  ok "hub /health"  "$(echo "$H" | head -c 80)"
else
  bad "hub /health"  "$(tail -3 "$WORK/hub.log")"
  exit 1
fi

NODE_TOKEN=$(python3 -c "
import tomllib,sys
try:
    print(tomllib.load(open('$WORK/hub/config.toml','rb')).get('node_token',''))
except Exception:
    print('')")
if [ -n "$NODE_TOKEN" ]; then
  ok "hub 生成了节点令牌"  "${NODE_TOKEN:0:10}… (${#NODE_TOKEN} 字符)"
else
  bad "hub 生成了节点令牌"
fi

echo
echo "[3] 鉴权"
CODE=$(curl -s -o /dev/null -w '%{http_code}' "$BASE/nodes")
[ "$CODE" = "401" ] || [ "$CODE" = "403" ] && ok "无 token 被拒" "HTTP $CODE" || bad "无 token 被拒" "HTTP $CODE"

CODE=$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $HUB_TOKEN" "$BASE/nodes")
[ "$CODE" = "200" ] && ok "带 token 可读" "HTTP $CODE" || bad "带 token 可读" "HTTP $CODE"

echo
echo "[4] 错误令牌"
"$EXE" node --hub "ws://127.0.0.1:$PORT/hub" --token "tln_wrong_xxx" \
  --data-dir "$WORK/bad" --name bad-node >"$WORK/bad.log" 2>&1
RC=$?
[ "$RC" -ne 0 ] && ok "错误令牌立即退出" "rc=$RC" || bad "错误令牌立即退出" "rc=0，应当拒绝"

echo
echo "[5] 连接与执行"
"$EXE" node --hub "ws://127.0.0.1:$PORT/hub" --token "$NODE_TOKEN" \
  --data-dir "$WORK/node" --name verify-linux >"$WORK/node.log" 2>&1 &
NODE_PID=$!

NODE_ID=""
for _ in $(seq 1 40); do
  sleep 0.25
  NODE_ID=$(api GET /nodes "$HUB_TOKEN" | python3 -c "
import sys,json
try:
    for n in json.load(sys.stdin):
        if n.get('name')=='verify-linux': print(n['id']); break
except Exception: pass" 2>/dev/null)
  [ -n "$NODE_ID" ] && break
done

if [ -n "$NODE_ID" ]; then
  ok "node 连上 hub"  "id=$NODE_ID"
  api POST "/nodes/$NODE_ID/approve" "$HUB_TOKEN" '{}' >/dev/null
  for _ in $(seq 1 40); do
    sleep 0.25
    ON=$(api GET /nodes "$HUB_TOKEN" | python3 -c "
import sys,json
try:
    print(next((str(n.get('online')) for n in json.load(sys.stdin) if n.get('name')=='verify-linux'),''))
except Exception: pass" 2>/dev/null)
    [ "$ON" = "True" ] && break
  done
  [ "$ON" = "True" ] && ok "节点 online" || bad "节点 online" "online=$ON"

  # 核心：真在 Linux shell 里执行
  R=$(api POST /invoke "$HUB_TOKEN" "{\"host\":\"$NODE_ID\",\"action\":\"shell.exec\",\"params\":{\"command\":\"uname -s; echo TALON_LINUX_OK\",\"timeout_ms\":10000},\"session\":\"v\",\"timeout_ms\":15000}")
  OUT_TEXT=$(echo "$R" | python3 -c "import sys,json;print(json.load(sys.stdin).get('output',''))" 2>/dev/null)
  if echo "$OUT_TEXT" | grep -q "Linux" && echo "$OUT_TEXT" | grep -q "TALON_LINUX_OK"; then
    ok "shell.exec 在 Linux 上执行"  "$(echo "$OUT_TEXT" | tr '\n' ' ')"
  else
    bad "shell.exec 在 Linux 上执行"  "$(echo "$R" | head -c 160)"
  fi

  # bash 分支：[[ ]] 语法在 sh 下会失败
  R=$(api POST /invoke "$HUB_TOKEN" "{\"host\":\"$NODE_ID\",\"action\":\"shell.exec\",\"params\":{\"command\":\"[[ 1 -eq 1 ]] && echo BASH_BRANCH\",\"timeout_ms\":10000},\"session\":\"v\",\"timeout_ms\":15000}")
  BASH_OUT=$(echo "$R" | python3 -c "import sys,json;print(json.load(sys.stdin).get('output',''))" 2>/dev/null)
  if echo "$BASH_OUT" | grep -q "BASH_BRANCH"; then
    ok "走的是 bash（[[ ]] 可用）"
  else
    bad "走的是 bash（[[ ]] 可用）"  "$(echo "$R" | head -c 160)"
  fi

  # 环境信息
  R=$(api POST /invoke "$HUB_TOKEN" "{\"host\":\"$NODE_ID\",\"action\":\"sys.info\",\"params\":{},\"session\":\"v\",\"timeout_ms\":10000}")
  echo "$R" | grep -q '"os": *"linux"\|"os":"linux"' && ok "sys.info 报告 linux" || bad "sys.info 报告 linux" "$(echo "$R" | head -c 120)"

  echo
  echo "[6] 断开检测"
  kill "$NODE_PID" 2>/dev/null; wait "$NODE_PID" 2>/dev/null; NODE_PID=""
  for _ in $(seq 1 60); do
    sleep 0.25
    ON=$(api GET /nodes "$HUB_TOKEN" | python3 -c "
import sys,json
try:
    print(next((str(n.get('online')) for n in json.load(sys.stdin) if n.get('name')=='verify-linux'),''))
except Exception: pass" 2>/dev/null)
    [ "$ON" = "False" ] && break
  done
  [ "$ON" = "False" ] && ok "hub 标记离线" || bad "hub 标记离线" "online=$ON"
else
  bad "node 连上 hub"  "$(tail -5 "$WORK/node.log")"
fi

echo
echo "======================================================"
TOTAL=$((PASS+FAIL))
echo "结果：$PASS/$TOTAL 通过"
if [ "$FAIL" -ne 0 ]; then
  echo "失败项："
  for i in "${FAILED_ITEMS[@]}"; do echo "  - $i"; done
  exit 1
fi
echo "ALL PASS"