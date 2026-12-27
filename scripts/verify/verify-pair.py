#!/usr/bin/env python3
"""Talon 配对码验收（二期 ①）。

自起临时 hub/node（随机端口、临时目录），跑完清理。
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


def free_port():
    s = socket.socket(); s.bind(("127.0.0.1", 0)); p = s.getsockname()[1]; s.close(); return p


def api(base, token, method, path, body=None, timeout=20):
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
    except Exception as e:
        return 0, {"error": str(e)}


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
    m = re.search(r'token\s*=\s*"([^"]+)"', raw)
    return m.group(1) if m else ""


def start_hub(exe, data_dir, port):
    p = subprocess.Popen([exe, "hub", "--port", str(port), "--data-dir", data_dir],
                         stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                         stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)
    return p


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--exe", required=True)
    args = ap.parse_args()
    exe = os.path.abspath(args.exe)

    root = tempfile.mkdtemp(prefix=".verify-pair-", dir=os.path.dirname(exe))
    hub_dir = os.path.join(root, "hub")
    node1_dir = os.path.join(root, "node-pair")
    node2_dir = os.path.join(root, "node-shared")
    node3_dir = os.path.join(root, "node-reconnect")
    for d in (hub_dir, node1_dir, node2_dir, node3_dir):
        os.makedirs(d, exist_ok=True)
    port = free_port()
    base = f"http://127.0.0.1:{port}"
    procs = []
    print(f"[env] root={root} port={port}")

    try:
        hub = start_hub(exe, hub_dir, port)
        procs.append(hub)
        if not wait_health(base):
            report("hub 启动", False)
            return 1
        shared = read_token(hub_dir)
        report("hub 启动并拿到共享 token", bool(shared), shared[:12] + "…")

        # 1. 生成配对码
        st, body = api(base, shared, "POST", "/pair/code", {"name": "verify-node"})
        code = body.get("code")
        exp = body.get("expires_at")
        report("POST /pair/code", st == 200 and bool(code), f"{code} exp={exp}")
        ttl = (exp or 0) - int(time.time())
        report("配对码 TTL 约 10 分钟", 540 <= ttl <= 620, f"{ttl}s")

        # 2. 用配对码起 node
        n1 = subprocess.Popen([exe, "node", "--hub", f"ws://127.0.0.1:{port}/hub",
                               "--pair", code, "--data-dir", node1_dir, "--name", "pair-node",
                               "--allow-local-hub"],
                              stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                              stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)
        procs.append(n1)

        def node_rec(name):
            _, nodes = api(base, shared, "GET", "/nodes")
            for n in nodes if isinstance(nodes, list) else []:
                if n.get("name") == name:
                    return n
            return None

        rec = wait_for(lambda: (lambda r: r if r and r.get("online") else None)(node_rec("pair-node")), 15)
        report("配对码连接成功且自动批准", bool(rec) and rec.get("status") == "approved",
               rec and f"{rec.get('id')} {rec.get('status')}")

        # 3. node 侧落到 config.toml 的专属 token
        tok = read_token(node1_dir)
        report("node 保存专属 token", tok.startswith("tln_p_"), tok[:10] + "…")
        report("专属 token 长度 49", len(tok) == 49, len(tok))

        # 4. hub.json 不得含明文 token
        try:
            raw = open(os.path.join(hub_dir, "data", "hub.json"), "rb").read().decode("utf-8", "replace")
        except OSError:
            raw = ""
        report("hub.json 不存明文 token", tok not in raw, "明文不在文件里" if tok not in raw else "发现明文！")

        # 5. 同一个码再用一次 → 失败
        n2 = subprocess.Popen([exe, "node", "--hub", f"ws://127.0.0.1:{port}/hub",
                               "--pair", code, "--data-dir", node2_dir, "--name", "reuse-node",
                               "--allow-local-hub"],
                              stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                              stderr=subprocess.PIPE, creationflags=CREATE_NO_WINDOW)
        procs.append(n2)
        time.sleep(4)
        alive = n2.poll() is None
        report("同一个码第二次被拒", not alive, f"node 仍活={alive}")
        if alive:
            n2.kill()

        # 6. 重启 hub，专属 token 仍能连
        hub.terminate()
        try:
            hub.wait(timeout=10)
        except subprocess.TimeoutExpired:
            hub.kill()
        time.sleep(1)
        hub2 = start_hub(exe, hub_dir, port)
        procs.append(hub2)
        report("hub 重启", wait_health(base), base)

        n3 = subprocess.Popen([exe, "node", "--hub", f"ws://127.0.0.1:{port}/hub",
                               "--data-dir", node1_dir, "--name", "pair-node",
                               "--allow-local-hub"],
                              stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                              stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)
        procs.append(n3)
        back = wait_for(lambda: (lambda r: r if r and r.get("online") else None)(node_rec("pair-node")), 15)
        report("重启后专属 token 仍可连", bool(back), back and back.get("status"))

        # 7. 共享 token 仍可用
        n4 = subprocess.Popen([exe, "node", "--hub", f"ws://127.0.0.1:{port}/hub",
                               "--token", shared, "--data-dir", node3_dir, "--name", "shared-node",
                               "--allow-local-hub"],
                              stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                              stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)
        procs.append(n4)
        srec = wait_for(lambda: (lambda r: r if r and r.get("online") else None)(node_rec("shared-node")), 15)
        report("共享 token 仍可连", bool(srec), srec and srec.get("status"))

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
