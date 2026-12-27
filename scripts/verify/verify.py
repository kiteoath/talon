#!/usr/bin/env python3
"""Talon 阶段一验收脚本。

用法：
    python verify.py                  # 用默认的 ./talon.exe
    python verify.py --exe path\to\talon.exe

流程（全自动，自己起进程、自己清理）：
    1. hub 启动，/health 可用
    2. 未带 token 的 /nodes 返回 401
    3. node 连上（共享令牌模式）
    4. /nodes 里出现该节点且 online
    5. /invoke 执行 shell.exec，拿回真实输出
    6. /invoke/stream 收到 start / data / exit 三类事件
    7. 杀掉 node，hub 在 10s 内标记 offline
    8. 重启 node，恢复 online

任何一项失败即整体失败，退出码非 0。
这个脚本由项目负责人维护，实现方不得修改。
"""
from __future__ import annotations

import argparse
import json
import os
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

HUB_TOKEN = "test-hub-token-0123456789"
NODE_TOKEN = "test-node-token-0123456789"
FAIL_THRESHOLD = 3          # 与 hub 的 --fail-threshold 3 对应
LOCKOUT_S = 15              # 与 hub 的 --lockout 15s 对应；太短会让「被封」那条假失败
                            # （3 次失败触发封禁后，第 3 次尝试 + 正确令牌连接耗时可能已过 6 秒）
RESULTS: list[tuple[str, bool, str]] = []


# ---------------------------------------------------------------- helpers
def ok(name: str, detail: str = "") -> None:
    RESULTS.append((name, True, detail))
    print(f"  PASS  {name}" + (f"   {detail}" if detail else ""))


def fail(name: str, detail: str = "") -> None:
    RESULTS.append((name, False, detail))
    print(f"  FAIL  {name}   {detail}")


def free_port() -> int:
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    p = s.getsockname()[1]
    s.close()
    return p


def call(method: str, url: str, body=None, token: str | None = None,
         timeout: float = 20.0, raw: bool = False):
    data = None
    headers = {}
    if body is not None:
        data = json.dumps(body).encode()
        headers["Content-Type"] = "application/json"
    if token:
        headers["Authorization"] = f"Bearer {token}"
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            payload = r.read().decode("utf-8", "replace")
            if raw:
                return r.status, payload
            return r.status, (json.loads(payload) if payload else None)
    except urllib.error.HTTPError as e:
        payload = e.read().decode("utf-8", "replace")
        try:
            parsed = json.loads(payload)
        except Exception:
            parsed = payload
        return e.code, parsed
    except Exception as e:  # connection refused 等
        return -1, str(e)


def wait_until(fn, timeout: float, interval: float = 0.25):
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            v = fn()
            if v:
                return v
        except Exception:
            pass
        time.sleep(interval)
    return None


def sse_events(url: str, body: dict, token: str, timeout: float = 20.0):
    """读 SSE，返回 (event, data) 列表。"""
    req = urllib.request.Request(
        url, data=json.dumps(body).encode(),
        headers={"Content-Type": "application/json",
                 "Authorization": f"Bearer {token}",
                 "Accept": "text/event-stream"},
        method="POST")
    events = []
    with urllib.request.urlopen(req, timeout=timeout) as r:
        ev, buf = None, []
        for raw in r:
            line = raw.decode("utf-8", "replace").rstrip("\r\n")
            if line.startswith("event:"):
                ev = line[6:].strip()
            elif line.startswith("data:"):
                buf.append(line[5:].strip())
            elif line == "" and ev is not None:
                try:
                    payload = json.loads("\n".join(buf)) if buf else {}
                except Exception:
                    payload = {"_raw": "\n".join(buf)}
                events.append((ev, payload))
                ev, buf = None, []
                if ev is None and any(e[0] == "exit" for e in events):
                    break
    return events


def spawn_node(exe, port, token, data_dir, name):
    return subprocess.Popen(
        [exe, "node", "--hub", f"ws://127.0.0.1:{port}/hub",
         "--token", token, "--data-dir", data_dir, "--name", name, "--allow-local-hub"],
        stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
        creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))


def node_exits_fast(exe, port, token, data_dir, name, timeout=10.0):
    """起一个 node，看它是否在 timeout 内自己退出。返回 (exited, rc, output)。"""
    p = spawn_node(exe, port, token, data_dir, name)
    try:
        rc = p.wait(timeout=timeout)
        out = p.stdout.read() if p.stdout else ""
        return True, rc, out
    except subprocess.TimeoutExpired:
        p.kill()
        try:
            p.wait(timeout=3)
        except Exception:
            pass
        return False, None, ""


