#!/usr/bin/env python3
"""Talon PTY 会话验收（路线图 ⑧a）。

自起一套临时实例（随机端口 + 临时 data-dir），跑完清理；
全程不碰生产 18790、不写 C:\Programs\talon。

用法：python verify-pty.py --exe <talon.exe>
"""
from __future__ import annotations

import argparse
import base64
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
    RESULTS.append((name, ok, detail))
    print(("PASS  " if ok else "FAIL  ") + name + ("  :: " + detail if detail else ""))


def free_port() -> int:
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    port = s.getsockname()[1]
    s.close()
    return port


def api(base, token, method, path, body=None, timeout=30):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(
        base + path, data=data, method=method,
        headers={"Authorization": "Bearer " + token, "Content-Type": "application/json"},
    )
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return r.status, json.loads(r.read().decode() or "{}")
    except urllib.error.HTTPError as e:
        raw = e.read().decode()
        try:
            return e.code, json.loads(raw or "{}")
        except json.JSONDecodeError:
            return e.code, {"raw": raw}


def wait_health(base, timeout=20.0) -> bool:
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            with urllib.request.urlopen(base + "/health", timeout=1) as r:
                if json.loads(r.read().decode()).get("ok"):
                    return True
        except Exception:
            pass
        time.sleep(0.2)
    return False


def read_token(data_dir: str) -> str:
    with open(os.path.join(data_dir, "config.toml"), "rb") as f:
        raw = f.read().decode("utf-8", "replace")
    m = re.search(r'node_token\s*=\s*"([^"]+)"', raw)
    if not m:
        raise RuntimeError("config.toml 里没有 node_token")
    return m.group(1)


def log_text(base, token, exec_id, offset=0):
    status, body = api(base, token, "GET", f"/exec/{exec_id}/log?offset={offset}")
    if status != 200:
        return status, body, "", None
    chunks = body.get("chunks") or []
    text = b"".join(base64.b64decode(c.get("data", "")) for c in chunks).decode("utf-8", "replace")
    seq = max([c.get("seq", 0) for c in chunks], default=offset)
    return status, body, text, seq


