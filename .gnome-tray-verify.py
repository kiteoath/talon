#!/usr/bin/env python3
"""Drive the GNOME tray verification on the rcoder node through the hub REST API.

Runs in the background on the hub machine: no dependence on the MCP talon_exec
tool, so a stuck exec channel cannot stall the test.

Flow:
  1. read the hub admin token from C:\\Programs\\talon\\config.toml
  2. POST /exec/start on the rcoder node with the verification shell script
  3. poll /exec/{id}/log until the run finishes or the deadline passes
  4. write everything to .gnome-tray-verify.log
"""
import base64
import json
import os
import re
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

HUB = "http://127.0.0.1:18790"
NODE = os.environ.get("TALON_NODE", "n_138ceb716c91")
LOG = Path(r"C:\Projects\talon\.gnome-tray-verify.log")
DEADLINE_S = int(os.environ.get("TALON_DEADLINE", "900"))


def token() -> str:
    text = Path(r"C:\Programs\talon\config.toml").read_text(encoding="utf-8")
    for key in ("token", "admin_token", "hub_token"):
        m = re.search(rf'^\s*{key}\s*=\s*"([^"]+)"', text, re.M)
        if m:
            return m.group(1)
    # fall back to any tln_ literal in the file
    m = re.search(r'(tln_[A-Za-z0-9_\-]+)', text)
    if m:
        return m.group(1)
    raise SystemExit("no token found in config.toml")


def call(path: str, body=None, method="GET") -> dict:
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(
        HUB + path,
        data=data,
        method=method,
        headers={"Authorization": "Bearer " + token(), "Content-Type": "application/json"},
    )
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            return json.loads(r.read().decode() or "{}")
    except urllib.error.HTTPError as e:
        return {"_http_error": e.code, "_body": e.read().decode()[:400]}
    except Exception as e:  # a network blip must not kill the whole run
        return {"_err": str(e)}


REMOTE = r"""set -u
export DEBIAN_FRONTEND=noninteractive
echo "PHASE=start"
# Kill only a real Xvfb binary by exact name. pkill -f would match this
# script's own command line (it contains "Xvfb :5") and kill the run.
command -v Xvfb >/dev/null 2>&1 || { echo "NO_XVFB"; exit 10; }
pkill -x Xvfb 2>/dev/null
sleep 1
Xvfb :5 -screen 1400x900x24 -ac >/tmp/gnome-xvfb.log 2>&1 &
sleep 3
export DISPLAY=:5
if ! xset q >/dev/null 2>&1; then echo "XVFB_FAIL"; exit 10; fi
echo "XVFB_OK"
dbus-run-session -- bash -c '
export DISPLAY=:5
gsettings set org.gnome.shell enabled-extensions "[\"appindicatorsupport@rgcjonas.gmail.com\"]" 2>/dev/null
gsettings set org.gnome.shell disable-user-extensions false 2>/dev/null
echo "EXT=$(gsettings get org.gnome.shell enabled-extensions)"
gnome-shell --x11 --replace >/tmp/gnome-shell.log 2>&1 &
GS=$!
sleep 18
if ! kill -0 $GS 2>/dev/null; then echo "GNOME_SHELL_DIED"; tail -5 /tmp/gnome-shell.log; exit 11; fi
echo "GNOME_SHELL_OK"
TALON_TRAY=sni setsid nohup /home/user/data/talon/talon node \
  --data-dir /tmp/gnome-talon-data --hub wss://dashboard.kites.zone/talon-hub \
  --token "$(grep -oE "tln_[A-Za-z0-9_-]+" /home/user/data/talon/config.toml | head -1)" \
  >/tmp/gnome-talon.log 2>&1 &
sleep 12
echo "--- sni items ---"
dbus-send --session --dest=org.kde.StatusNotifierWatcher --type=method_call --print-reply \
  /StatusNotifierWatcher org.freedesktop.DBus.Properties.Get \
  string:org.kde.StatusNotifierWatcher string:RegisteredStatusNotifierItems 2>&1 | grep -c StatusNotifierItem
echo "--- tray log ---"
grep -i "talon tray" /tmp/gnome-talon.log 2>/dev/null | tail -3
echo "--- screenshot ---"
scrot /tmp/gnome-tray.png 2>/dev/null && echo "SHOT_OK $(stat -c%s /tmp/gnome-tray.png)" || echo "SHOT_FAIL"
pkill -f "talon node --data-dir /tmp/gnome-talon-data" 2>/dev/null
echo "PHASE=end"
' 2>&1
echo "REMOTE_DONE rc=$?"
"""


def main() -> int:
    LOG.write_text("", encoding="utf-8")

    def say(msg: str) -> None:
        line = f"[{time.strftime('%H:%M:%S')}] {msg}"
        print(line, flush=True)
        with LOG.open("a", encoding="utf-8") as f:
            f.write(line + "\n")

    say(f"hub={HUB} node={NODE}")
    started = call(
        "/exec/start",
        {"host": NODE, "action": "shell.exec", "params": {"command": REMOTE}, "timeout_ms": 0},
        method="POST",
    )
    say(f"exec/start -> {started}")
    exec_id = started.get("exec_id")
    if not exec_id:
        say("FATAL: no exec_id; hub rejected the request")
        return 1

    began = time.time()
    seq = 1
    while time.time() - began < DEADLINE_S:
        res = call(f"/exec/{exec_id}/log?offset={seq}")
        for ch in res.get("chunks") or []:
            try:
                text = base64.b64decode(ch.get("data") or "").decode("utf-8", "replace")
            except Exception:
                text = "<undecodable chunk>"
            with LOG.open("a", encoding="utf-8") as f:
                f.write(text)
            print(text, end="", flush=True)
            seq = max(seq, int(ch.get("seq") or seq) + 1)
        if res.get("exited"):
            say(f"finished code={res.get('code')} duration_ms={res.get('duration_ms')}")
            return 0
        if res.get("_err") or res.get("_http_error"):
            say(f"poll warning: {res}")
        time.sleep(2)
    say("TIMEOUT waiting for the remote run")
    return 2


if __name__ == "__main__":
    sys.exit(main())
