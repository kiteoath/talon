#!/usr/bin/env python3
"""Talon 后台进程验收（路线图 ⑧b）。

自起临时 hub + node（随机端口、临时目录），跑完清理；
不占 18790、不写 C:\Programs\talon。

用法：python verify-proc.py --exe <talon.exe>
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
RESULTS = []


def report(name, ok, detail=""):
    RESULTS.append((name, bool(ok)))
    print(("PASS  " if ok else "FAIL  ") + name + ("  :: " + str(detail) if detail else ""))


def free_port() -> int:
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    port = s.getsockname()[1]
    s.close()
    return port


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
    m = re.search(r'node_token\s*=\s*"([^"]+)"', raw)
    if not m:
        raise RuntimeError("config.toml 里没有 node_token")
    return m.group(1)


def pid_alive(pid):
    out = subprocess.run(["tasklist", "/FI", f"PID eq {pid}", "/NH"],
                         capture_output=True, text=True, timeout=15).stdout
    return str(pid) in out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--exe", required=True)
    ap.add_argument("--keep", action="store_true")
    args = ap.parse_args()
    exe = os.path.abspath(args.exe)
    if not os.path.isfile(exe):
        print("找不到 exe: " + exe)
        return 2

    root = tempfile.mkdtemp(prefix=".verify-proc-", dir=os.path.dirname(exe))
    hub_dir = os.path.join(root, "hub")
    node_dir = os.path.join(root, "node")
    os.makedirs(hub_dir, exist_ok=True)
    os.makedirs(node_dir, exist_ok=True)
    port = free_port()
    base = f"http://127.0.0.1:{port}"
    procs = []
    node_proc = None
    print(f"[env] root={root} port={port}")

    try:
        hub = subprocess.Popen([exe, "hub", "--port", str(port), "--data-dir", hub_dir],
                               stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                               stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)
        procs.append(hub)
        if not wait_health(base):
            report("hub 启动", False, "/health 未就绪")
            return 1
        token = read_token(hub_dir)

        node_proc = subprocess.Popen([exe, "node", "--hub", f"ws://127.0.0.1:{port}/hub",
                                      "--token", token, "--data-dir", node_dir, "--name", "proc-verify",
                                      "--allow-local-hub"],
                                     stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                     stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)
        procs.append(node_proc)

        def node_rec():
            _, nodes = api(base, token, "GET", "/nodes")
            for n in nodes if isinstance(nodes, list) else []:
                if n.get("name") == "proc-verify":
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
        if not n:
            return 1
        nid = n["id"]

        def call(action, params, session="verify", timeout=25000):
            st, body = api(base, token, "POST", "/invoke",
                           {"host": nid, "action": action, "params": params,
                            "session": session, "timeout_ms": timeout})
            out = body.get("output") or ""
            try:
                parsed = json.loads(out) if isinstance(out, str) and out.strip() else {}
            except json.JSONDecodeError:
                parsed = {"raw": out}
            return st, body, parsed

        # 1. start（跑 60 秒，够测 log 和 kill）
        st, body, out = call("process.start", {
            "command": "1..300 | ForEach-Object { Write-Output ('tick ' + $_); Start-Sleep -Milliseconds 200 }",
            "name": "ticker",
        })
        proc_id = out.get("process_id")
        pid = out.get("pid")
        report("process.start 立即返回", st == 200 and bool(proc_id) and bool(pid),
               f"{proc_id} pid={pid}")

        # 2. list
        st2, _, out2 = call("process.list", {})
        items = out2.get("processes") or []
        hit = [p for p in items if p.get("process_id") == proc_id]
        report("process.list 含该进程", bool(hit), f"{len(items)} 条")
        if hit:
            keys = set(hit[0].keys())
            need = {"process_id", "pid", "name", "command", "started_at", "running", "exit_code", "log_bytes"}
            report("list 字段齐全", need.issubset(keys), ",".join(sorted(need - keys)) or "ok")

        # 3. log 增量（首拉可能还早，轮询等第一块输出）
        import base64

        def first_log():
            s, _, o = call("process.log", {"process_id": proc_id, "offset": 0})
            cs = o.get("chunks") or []
            txt = b"".join(base64.b64decode(c.get("data", "")) for c in cs).decode("utf-8", "replace")
            if cs and "tick" in txt:
                return cs, o.get("next_offset"), txt
            return None

        got = wait_for(first_log, 15)
        report("process.log 首次有输出", bool(got), (got[2] if got else "")[:40].replace("\n", " "))
        chunks1, next1, text1 = got if got else ([], 0, "")
        time.sleep(1.2)
        _, _, out4 = call("process.log", {"process_id": proc_id, "offset": next1 or 0})
        chunks2 = out4.get("chunks") or []
        text2 = b"".join(base64.b64decode(c.get("data", "")) for c in chunks2).decode("utf-8", "replace")
        report("process.log 增量不重复", bool(chunks2) and text2 not in text1,
               f"offset {next1} → +{len(chunks2)} 块")

        # 4. kill
        st5, _, out5 = call("process.kill", {"process_id": proc_id})
        report("process.kill 返回 ok", st5 == 200 and out5.get("ok") is True, out5)
        gone = wait_for(lambda: (lambda o: o if any(
            p.get("process_id") == proc_id and p.get("running") is False for p in (o.get("processes") or [])) else None)(
            call("process.list", {})[2]), 10)
        report("kill 后 running=false", bool(gone), "")

        # 5. session 隔离
        st6, _, out6 = call("process.start", {"command": "Start-Sleep -Seconds 60",
                                              "name": "iso"}, session="alpha")
        p6 = out6.get("process_id")
        st7, _, out7 = call("process.list", {}, session="beta")
        report("异 session list 看不到", bool(p6) and not any(p.get("process_id") == p6 for p in (out7.get("processes") or [])),
               f"beta 有 {len(out7.get('processes') or [])} 条")
        st8, _, out8 = call("process.kill", {"process_id": p6}, session="beta")
        report("异 session kill 被拒", "not found" in json.dumps(out8).lower(), out8)
        st9, _, out9 = call("process.kill", {"process_id": p6}, session="alpha")
        report("同 session kill 成功", out9.get("ok") is True, out9)

        # 6. 32 上限
        ids = []
        too_many = False
        for i in range(40):
            stx, _, outx = call("process.start", {
                "command": "Start-Sleep -Seconds 90", "name": f"cap{i}"})
            if "TOO_MANY" in json.dumps(outx) or "TOO_MANY" in json.dumps(outx.get("raw", "")):
                too_many = True
                report("32 上限触发", True, f"第 {i + 1} 个被拒")
                break
            if outx.get("process_id"):
                ids.append(outx["process_id"])
        if not too_many:
            report("32 上限触发", False, f"起了 {len(ids)} 个仍未拒绝")
        for pid_ in ids:
            call("process.kill", {"process_id": pid_})

        # 7. Job Object：杀 node，子进程必须一起消失
        stj, _, outj = call("process.start", {
            "command": "Start-Sleep -Seconds 300", "name": "orphan-check"})
        opid = outj.get("pid")
        oproc = outj.get("process_id")
        report("孤儿检查进程已起", bool(opid), f"pid={opid}")
        if opid:
            node_proc.kill()
            time.sleep(2.5)
            report("node 死后子进程消失（Job Object）", not pid_alive(opid), f"pid={opid} 存活={pid_alive(opid)}")

    finally:
        for p in reversed(procs):
            try:
                subprocess.run(["taskkill", "/F", "/T", "/PID", str(p.pid)],
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=15)
            except Exception:
                pass
        time.sleep(0.5)
        if args.keep:
            print("[cleanup] 保留 " + root)
        else:
            shutil.rmtree(root, ignore_errors=True)
            print("[cleanup] 已删除 " + root + " 存在=" + str(os.path.exists(root)))
        try:
            s = socket.socket()
            s.bind(("127.0.0.1", port))
            s.close()
            print("[cleanup] 端口已释放")
        except OSError:
            print("[cleanup] 警告：端口仍占用")

    ok = sum(1 for _, v in RESULTS if v)
    print(f"\n结果：{ok}/{len(RESULTS)} 通过")
    print("ALL PASS" if ok == len(RESULTS) else "FAILED: " + ", ".join(n for n, v in RESULTS if not v))
    return 0 if ok == len(RESULTS) else 1


if __name__ == "__main__":
    sys.exit(main())
