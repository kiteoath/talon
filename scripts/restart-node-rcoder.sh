#!/bin/bash
# 热替换后重启 talon 节点：从旧进程捞图形会话环境变量，再 detached 起新进程。
set -u
DIR=/home/user/data/talon
OLD=$(pgrep -f "$DIR/talon node" | head -1 || true)
echo "old pid=${OLD:-none}"

if [ -n "${OLD:-}" ]; then
  for v in DISPLAY XAUTHORITY DBUS_SESSION_BUS_ADDRESS XDG_RUNTIME_DIR; do
    line=$(tr '\0' '\n' < "/proc/$OLD/environ" 2>/dev/null | grep "^$v=" | head -1 || true)
    if [ -n "$line" ]; then export "$line"; fi
  done
  echo "env DISPLAY=${DISPLAY:-} XAUTHORITY=${XAUTHORITY:-}"
  kill -9 "$OLD" 2>/dev/null || true
fi

sleep 1
cd "$DIR" || exit 1
setsid nohup ./talon node --data-dir "$DIR" >> /tmp/talon-node-restart.log 2>&1 &
NEW=$!
echo "new pid=$NEW"
sleep 4
ps -o pid,args -p "$NEW" 2>/dev/null | tail -2
./talon doctor --data-dir "$DIR" 2>&1 | head -6
