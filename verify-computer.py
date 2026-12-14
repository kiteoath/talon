#!/usr/bin/env python3
"""Talon 桌面操作验收（路线图 ⑧c）。

真点、真打字、真按键：起一个 WinForms 测试窗口（自己把控件屏幕坐标和状态写文件），
用 computer.act 操作它，再读状态文件确认结果。自起临时实例，跑完清理。
"""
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
import urllib.error
import urllib.request

CREATE_NO_WINDOW = 0x08000000
HERE = os.path.dirname(os.path.abspath(__file__))
RESULTS = []


def report(name, ok, detail=""):
    RESULTS.append((name, bool(ok)))
    print(("PASS  " if ok else "FAIL  ") + name + ("  :: " + str(detail) if detail else ""))


def free_port():
    s = socket.socket(); s.bind(("127.0.0.1", 0)); p = s.getsockname()[1]; s.close(); return p


def api(base, token, method, path, body=None, timeout=40):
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


def read_kv(path):
    out = {}
    try:
        with open(path, "r", encoding="utf-8-sig") as f:
            for line in f:
                line = line.strip()
                if "=" in line:
                    k, v = line.split("=", 1)
                    out[k.strip()] = v
    except OSError:
        return None
    return out


def read_rects(path):
    kv = read_kv(path)
    if not kv:
        return None
    rects = {}
    for key in ("btn", "tb"):
        if key not in kv:
            return None
        try:
            x, y, w, h = [int(v) for v in kv[key].split(",")]
        except ValueError:
            return None
        rects[key] = {"x": x, "y": y, "w": w, "h": h, "cx": x + w // 2, "cy": y + h // 2}
    return rects


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--exe", required=True)
    args = ap.parse_args()
    exe = os.path.abspath(args.exe)

    root = tempfile.mkdtemp(prefix=".verify-comp-", dir=os.path.dirname(exe))
    hub_dir = os.path.join(root, "hub")
    node_dir = os.path.join(root, "node")
    os.makedirs(hub_dir, exist_ok=True)
    os.makedirs(node_dir, exist_ok=True)
    port = free_port()
    base = f"http://127.0.0.1:{port}"
    procs = []
    harness = None
    print(f"[env] root={root} port={port}")

    try:
        hub = subprocess.Popen([exe, "hub", "--port", str(port), "--data-dir", hub_dir],
                               stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                               stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)
        procs.append(hub)
        if not wait_health(base):
            report("hub 启动", False)
            return 1
        token = read_token(hub_dir)

        node = subprocess.Popen([exe, "node", "--hub", f"ws://127.0.0.1:{port}/hub",
                                 "--token", token, "--data-dir", node_dir, "--name", "comp-verify",
                                 "--allow-local-hub"],
                                stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)
        procs.append(node)

        def node_rec():
            _, nodes = api(base, token, "GET", "/nodes")
            for n in nodes if isinstance(nodes, list) else []:
                if n.get("name") == "comp-verify":
                    return n
            return None

        n = wait_for(node_rec, 15)
        if not n:
            report("node 连上", False)
            return 1
        if n.get("status") == "pending":
            api(base, token, "POST", f"/nodes/{n['id']}/approve", {})
            n = wait_for(lambda: (node_rec() or {}).get("status") == "approved" and node_rec(), 10)
        report("node 连上并批准", bool(n and n.get("online")), n and n.get("id"))
        caps = (n or {}).get("caps") or []
        report("caps 含 computer.act", "computer.act" in caps, ",".join(caps))
        nid = n["id"]

        def act(params):
            st, body = api(base, token, "POST", "/invoke",
                           {"host": nid, "action": "computer.act", "params": params,
                            "session": "verify", "timeout_ms": 30000})
            out = body.get("output") or ""
            try:
                parsed = json.loads(out) if out.strip() else {}
            except json.JSONDecodeError:
                parsed = {"raw": out}
            return st, body, parsed

        state_file = os.path.join(root, "state.txt")
        coords_file = os.path.join(root, "coords.txt")
        harness = subprocess.Popen(["powershell", "-NoProfile", "-ExecutionPolicy", "Bypass",
                                    "-File", os.path.join(HERE, "verify-computer-harness.ps1"),
                                    "-StateFile", state_file, "-CoordsFile", coords_file],
                                   stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                   stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)
        rects = wait_for(lambda: read_rects(coords_file), 20)
        report("测试窗口已就绪（拿到控件坐标）", bool(rects),
               rects and f"btn={rects['btn']['cx']},{rects['btn']['cy']}")
        if not rects:
            return 1

        btn = rects["btn"]
        st, body, out = act({"action": "click", "x": btn["cx"], "y": btn["cy"], "button": "left", "count": 1})
        report("computer.act click 返回 ok", st == 200 and out.get("ok") is True, out)
        clicked = wait_for(lambda: (lambda kv: kv if kv and kv.get("clicked") == "1" else None)(read_kv(state_file)), 10)
        report("点击真的生效（按钮收到 Click）", bool(clicked), clicked and clicked.get("title"))

        tb = rects["tb"]
        act({"action": "click", "x": tb["cx"], "y": tb["cy"]})
        time.sleep(0.5)
        st, body, out = act({"action": "type", "text": "hello 世界"})
        report("computer.act type 返回 ok", st == 200 and out.get("ok") is True, out)
        typed = wait_for(lambda: (lambda kv: kv if kv and "hello" in kv.get("text", "") else None)(read_kv(state_file)), 10)
        report("文本框收到输入（含中文）", bool(typed) and "世界" in (typed or {}).get("text", ""),
               (typed or {}).get("text", "")[:40])

        st, body, out = act({"action": "key", "keys": "ctrl+a"})
        report("computer.act key 返回 ok", st == 200 and out.get("ok") is True, out)

        st, body, out = act({"action": "scroll", "x": tb["cx"], "y": tb["cy"], "delta": -2})
        report("computer.act scroll 返回 ok", st == 200 and out.get("ok") is True, out)

        st, body, out = act({"action": "click", "x": 10})
        report("缺 y 参数被拒", "error" in json.dumps(out).lower(), out)

        st, body, out = act({"action": "key", "keys": "alt+f4"})
        report("computer.act alt+f4 返回 ok", st == 200 and out.get("ok") is True, out)
        closed = wait_for(lambda: harness.poll() is not None, 10)
        report("窗口被 alt+f4 关闭", bool(closed), f"rc={harness.poll()}")

    finally:
        if harness and harness.poll() is None:
            try:
                subprocess.run(["taskkill", "/F", "/T", "/PID", str(harness.pid)],
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=10)
            except Exception:
                pass
        for p in reversed(procs):
            try:
                subprocess.run(["taskkill", "/F", "/T", "/PID", str(p.pid)],
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=15)
            except Exception:
                pass
        time.sleep(0.5)
        shutil.rmtree(root, ignore_errors=True)
        print("[cleanup] 已删除 " + root + " 存在=" + str(os.path.exists(root)))
        try:
            s = socket.socket(); s.bind(("127.0.0.1", port)); s.close()
            print("[cleanup] 端口已释放")
        except OSError:
            print("[cleanup] 警告：端口仍占用")

    ok = sum(1 for _, v in RESULTS if v)
    print(f"\n结果：{ok}/{len(RESULTS)} 通过")
    print("ALL PASS" if ok == len(RESULTS) else "FAILED: " + ", ".join(n for n, v in RESULTS if not v))
    return 0 if ok == len(RESULTS) else 1


if __name__ == "__main__":
    sys.exit(main())