def kill_quietly(p):
    if p and p.poll() is None:
        p.terminate()
        try:
            p.wait(timeout=6)
        except subprocess.TimeoutExpired:
            p.kill()


def read_node_token(config_path: str):
    """从 hub 写的 config.toml 里读出它生成的节点令牌。"""
    try:
        import tomllib
        with open(config_path, "rb") as f:
            data = tomllib.load(f)
        tok = data.get("node_token")
        return tok if isinstance(tok, str) and tok else None
    except Exception:
        return None


# ---------------------------------------------------------------- main
def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--exe", default="talon.exe")
    args = ap.parse_args()

    exe = os.path.abspath(args.exe)
    if not os.path.isfile(exe):
        print(f"找不到 {exe}\n先执行：go build -o talon.exe ./cmd/talon")
        return 2

    port = free_port()
    base = f"http://127.0.0.1:{port}"
    exe_dir = os.path.dirname(os.path.abspath(args.exe))
    root = tempfile.mkdtemp(prefix=".verify-", dir=exe_dir)
    hub_dir = os.path.join(root, "hub")
    node_dir = os.path.join(root, "node")
    bad_dir = os.path.join(root, "bad")
    os.makedirs(hub_dir, exist_ok=True)
    os.makedirs(node_dir, exist_ok=True)
    os.makedirs(bad_dir, exist_ok=True)

    hub = node = None
    try:
        # ---------------------------------------------------------- 1 hub
        print("\n[1] 启动 hub")
        hub = subprocess.Popen(
            [exe, "hub", "--port", str(port), "--data-dir", hub_dir,
             "--hub-token", HUB_TOKEN,
             "--fail-threshold", str(FAIL_THRESHOLD),
             "--fail-window", "60s",
             "--lockout", f"{LOCKOUT_S}s"],
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
            creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))

        health = wait_until(
            lambda: (lambda s, b: (s, b) if s == 200 and isinstance(b, dict) and b.get("ok") else None)(
                *call("GET", f"{base}/health", timeout=2)),
            timeout=15)
        if not health:
            out = hub.stdout.read() if hub.stdout else ""
            fail("hub /health", out[-400:])
            return 1
        ok("hub /health", json.dumps(health[1], ensure_ascii=False))

        # hub 首次启动会自己生成节点令牌并写进 config.toml，脚本从那里取
        cfg_path = os.path.join(hub_dir, "config.toml")
        node_token = wait_until(lambda: read_node_token(cfg_path), timeout=10)
        if not node_token:
            fail("读到 hub 生成的节点令牌", f"{cfg_path} 里没有 node_token")
            return 1
        if node_token.startswith("tln_") and len(node_token) >= 40:
            ok("hub 生成了节点令牌", f"{node_token[:10]}… ({len(node_token)} 字符)")
        else:
            fail("hub 生成了节点令牌", f"格式不对：{node_token[:20]!r}")

        # ---------------------------------------------------------- 2 鉴权
        print("\n[2] 鉴权")
        s, _ = call("GET", f"{base}/nodes")           # 不带 token
        if s in (401, 403):
            ok("未带 token 被拒", f"HTTP {s}")
        else:
            fail("未带 token 被拒", f"期望 401/403，实际 {s}")

        s, nodes = call("GET", f"{base}/nodes", token=HUB_TOKEN)
        if s == 200 and isinstance(nodes, list):
            ok("带 token 可读 /nodes", f"{len(nodes)} 个节点")
        else:
            fail("带 token 可读 /nodes", f"HTTP {s} {nodes}")

        # ---------------------------------------------------------- 安全：错误令牌
        print("\n[3] 安全 · 错误令牌被拒")
        exited, rc, out = node_exits_fast(exe, port, "tln_wrong_token_xxx", bad_dir, "bad-node")
        if exited and rc != 0:
            ok("错误令牌的 node 立即退出", f"rc={rc}")
        else:
            fail("错误令牌的 node 立即退出", f"exited={exited} rc={rc} out={out[-160:]!r}")

        s, nodes = call("GET", f"{base}/nodes", token=HUB_TOKEN)
        names = [x.get("name") for x in (nodes or [])]
        if "bad-node" not in names:
            ok("错误令牌的节点不进列表")
        else:
            fail("错误令牌的节点不进列表", f"{names}")

        # ---------------------------------------------------------- 3 node 连接
        print("\n[4] 启动 node 并连线")
        node = subprocess.Popen(
            [exe, "node", "--hub", f"ws://127.0.0.1:{port}/hub",
             "--token", node_token, "--data-dir", node_dir,
             "--name", "verify-node", "--allow-local-hub"],
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
            creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))

        def find_node():
            s, ns = call("GET", f"{base}/nodes", token=HUB_TOKEN)
            if s != 200 or not isinstance(ns, list):
                return None
            for n in ns:
                if n.get("name") == "verify-node" or n.get("id") == "local":
                    if n.get("name") == "verify-node":
                        return n
            return None

        n = wait_until(find_node, timeout=20)
        if not n:
            out = node.stdout.read() if node.stdout else ""
            fail("node 连上 hub", out[-400:])
            return 1
        ok("node 连上 hub", f"id={n.get('id')} status={n.get('status')}")

        if n.get("status") == "pending":
            s, b = call("POST", f"{base}/nodes/{n['id']}/approve", token=HUB_TOKEN)
            if s == 200:
                ok("自动批准连接", f"HTTP {s}")
            else:
                fail("自动批准连接", f"HTTP {s} {b}")

        online = wait_until(
            lambda: (lambda s, ns: any(x.get("id") == n["id"] and x.get("online")
                                       for x in ns) if s == 200 else False)(
                *call("GET", f"{base}/nodes", token=HUB_TOKEN)),
            timeout=15)
        if online:
            ok("节点状态 online")
        else:
            fail("节点状态 online")

        # ---------------------------------------------------------- 5 同步调用
        print("\n[5] 同步执行 shell.exec")
        cmd = "echo TALON_OK"
        s, r = call("POST", f"{base}/invoke", {
            "host": n["id"], "action": "shell.exec",
            "params": {"command": cmd, "timeout_ms": 15000},
            "session": "verify", "timeout_ms": 20000,
        }, token=HUB_TOKEN, timeout=30)
        if s == 200 and isinstance(r, dict) and r.get("ok") is not False:
            out = (r.get("output") or "")
            if "TALON_OK" in out:
                ok("shell.exec 返回真实输出", f"{len(out)} bytes")
            else:
                fail("shell.exec 返回真实输出", f"输出里没有 TALON_OK：{out[:160]!r}")
        else:
            fail("shell.exec 调用", f"HTTP {s} {str(r)[:200]}")

        # ---------------------------------------------------------- 6 流式
        print("\n[6] 流式执行")
        try:
            events = sse_events(f"{base}/invoke/stream", {
                "host": n["id"], "action": "shell.exec",
                "params": {"command": "echo A; echo B; echo C", "timeout_ms": 15000},
                "session": "verify", "timeout_ms": 20000,
            }, token=HUB_TOKEN, timeout=30)
            kinds = [e[0] for e in events]
            if "start" in kinds and "data" in kinds and "exit" in kinds:
                blob = "".join(
                    e[1].get("chunk", "") if isinstance(e[1], dict) else "" for e in events if e[0] == "data")
                ok("流式事件齐全", f"{len(events)} 帧，data={kinds.count('data')}")
                if blob:
                    ok("流式有数据帧")
                else:
                    fail("流式有数据帧", "data 事件为空")
            else:
                fail("流式事件齐全", f"收到 {kinds}")
        except Exception as e:
            fail("流式执行", f"{type(e).__name__}: {e}")

        # ---------------------------------------------------------- 7 断开
        print("\n[7] 断开检测")
        node.terminate()
        try:
            node.wait(timeout=8)
        except subprocess.TimeoutExpired:
            node.kill()

        offline = wait_until(
            lambda: (lambda s, ns: any(x.get("id") == n["id"] and not x.get("online")
                                       for x in ns) if s == 200 else False)(
                *call("GET", f"{base}/nodes", token=HUB_TOKEN)),
            timeout=25)
        if offline:
            ok("hub 标记离线")
        else:
            fail("hub 标记离线", "25s 内未变 offline")

        s, r2 = call("POST", f"{base}/invoke", {
            "host": n["id"], "action": "shell.exec",
            "params": {"command": "echo X"}, "session": "verify", "timeout_ms": 3000,
        }, token=HUB_TOKEN, timeout=10)
        if isinstance(r2, dict) and r2.get("code") == "NODE_OFFLINE":
            ok("离线节点调用返回 NODE_OFFLINE")
        else:
            fail("离线节点调用返回 NODE_OFFLINE", f"{str(r2)[:160]}")

        # ---------------------------------------------------------- 8 重连
        print("\n[8] 重连")
        node = subprocess.Popen(
            [exe, "node", "--hub", f"ws://127.0.0.1:{port}/hub",
             "--token", node_token, "--data-dir", node_dir,
             "--name", "verify-node", "--allow-local-hub"],
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
            creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))
        back = wait_until(
            lambda: (lambda s, ns: any(x.get("id") == n["id"] and x.get("online")
                                       for x in ns) if s == 200 else False)(
                *call("GET", f"{base}/nodes", token=HUB_TOKEN)),
            timeout=25)
        if back:
            ok("重连后恢复 online")
        else:
            fail("重连后恢复 online")

        # ============================================================ 重置令牌
        print("\n[9] 安全 · 重置令牌")
        s, body = call("POST", f"{base}/admin/token/reset", {}, token=HUB_TOKEN)
        new_token = body.get("token") if isinstance(body, dict) else None
        if s == 200 and isinstance(new_token, str) and new_token.startswith("tln_"):
            ok("重置返回新令牌", f"{new_token[:12]}…")
        else:
            fail("重置返回新令牌", f"HTTP {s} {str(body)[:140]}")
            new_token = None

        if new_token:
            dropped = wait_until(
                lambda: (lambda s, ns: any(x.get("id") == n["id"] and not x.get("online")
                                           for x in ns) if s == 200 else False)(
                    *call("GET", f"{base}/nodes", token=HUB_TOKEN)), timeout=15)
            if dropped:
                ok("旧令牌的节点被断开")
            else:
                fail("旧令牌的节点被断开", "15s 内仍 online")

            kill_quietly(node)
            node = spawn_node(exe, port, new_token, node_dir, "verify-node")
            back2 = wait_until(
                lambda: (lambda s, ns: any(x.get("id") == n["id"] and x.get("online")
                                           for x in ns) if s == 200 else False)(
                    *call("GET", f"{base}/nodes", token=HUB_TOKEN)), timeout=25)
            if back2:
                ok("新令牌可连接")
            else:
                fail("新令牌可连接")

            exited, rc, out = node_exits_fast(exe, port, node_token, bad_dir, "old-token-node")
            if exited and rc != 0:
                ok("旧令牌已失效", f"rc={rc}")
            else:
                fail("旧令牌已失效", f"exited={exited} rc={rc}")
        else:
            kill_quietly(node)

        # ============================================================ 封禁
        print("\n[10] 安全 · 连续失败封禁")
        good = new_token or node_token
        kill_quietly(node)
        # 封禁按远端 IP 计，而这一套用例全在 127.0.0.1 上跑：前三项可能已经留下
        # 失败计数或尚未到期的封禁，不清干净会让本项假失败（正确令牌反而连上）。
        # 等一个完整 lockout 周期，保证从「无封禁」状态开始数。
        time.sleep(LOCKOUT_S + 2)
        for i in range(FAIL_THRESHOLD):
            node_exits_fast(exe, port, f"tln_bad_{i}_{int(time.time())}",
                            bad_dir, f"bad-{i}", timeout=8)
        exited, rc, out = node_exits_fast(exe, port, good, bad_dir, "banned-then-good", timeout=10)
        if exited and rc != 0:
            ok(f"连续 {FAIL_THRESHOLD} 次失败后，正确令牌也被封")
        else:
            fail(f"连续 {FAIL_THRESHOLD} 次失败后，正确令牌也被封",
                 f"exited={exited} rc={rc}")

        time.sleep(LOCKOUT_S + 2)
        node = spawn_node(exe, port, good, node_dir, "verify-node")
        recovered = wait_until(
            lambda: (lambda s, ns: any(x.get("name") == "verify-node" and x.get("online")
                                       for x in ns) if s == 200 else False)(
                *call("GET", f"{base}/nodes", token=HUB_TOKEN)), timeout=25)
        if recovered:
            ok("封禁到期后恢复连接")
        else:
            fail("封禁到期后恢复连接")

    finally:
        for p in (node, hub):
            if p and p.poll() is None:
                p.terminate()
                try:
                    p.wait(timeout=6)
                except subprocess.TimeoutExpired:
                    p.kill()
        shutil.rmtree(root, ignore_errors=True)

    # ------------------------------------------------------------ 汇总
    passed = sum(1 for _, good, _ in RESULTS if good)
    total = len(RESULTS)
    print("\n" + "=" * 52)
    print(f"结果：{passed}/{total} 通过")
    if passed != total:
        print("失败项：")
        for name, good, detail in RESULTS:
            if not good:
                print(f"  - {name}  {detail}")
        return 1
    print("ALL PASS")
    return 0


if __name__ == "__main__":
    sys.exit(main())