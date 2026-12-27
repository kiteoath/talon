#!/usr/bin/env python3
"""Talon 屏幕租约验收（二期 ③）。自起临时实例，跑完清理。"""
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
    return re.search(r'node_token\s*=\s*"([^"]+)"', raw).group(1)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--exe", required=True)
    args = ap.parse_args()
    exe = os.path.abspath(args.exe)

    root = tempfile.mkdtemp(prefix=".verify-lease-", dir=os.path.dirname(exe))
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
                                 "--token", token, "--data-dir", node_dir, "--name", "lease-verify",
                                 "--allow-local-hub"],
                                stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)
        procs.append(node)

        def rec():
            _, nodes = api(base, token, "GET", "/nodes")
            for n in nodes if isinstance(nodes, list) else []:
                if n.get("name") == "lease-verify":
                    return n
            return None

        n = wait_for(rec, 15)
        if n and n.get("status") == "pending":
            api(base, token, "POST", f"/nodes/{n['id']}/approve", {})
            n = wait_for(lambda: (rec() or {}).get("status") == "approved" and rec(), 10)
        if not n:
            report("node 连上", False); return 1
        report("node 连上", bool(n.get("online")), n.get("id"))
        nid = n["id"]

        def invoke(action, params, session="s1", timeout=15000):
            st, body = api(base, token, "POST", "/invoke",
                           {"host": nid, "action": action, "params": params,
                            "session": session, "timeout_ms": timeout})
            if st != 200:
                # 409 时 /invoke 返回 {"error":{"code","message"}}，没有 output
                err = body.get("error")
                if isinstance(err, dict):
                    return st, {"ok": False, "error": err}
                return st, {"ok": False, "error": {"code": body.get("code"), "message": body.get("message")}}
            out = body.get("output") or ""
            try:
                return st, json.loads(out) if out.strip() else {}
            except json.JSONDecodeError:
                return st, {"raw": out}

        # 1. 不带租约（无人持有）→ 与原来一致
        st, out = invoke("computer.act", {"action": "click", "x": 5, "y": 5}, session="s1")
        report("不带 lease_id 正常执行（兼容）", st == 200 and out.get("ok") is True, out)

        # 2. 申请租约
        st, body = api(base, token, "POST", "/lease", {"resource": "screen", "session": "s1", "ttl_ms": 300000})
        lease = body.get("lease_id")
        report("POST /lease", st in (200, 201) and bool(lease), f"{st} {lease}")
        if not lease:
            return 1

        # 3. 别的 session 不带租约 → 409 LEASE_HELD
        st, out = invoke("computer.act", {"action": "click", "x": 6, "y": 6}, session="s2")
        code = (out.get("error") or {}).get("code") if isinstance(out.get("error"), dict) else out.get("code")
        report("他人 session 被拒（LEASE_HELD）", st == 409 and code == "LEASE_HELD", f"{st} {code}")

        # 4. 持有者带租约执行 → 成功
        st, out = invoke("computer.act", {"action": "click", "x": 7, "y": 7, "lease_id": lease}, session="s1")
        report("持有者带 lease_id 执行", st == 200 and out.get("ok") is True, out)

        # 5. 别人用这个 lease_id → LEASE_INVALID
        st, out = invoke("computer.act", {"action": "click", "x": 8, "y": 8, "lease_id": lease}, session="s2")
        code = (out.get("error") or {}).get("code") if isinstance(out.get("error"), dict) else out.get("code")
        report("他人用别人租约被拒（LEASE_INVALID）", st == 409 and code == "LEASE_INVALID", f"{st} {code}")

        # 6. 同 session 重复申请幂等
        st, body2 = api(base, token, "POST", "/lease", {"resource": "screen", "session": "s1", "ttl_ms": 300000})
        report("同 session 重复申请幂等", body2.get("lease_id") == lease, body2.get("lease_id"))

        # 7. TTL 边界
        st, _ = api(base, token, "POST", "/lease", {"resource": "screen", "session": "s3", "ttl_ms": 4000})
        report("TTL 下限被拒", st == 400, st)
        st, _ = api(base, token, "POST", "/lease", {"resource": "screen", "session": "s3", "ttl_ms": 2000000})
        report("TTL 上限被拒", st == 400, st)

        # 8. screen.snapshot 同样受保护
        st, out = invoke("screen.snapshot", {"format": "png"}, session="s2")
        code = (out.get("error") or {}).get("code") if isinstance(out.get("error"), dict) else out.get("code")
        report("screen.snapshot 他人被拒", st == 409 and code == "LEASE_HELD", f"{st} {code}")

        # 9. DELETE 后他人可用
        st, _ = api(base, token, "DELETE", f"/lease/{lease}?session=s1", None)
        report("DELETE /lease", st in (200, 204), st)
        st, out = invoke("computer.act", {"action": "click", "x": 9, "y": 9}, session="s2")
        report("释放后他人可执行", st == 200 and out.get("ok") is True, out)

        # 10. 过期自动释放（TTL 5 秒）
        st, body = api(base, token, "POST", "/lease", {"resource": "screen", "session": "s4", "ttl_ms": 5000})
        short = body.get("lease_id")
        st, out = invoke("computer.act", {"action": "click", "x": 10, "y": 10}, session="s5")
        report("短期租约占用中他人被拒", st == 409, st)
        time.sleep(6)
        st, out = invoke("computer.act", {"action": "click", "x": 11, "y": 11}, session="s5")
        report("租约过期后自动释放", st == 200 and out.get("ok") is True, out)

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
