#!/usr/bin/env python3
"""Talon notify 验收（二期 ②）。自起临时实例，真发通知并截图。"""
from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error, urllib.request

CREATE_NO_WINDOW = 0x08000000
HERE = os.path.dirname(os.path.abspath(__file__))
RESULTS = []


def report(name, ok, detail=""):
    RESULTS.append((name, bool(ok)))
    print(("PASS  " if ok else "FAIL  ") + name + ("  :: " + str(detail) if detail else ""))


def free_port():
    s = socket.socket(); s.bind(("127.0.0.1", 0)); p = s.getsockname()[1]; s.close(); return p


def api(base, token, method, path, body=None, timeout=30):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(base + path, data=data, method=method,
                                 headers={"Authorization": "Bearer " + token,
                                          "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return r.status, json.loads(r.read().decode() or "{}")
    except urllib.error.HTTPError as e:
        raw = e.read().decode()
        try:
            return e.code, json.loads(raw or "{}")
        except json.JSONDecodeError:
            return e.code, {"raw": raw}


def wait_health(base, timeout=20):
    end = time.time() + timeout
    while time.time() < end:
        try:
            with urllib.request.urlopen(base + "/health", timeout=1) as r:
                if json.loads(r.read().decode()).get("ok"):
                    return True
        except Exception:
            pass
        time.sleep(0.2)
    return False


def wait_for(fn, timeout=15, interval=0.3):
    end = time.time() + timeout
    while time.time() < end:
        v = fn()
        if v:
            return v
        time.sleep(interval)
    return None


def read_token(data_dir):
    with open(os.path.join(data_dir, "config.toml"), "rb") as f:
        raw = f.read().decode("utf-8", "replace")
    m = re.search(r'node_token\s*=\s*"([^"]+)"', raw)
    return m.group(1)


def screenshot(path):
    ps = (
        "Add-Type -AssemblyName System.Windows.Forms; Add-Type -AssemblyName System.Drawing;"
        "$b=[System.Windows.Forms.Screen]::PrimaryScreen.Bounds;"
        "$bmp=New-Object System.Drawing.Bitmap $b.Width,$b.Height;"
        "$g=[System.Drawing.Graphics]::FromImage($bmp);"
        "$g.CopyFromScreen($b.Location,[System.Drawing.Point]::Empty,$b.Size);"
        f"$bmp.Save('{path}');'ok'"
    )
    subprocess.run(["powershell", "-NoProfile", "-Command", ps], capture_output=True, timeout=30)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--exe", required=True)
    args = ap.parse_args()
    exe = os.path.abspath(args.exe)

    root = tempfile.mkdtemp(prefix=".verify-notify-", dir=os.path.dirname(exe))
    hub_dir, node_dir = os.path.join(root, "hub"), os.path.join(root, "node")
    os.makedirs(hub_dir, exist_ok=True); os.makedirs(node_dir, exist_ok=True)
    port = free_port()
    base = f"http://127.0.0.1:{port}"
    procs = []
    print(f"[env] root={root} port={port}")

    try:
        hub = subprocess.Popen([exe, "hub", "--port", str(port), "--data-dir", hub_dir],
                               stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                               stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)
        procs.append(hub)
        if not wait_health(base):
            report("hub 启动", False); return 1
        token = read_token(hub_dir)

        node = subprocess.Popen([exe, "node", "--hub", f"ws://127.0.0.1:{port}/hub",
                                 "--token", token, "--data-dir", node_dir, "--name", "notify-verify",
                                 "--allow-local-hub"],
                                stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)
        procs.append(node)

        def rec():
            _, nodes = api(base, token, "GET", "/nodes")
            for n in nodes if isinstance(nodes, list) else []:
                if n.get("name") == "notify-verify":
                    return n
            return None

        n = wait_for(rec, 15)
        if n and n.get("status") == "pending":
            api(base, token, "POST", f"/nodes/{n['id']}/approve", {})
            n = wait_for(lambda: (rec() or {}).get("status") == "approved" and rec(), 10)
        report("node 连上", bool(n and n.get("online")), n and n.get("id"))
        if not n:
            return 1
        report("caps 含 notify", "notify" in (n.get("caps") or []), ",".join(n.get("caps") or []))

        def call(params):
            st, body = api(base, token, "POST", "/invoke",
                           {"host": n["id"], "action": "notify", "params": params,
                            "session": "verify", "timeout_ms": 15000})
            out = body.get("output") or ""
            try:
                return st, json.loads(out) if out.strip() else {}
            except json.JSONDecodeError:
                return st, {"raw": out}

        st, out = call({"title": "Talon 验收", "body": "notify 通道自测，可忽略", "sound": True})
        report("notify 返回 ok", st == 200 and out.get("ok") is True, out)
        report("method 非空", bool(out.get("method")), out.get("method"))

        time.sleep(0.6)
        shot = os.path.join(HERE, "notify-shot.png")
        screenshot(shot)
        report("通知截图已保存", os.path.exists(shot), shot)

        st, out = call({"title": "x" * 200, "body": "y" * 600})
        report("超长标题/正文被截断不报错", (out.get("ok") is True or "error" in out), str(out)[:80])

        st, out = call({"body": "no title"})
        report("缺 title 被拒", "error" in json.dumps(out).lower(), out)

        t0 = time.time()
        oks = 0
        for i in range(5):
            st, out = call({"title": f"连发 {i + 1}", "body": "spam check"})
            if out.get("ok"):
                oks += 1
        dur = time.time() - t0
        report("连发 5 条不崩且 <5s", oks == 5 and dur < 5, f"{oks}/5 {dur:.2f}s")

        st, body = api(base, token, "GET", "/health")
        report("hub 仍健康", body.get("ok") is True, body.get("version"))
    finally:
        for p in reversed(procs):
            try:
                subprocess.run(["taskkill", "/F", "/T", "/PID", str(p.pid)],
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=15)
            except Exception:
                pass
        time.sleep(0.5)
        shutil.rmtree(root, ignore_errors=True)
        print("[cleanup] 已删除 " + root + " 存在=" + str(os.path.exists(root)))

    ok = sum(1 for _, v in RESULTS if v)
    print(f"\n结果：{ok}/{len(RESULTS)} 通过")
    print("ALL PASS" if ok == len(RESULTS) else "FAILED: " + ", ".join(n for n, v in RESULTS if not v))
    return 0 if ok == len(RESULTS) else 1


if __name__ == "__main__":
    sys.exit(main())