def wait_for(fn, timeout=20.0, interval=0.3):
    deadline = time.time() + timeout
    last = None
    while time.time() < deadline:
        last = fn()
        if last:
            return last
        time.sleep(interval)
    return None


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--exe", required=True)
    ap.add_argument("--keep", action="store_true", help="保留临时目录用于排查")
    args = ap.parse_args()
    exe = os.path.abspath(args.exe)
    if not os.path.isfile(exe):
        print("找不到 exe: " + exe)
        return 2

    root = tempfile.mkdtemp(prefix=".verify-pty-", dir=os.path.dirname(exe))
    hub_dir = os.path.join(root, "hub")
    node_dir = os.path.join(root, "node")
    os.makedirs(hub_dir, exist_ok=True)
    os.makedirs(node_dir, exist_ok=True)
    port = free_port()
    base = f"http://127.0.0.1:{port}"
    procs = []
    token = ""
    print(f"[env] root={root} port={port}")

    try:
        hub = subprocess.Popen([exe, "hub", "--port", str(port), "--data-dir", hub_dir],
                               stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                               stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)
        procs.append(hub)
        if not wait_health(base):
            report("hub 启动", False, "/health 未就绪")
            return 1
        report("hub 启动", True, base)
        token = read_token(hub_dir)

        node = subprocess.Popen([exe, "node", "--hub", f"ws://127.0.0.1:{port}/hub",
                                 "--token", token, "--data-dir", node_dir, "--name", "pty-verify",
                                 "--allow-local-hub"],
                                stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)
        procs.append(node)

        def node_rec():
            _, nodes = api(base, token, "GET", "/nodes")
            for n in nodes if isinstance(nodes, list) else []:
                if n.get("name") == "pty-verify":
                    return n
            return None

        n = wait_for(node_rec, 15)
        if not n:
            report("node 连上", False)
            return 1
        if n.get("status") == "pending":
            api(base, token, "POST", f"/nodes/{n['id']}/approve", {})
            n = wait_for(lambda: (node_rec() or {}).get("status") == "approved" and node_rec(), 10)
        report("node 连上并批准", bool(n and n.get("online")), f"id={n and n.get('id')}")
        if not n:
            return 1

        # 1. 起 PTY 会话
        status, body = api(base, token, "POST", "/exec/start", {
            "host": n["id"], "action": "shell.exec",
            "params": {"command": "powershell -NoProfile", "pty": True},
            "session": "verify", "timeout_ms": 0,
        })
        exec_id = body.get("exec_id") if isinstance(body, dict) else None
        report("POST /exec/start (pty)", status == 200 and bool(exec_id), f"{status} {exec_id}")
        if not exec_id:
            return 1

        # 2. 等到出现提示符
        seen = wait_for(lambda: (lambda t: t if ("PS " in t or ">" in t) else None)(log_text(base, token, exec_id)[2]), 20)
        report("PTY 启动 banner", bool(seen), (seen or "")[:80].replace("\n", " "))

        # 3. 送输入
        status, body = api(base, token, "POST", f"/exec/{exec_id}/input",
                           {"data": base64.b64encode(b"echo verify-pty-ok\r\n").decode()})
        report("POST /exec/{id}/input", status == 200 and body.get("ok"), str(status))

        echoed = wait_for(lambda: (lambda t: t if "verify-pty-ok" in t else None)(log_text(base, token, exec_id)[2]), 20)
        report("输入被 PTY 接收并回显", bool(echoed), (echoed or "")[-120:].replace("\r\n", " | "))

        # 4. 退出
        api(base, token, "POST", f"/exec/{exec_id}/input", {"data": base64.b64encode(b"exit\r\n").decode()})
        exited = wait_for(lambda: (lambda s: s if s[1].get("exited") else None)(log_text(base, token, exec_id)), 20)
        code = (exited[1].get("code") if exited else None)
        report("exit 后 exited=true / code=0", bool(exited) and code == 0, f"code={code}")

        # 5. 退出后再写 → 409
        status, body = api(base, token, "POST", f"/exec/{exec_id}/input", {"data": base64.b64encode(b"x").decode()})
        report("已退出会话写输入 → 409", status == 409, f"{status} {(body.get('error') or {}).get('code')}")

        # 6. 非 pty 会话写输入 → 409 NOT_PTY
        status, body = api(base, token, "POST", "/exec/start", {
            "host": n["id"], "action": "shell.exec",
            "params": {"command": "echo plain"}, "session": "verify", "timeout_ms": 15000,
        })
        plain_id = body.get("exec_id")
        status2, body2 = api(base, token, "POST", f"/exec/{plain_id}/input",
                             {"data": base64.b64encode(b"x").decode()})
        report("非 pty 会话写输入 → 409 NOT_PTY", status2 == 409 and (body2.get("error") or {}).get("code") == "NOT_PTY",
               f"{status2} {(body2.get('error') or {}).get('code')}")

        # 7. 未知 id → 404
        status3, body3 = api(base, token, "GET", "/exec/e_missing/log")
        report("未知 exec → 404", status3 == 404, f"{status3}")

        # 8. host=local 的 PTY（hub 内置节点，走进程内路径，不经 WS）
        status, body = api(base, token, "POST", "/exec/start", {
            "host": "local", "action": "shell.exec",
            "params": {"command": "powershell -NoProfile", "pty": True},
            "session": "verify", "timeout_ms": 0,
        })
        local_id = body.get("exec_id") if isinstance(body, dict) else None
        report("local 节点 /exec/start (pty)", status == 200 and bool(local_id), f"{status} {local_id}")
        if local_id:
            wait_for(lambda: (lambda t: t if ("PS " in t or ">" in t) else None)(log_text(base, token, local_id)[2]), 20)
            api(base, token, "POST", f"/exec/{local_id}/input",
                {"data": base64.b64encode(b"echo local-pty-ok\r\n").decode()})
            hit = wait_for(lambda: (lambda t: t if "local-pty-ok" in t else None)(log_text(base, token, local_id)[2]), 20)
            report("local PTY 输入回显", bool(hit), (hit or "")[-100:].replace("\r\n", " | "))
            api(base, token, "POST", f"/exec/{local_id}/input", {"data": base64.b64encode(b"exit\r\n").decode()})
            wait_for(lambda: (lambda s: s if s[1].get("exited") else None)(log_text(base, token, local_id)), 15)

        # 9. PTY 会话的 signal 终止
        status, body = api(base, token, "POST", "/exec/start", {
            "host": n["id"], "action": "shell.exec",
            "params": {"command": "powershell -NoProfile", "pty": True},
            "session": "verify", "timeout_ms": 0,
        })
        sig_id = body.get("exec_id") if isinstance(body, dict) else None
        if sig_id:
            wait_for(lambda: (lambda t: t if ("PS " in t or ">" in t) else None)(log_text(base, token, sig_id)[2]), 15)
            status, body = api(base, token, "POST", f"/exec/{sig_id}/signal", {"signal": "TERM"})
            killed = wait_for(lambda: (lambda s: s if s[1].get("exited") else None)(log_text(base, token, sig_id)), 15)
            report("PTY 会话 signal TERM 可终止", status == 200 and bool(killed),
                   f"signal={status} exited={bool(killed)} code={(killed[1].get('code') if killed else None)}")
        else:
            report("PTY 会话 signal TERM 可终止", False, "会话没起来")

    finally:
        for p in reversed(procs):
            try:
                subprocess.run(["taskkill", "/F", "/T", "/PID", str(p.pid)],
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=15)
            except Exception:
                pass
        time.sleep(0.5)
        if args.keep:
            print("[cleanup] 保留目录 " + root)
        else:
            shutil.rmtree(root, ignore_errors=True)
            print("[cleanup] 已删除 " + root + "  存在=" + str(os.path.exists(root)))
        try:
            s = socket.socket()
            s.bind(("127.0.0.1", port))
            s.close()
            print("[cleanup] 端口已释放")
        except OSError:
            print("[cleanup] 警告：端口仍被占用")

    failed = [r for r in RESULTS if not r[1]]
    print("\n结果：%d/%d 通过" % (len(RESULTS) - len(failed), len(RESULTS)))
    print("ALL PASS" if not failed else "FAILED: " + ", ".join(r[0] for r in failed))
    return 0 if not failed else 1


if __name__ == "__main__":
    sys.exit(main())
