#!/usr/bin/env python3
"""Talon 输出与连接上限验收（AUDIT 1.6）。自起临时实例，跑完清理。

覆盖：默认参数行为不变、/invoke 与 /invoke/stream 的超限、连接数上限、
参数 0 表示不限制、超限后 hub 仍可用。
"""
from __future__ import annotations

import argparse
import asyncio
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

import websockets

CREATE_NO_WINDOW = 0x08000000
RESULTS = []
PROCS = []


def report(name, ok, detail=""):
    RESULTS.append((name, bool(ok)))
    print(("PASS  " if ok else "FAIL  ") + name + ("  :: " + str(detail) if detail else ""))


def free_port():
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    p = s.getsockname()[1]
    s.close()
    return p


def api(base, token, method, path, body=None, timeout=60):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(
        base + path, data=data, method=method,
        headers={"Authorization": "Bearer " + token, "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return r.status, json.loads(r.read().decode() or "{}")
    except urllib.error.HTTPError as e:
        raw = e.read().decode()
        try:
            return e.code, json.loads(raw or "{}")
        except json.JSONDecodeError:
            return e.code, {"raw": raw}


def err_of(body):
    """Return (code, detail) from either the nested or the flat error shape."""
    if not isinstance(body, dict):
        return None, {}
    nested = body.get("error")
    if isinstance(nested, dict):
        return nested.get("code"), nested.get("detail") or {}
    return body.get("code"), body.get("detail") or {}


def wait_health(base, timeout=25):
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


def wait_for(fn, timeout=20, interval=0.3):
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
    return re.search(r'node_token\s*=\s*"([^"]+)"', raw).group(1)


def spawn(args):
    p = subprocess.Popen(args, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                         stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)
    PROCS.append(p)
    return p


def start_stack(exe, root, tag, hub_args=(), node=True):
    """Start a hub (plus one node) in its own dirs; returns (base, token, node_id, hub_dir)."""
    hub_dir = os.path.join(root, tag + "-hub")
    node_dir = os.path.join(root, tag + "-node")
    os.makedirs(hub_dir, exist_ok=True)
    os.makedirs(node_dir, exist_ok=True)
    port = free_port()
    base = f"http://127.0.0.1:{port}"
    spawn([exe, "hub", "--port", str(port), "--data-dir", hub_dir, *hub_args])
    if not wait_health(base):
        return base, None, None, hub_dir
    token = read_token(hub_dir)
    if not node:
        return base, token, None, hub_dir
    name = tag + "-node"
    spawn([exe, "node", "--hub", f"ws://127.0.0.1:{port}/hub", "--token", token,
           "--data-dir", node_dir, "--name", name, "--allow-local-hub"])

    def rec():
        _, nodes = api(base, token, "GET", "/nodes")
        for n in nodes if isinstance(nodes, list) else []:
            if n.get("name") == name:
                return n
        return None

    n = wait_for(rec, 20)
    if n and n.get("status") == "pending":
        api(base, token, "POST", f"/nodes/{n['id']}/approve", {})
        n = wait_for(lambda: (rec() or {}).get("status") == "approved" and rec(), 10)
    n = wait_for(lambda: (rec() or {}).get("online") and rec(), 15) or n
    return base, token, (n or {}).get("id"), hub_dir


def invoke(base, token, nid, command, timeout=15000, session="limit"):
    st, body = api(base, token, "POST", "/invoke",
                   {"host": nid, "action": "shell.exec",
                    "params": {"command": command, "timeout_ms": timeout},
                    "session": session, "timeout_ms": timeout})
    return st, body


def invoke_stream(base, token, nid, command, timeout=15000):
    payload = json.dumps({"host": nid, "action": "shell.exec",
                          "params": {"command": command, "timeout_ms": timeout},
                          "session": "limit-stream", "timeout_ms": timeout}).encode()
    req = urllib.request.Request(
        base + "/invoke/stream", data=payload, method="POST",
        headers={"Authorization": "Bearer " + token, "Content-Type": "application/json",
                 "Accept": "text/event-stream"})
    events = []
    try:
        with urllib.request.urlopen(req, timeout=timeout / 1000 + 25) as r:
            status = r.status
            cur = None
            for raw in r:
                line = raw.decode("utf-8", "replace").rstrip("\r\n")
                if line.startswith("event:"):
                    cur = line[6:].strip()
                elif line.startswith("data:"):
                    events.append((cur, line[5:].strip()))
                elif line == "":
                    cur = None
            return status, events
    except urllib.error.HTTPError as e:
        return e.code, [("http-error", e.read().decode("utf-8", "replace"))]


def sse_has_error(events, code):
    for ev, data in events:
        if ev == "error" and code in data:
            return True
    return False


BIG = "Write-Output ('x' * 4096)"


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--exe", required=True)
    args = ap.parse_args()
    exe = os.path.abspath(args.exe)
    # 临时目录必须建在 exe 旁边：本机对 C:\Projects 下的 exe 写系统 Temp 有
    # 目录策略限制（verify.py 也是这么做的）。data-dir 落到系统 Temp 时
    # hub 会静默起不来，表现为 /health 一直超时。
    root = tempfile.mkdtemp(prefix=".verify-limit-", dir=os.path.dirname(exe))
    print(f"[env] root={root}")
    try:
        # --- A. 默认参数：行为不变 ---
        base, token, nid, _ = start_stack(exe, root, "default")
        if not nid:
            report("默认实例启动", False)
            return 1
        report("默认实例启动（hub+node online）", True, nid)
        st, body = invoke(base, token, nid, "echo TALON_LIMIT_OK")
        out = body.get("output") or ""
        report("默认参数 echo 正常", st == 200 and body.get("ok") is True and "TALON_LIMIT_OK" in out,
               f"{st} {len(out)}B")
        st, body = invoke(base, token, nid, BIG)
        out = body.get("output") or ""
        report("默认参数 4 KiB 输出不被限制", st == 200 and body.get("ok") is True and len(out) >= 4096,
               f"{st} {len(out)}B")

        # --- B. --max-output-bytes 1024 ---
        base, token, nid, _ = start_stack(exe, root, "cap", hub_args=("--max-output-bytes", "1024"))
        if not nid:
            report("小上限实例启动", False)
            return 1
        st, body = invoke(base, token, nid, BIG)
        code, detail = err_of(body)
        report("/invoke 超限 → 413 OUTPUT_LIMIT", st == 413 and code == "OUTPUT_LIMIT", f"{st} {code}")
        report("detail 带 limit/received", int(detail.get("limit_bytes") or 0) == 1024
               and int(detail.get("received_bytes") or 0) > 1024, detail)
        st, body = invoke(base, token, nid, "echo AFTER_LIMIT")
        report("超限后 hub 仍可执行", st == 200 and "AFTER_LIMIT" in (body.get("output") or ""), f"{st}")

        st, events = invoke_stream(base, token, nid, BIG)
        report("/invoke/stream 超限 → event: error OUTPUT_LIMIT",
               st == 200 and sse_has_error(events, "OUTPUT_LIMIT"),
               f"{st} events={[e for e, _ in events][:6]}")
        st, events = invoke_stream(base, token, nid, "echo STREAM_OK")
        has_ok = any("STREAM_OK" in d for e, d in events if e == "data")
        # data 是 base64 的 chunk，解码后再看
        try:
            import base64
            has_ok = has_ok or any("STREAM_OK" in base64.b64decode(json.loads(d).get("chunk", "")).decode("utf-8", "replace")
                                   for e, d in events if e == "data")
        except Exception:
            pass
        report("stream 正常输出不受影响", st == 200 and has_ok, f"{st} {[e for e, _ in events][:6]}")

        # --- C. --max-connections 2 ---
        base, token, _, _ = start_stack(exe, root, "conn", hub_args=("--max-connections", "2"), node=False)
        ws_url = base.replace("http://", "ws://") + "/hub"

        async def conn_round(url, headers, n):
            """Open n sockets in one loop, close them, then try one more.

            Everything must stay inside a single event loop: sockets cannot be
            closed from a second asyncio.run() after their loop is gone.
            """
            held, outcomes = [], []
            for _ in range(n):
                try:
                    ws = await websockets.connect(url, additional_headers=headers, open_timeout=5)
                    held.append(ws)
                    outcomes.append(("ok", 101))
                except websockets.exceptions.InvalidStatus as e:
                    outcomes.append(("status", e.response.status_code))
                except Exception as e:  # noqa: BLE001
                    outcomes.append(("err", str(e)))
            for ws in held:
                try:
                    await ws.close()
                except Exception:  # noqa: BLE001
                    pass
            await asyncio.sleep(0.5)
            try:
                ws2 = await websockets.connect(url, additional_headers=headers, open_timeout=5)
                retry = ("ok", 101)
                await ws2.close()
            except websockets.exceptions.InvalidStatus as e:
                retry = ("status", e.response.status_code)
            except Exception as e:  # noqa: BLE001
                retry = ("err", str(e))
            return outcomes, retry

        headers = {"Authorization": "Bearer " + token}
        outcomes, retry = asyncio.run(conn_round(ws_url, headers, 3))
        report("前 2 条连接成功、第 3 条 503",
               len(outcomes) == 3 and outcomes[0][0] == "ok" and outcomes[1][0] == "ok"
               and outcomes[2] == ("status", 503), outcomes)
        report("释放连接后可再连", retry == ("ok", 101), retry)

        # --- D. 0 表示不限制 ---
        base, token, nid, _ = start_stack(exe, root, "nolimit",
                                          hub_args=("--max-output-bytes", "0", "--max-connections", "0"))
        if not nid:
            report("不限制实例启动", False)
            return 1
        st, body = invoke(base, token, nid, BIG)
        report("--max-output-bytes 0 不限制", st == 200 and len(body.get("output") or "") >= 4096, f"{st}")
        ws_url = base.replace("http://", "ws://") + "/hub"
        headers = {"Authorization": "Bearer " + token}
        outcomes3, _ = asyncio.run(conn_round(ws_url, headers, 4))
        report("--max-connections 0 不限制", all(o[0] == "ok" for o in outcomes3), outcomes3)

    finally:
        for p in reversed(PROCS):
            try:
                subprocess.run(["taskkill", "/F", "/T", "/PID", str(p.pid)],
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=15)
            except Exception:
                pass
        time.sleep(0.5)
        shutil.rmtree(root, ignore_errors=True)
        print(f"[cleanup] 已删除 {root} 存在={os.path.exists(root)}")

    ok = sum(1 for _, v in RESULTS if v)
    print(f"\n结果：{ok}/{len(RESULTS)} 通过")
    print("ALL PASS" if ok == len(RESULTS) else "FAILED: " + ", ".join(n for n, v in RESULTS if not v))
    return 0 if ok == len(RESULTS) else 1


if __name__ == "__main__":
    sys.exit(main())
