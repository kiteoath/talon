#!/usr/bin/env python3
"""Talon 节点身份持久化 + hub/node 同机互斥 验收（PROTOCOL.md §12）。

自起临时 hub 与 node（随机端口、临时 data-dir），跑完清理。
不碰生产 18790、不写 C:\\Programs\\talon。

用法：python verify-nodeid.py --exe C:/Projects/talon/talon.exe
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


def report(name, ok, detail="", skip=False):
    RESULTS.append((name, bool(ok), skip))
    tag = "SKIP  " if skip else ("PASS  " if ok else "FAIL  ")
    print(tag + name + ("  :: " + str(detail)[:220] if detail else ""))


def clean_env():
    env = dict(os.environ)
    sys32 = os.path.join(os.environ.get("SystemRoot", r"C:\Windows"), "System32")
    parts = [x for x in env.get("PATH", "").split(os.pathsep)
             if x and os.path.normcase(x) != os.path.normcase(sys32)]
    env["PATH"] = os.pathsep.join([sys32] + parts)
    return env


def free_port() -> int:
    s = socket.socket(); s.bind(("127.0.0.1", 0)); port = s.getsockname()[1]; s.close(); return port


def api(base, token, method, path, body=None, timeout=20):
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
        try:
            v = fn()
        except Exception:
            v = None
        if v:
            return v
        time.sleep(interval)
    return None


def read_token(data_dir):
    with open(os.path.join(data_dir, "config.toml"), "rb") as f:
        raw = f.read().decode("utf-8", "replace")
    m = re.search(r'node_token\s*=\s*"([^"]+)"', raw)
    return m.group(1) if m else ""


def cfg_get_node_id(data_dir):
    path = os.path.join(data_dir, "config.toml")
    if not os.path.exists(path):
        return ""
    raw = open(path, encoding="utf-8", errors="replace").read()
    m = re.search(r'^node_id\s*=\s*"([^"]*)"', raw, re.M)
    return m.group(1) if m else ""


def cfg_set_node_id(data_dir, new_id):
    path = os.path.join(data_dir, "config.toml")
    os.makedirs(data_dir, exist_ok=True)
    text = open(path, encoding="utf-8", errors="replace").read() if os.path.exists(path) else ""
    if re.search(r'^node_id\s*=', text, re.M):
        text = re.sub(r'^node_id\s*=.*$', 'node_id = "%s"' % new_id, text, flags=re.M)
    else:
        text = text.rstrip("\n") + '\nnode_id = "%s"\n' % new_id
    with open(path, "w", encoding="utf-8", newline="\n") as f:
        f.write(text)


def cfg_get_token(data_dir):
    path = os.path.join(data_dir, "config.toml")
    raw = open(path, encoding="utf-8", errors="replace").read()
    m = re.search(r'^token\s*=\s*"([^"]*)"', raw, re.M)
    return m.group(1) if m else ""


def start_node(exe, base, hub_dir, node_dir, name, allow_local=True, extra=None):
    args = [exe, "node", "--hub", base.replace("http://", "ws://") + "/hub",
            "--token", read_token(hub_dir), "--data-dir", node_dir, "--name", name]
    if allow_local:
        args.append("--allow-local-hub")
    if extra:
        args.extend(extra)
    return subprocess.Popen(args, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                            stderr=subprocess.DEVNULL, env=clean_env(),
                            creationflags=CREATE_NO_WINDOW)


def kill(p):
    try:
        subprocess.run(["taskkill", "/F", "/T", "/PID", str(p.pid)],
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=15)
    except Exception:
        pass


def nodes_of(base, token, name=None, nid=None):
    _, lst = api(base, token, "GET", "/nodes")
    out = []
    for n in lst if isinstance(lst, list) else []:
        if name is not None and n.get("name") != name:
            continue
        if nid is not None and n.get("id") != nid:
            continue
        out.append(n)
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--exe", required=True)
    ap.add_argument("--legacy-exe", default="", help="旧版二进制路径，用来验「老节点升级迁移」")
    ap.add_argument("--keep", action="store_true")
    args = ap.parse_args()
    exe = os.path.abspath(args.exe)

    root = tempfile.mkdtemp(prefix=".verify-nodeid-", dir=os.path.dirname(os.path.abspath(__file__)))
    hub_dir = os.path.join(root, "hub")
    os.makedirs(hub_dir, exist_ok=True)
    port = free_port()
    base = f"http://127.0.0.1:{port}"
    procs = []
    print(f"[env] exe={exe}\n[env] root={root} port={port}")

    try:
        hub = subprocess.Popen([exe, "hub", "--port", str(port), "--data-dir", hub_dir],
                               stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                               stderr=subprocess.DEVNULL, env=clean_env(),
                               creationflags=CREATE_NO_WINDOW)
        procs.append(hub)
        if not wait_health(base):
            report("hub 启动", False, "健康检查超时")
            return 1
        token = read_token(hub_dir)
        migrated_new_id = None
        report("hub 启动并拿到令牌", bool(token), base)

        # ── 1. node 首次启动自动生成并持久化 node_id ─────────────
        nd1 = os.path.join(root, "node1")
        os.makedirs(nd1, exist_ok=True)
        n1 = start_node(exe, base, hub_dir, nd1, "id-test-node")
        procs.append(n1)
        got = wait_for(lambda: cfg_get_node_id(nd1), 20)
        ok_shape = bool(got and re.fullmatch(r"n_[0-9a-f]{12}", got))
        report("1 首次启动生成 node_id（n_ + 12 hex）并落盘", ok_shape, f"node_id={got}")

        # ── 2. hub 用的是 node_id，不是 name 派生 ───────────────
        rec = wait_for(lambda: nodes_of(base, token, name="id-test-node"), 20)
        hub_id = rec[0]["id"] if rec else None
        report("2 hub 记录的 id == config 里的 node_id", bool(hub_id and hub_id == got),
               f"hub_id={hub_id} cfg={got}")

        # ── 3. 批准并确认 ───────────────────────────────────────
        if hub_id:
            api(base, token, "POST", f"/nodes/{hub_id}/approve", {})
        st = wait_for(lambda: (nodes_of(base, token, nid=hub_id) or [{}])[0].get("status") == "approved", 15)
        report("3 批准后状态 approved", bool(st), f"status={st}")

        # ── 4. 老节点升级迁移（真实路径：旧二进制登记派生 id，新二进制带 node_id 接管）──
        if not hub_id:
            report("4 老节点升级后 hub 用新 id 且审批状态保留", False, "前置失败：hub 没记录 id")
            report("4b 旧派生 id 记录已删除（迁移而非复制）", False, "前置失败")
        elif not (args.legacy_exe and os.path.exists(args.legacy_exe)):
            report("4 老节点升级后 hub 用新 id 且审批状态保留", True,
                   "未提供 --legacy-exe，跳过", skip=True)
            report("4b 旧派生 id 记录已删除（迁移而非复制）", True, "同上跳过", skip=True)
        else:
            kill(n1)
            if n1 in procs:
                procs.remove(n1)
            time.sleep(0.8)
            nd_legacy = os.path.join(root, "node-legacy")
            os.makedirs(nd_legacy, exist_ok=True)
            # 旧二进制：不认识 --allow-local-hub，也不认识 node_id，走派生 id
            legacy = os.path.abspath(args.legacy_exe)
            p_old = subprocess.Popen(
                [legacy, "node", "--hub", base.replace("http://", "ws://") + "/hub",
                 "--token", read_token(hub_dir), "--data-dir", nd_legacy, "--name", "legacy-node"],
                stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL, env=clean_env(), creationflags=CREATE_NO_WINDOW)
            procs.append(p_old)
            rec_old = wait_for(lambda: nodes_of(base, token, name="legacy-node"), 25)
            old_id = (rec_old or [{}])[0].get("id")
            derived_ok = bool(old_id and old_id != cfg_get_node_id(nd_legacy))
            if old_id:
                api(base, token, "POST", f"/nodes/{old_id}/approve", {})
            approved = wait_for(
                lambda: (nodes_of(base, token, nid=old_id) or [{}])[0].get("status") == "approved", 15) if old_id else False
            kill(p_old)
            if p_old in procs:
                procs.remove(p_old)
            time.sleep(0.8)
            # 新二进制接管同一个 data-dir：应生成 node_id，并把旧派生记录迁移过去
            p_new = start_node(exe, base, hub_dir, nd_legacy, "legacy-node")
            procs.append(p_new)
            new_cfg_id = wait_for(lambda: cfg_get_node_id(nd_legacy), 20)
            rec2 = wait_for(lambda: nodes_of(base, token, nid=new_cfg_id), 25) if new_cfg_id else None
            migrated = bool(
                derived_ok and approved and new_cfg_id and new_cfg_id != old_id
                and rec2 and rec2[0].get("status") == "approved" and rec2[0].get("online"))
            migrated_new_id = new_cfg_id
            report("4 老节点升级后 hub 用新 id 且审批状态保留", migrated,
                   f"old_id={old_id} new_id={new_cfg_id} status={(rec2 or [{}])[0].get('status')}")
            old_gone = not nodes_of(base, token, nid=old_id) if old_id else False
            report("4b 旧派生 id 记录已删除（迁移而非复制）", old_gone,
                   f"old_id={old_id} still_present={not old_gone}")

        # ── 5. 同名不同机：两个不同 node_id → 两条独立记录 ───────
        # config 只能在 node 停止时改：运行中的 node 会把自己的配置写回去
        nd2 = os.path.join(root, "node2")
        os.makedirs(nd2, exist_ok=True)
        n2 = start_node(exe, base, hub_dir, nd2, "id-test-node")
        procs.append(n2)
        wait_for(lambda: cfg_get_node_id(nd2), 20)
        kill(n2)
        if n2 in procs:
            procs.remove(n2)
        time.sleep(0.8)
        cfg_set_node_id(nd2, "n_ffffffffffff")
        n2b = start_node(exe, base, hub_dir, nd2, "id-test-node")
        procs.append(n2b)
        two = wait_for(
            lambda: (lambda l: l if len(l) >= 2 else None)(nodes_of(base, token, name="id-test-node")),
            25)
        ids = sorted(x["id"] for x in (two or []))
        report("5 同名不同 node_id → 两条独立记录", bool(two and len(two) >= 2), f"ids={ids}")

        # ── 6. 配对令牌在迁移后仍然有效 ─────────────────────────
        nd3 = os.path.join(root, "node3")
        os.makedirs(nd3, exist_ok=True)
        _, pc = api(base, token, "POST", "/pair/code", {})
        # hub 返回 {"code":"XXXX-XXXX","expires_at":...}；code 本身就是字符串
        code = (pc or {}).get("code") if isinstance(pc, dict) else None
        token_ok = False
        tok3 = ""
        if code:
            p3 = subprocess.Popen([exe, "node", "--hub", base.replace("http://", "ws://") + "/hub",
                                   "--pair", code, "--data-dir", nd3, "--name", "pair-node",
                                   "--allow-local-hub"],
                                  stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                  stderr=subprocess.DEVNULL, env=clean_env(),
                                  creationflags=CREATE_NO_WINDOW)
            procs.append(p3)
            tok3 = wait_for(lambda: (lambda t: t if t.startswith("tln_p_") else None)(cfg_get_token(nd3)), 25) or ""
            kill(p3)
            if p3 in procs:
                procs.remove(p3)
            time.sleep(0.6)
            if tok3:
                old3 = cfg_get_node_id(nd3)
                cfg_set_node_id(nd3, "n_aaaabbbbcccc")
                p3b = subprocess.Popen([exe, "node", "--hub", base.replace("http://", "ws://") + "/hub",
                                        "--token", tok3, "--data-dir", nd3, "--name", "pair-node",
                                        "--allow-local-hub"],
                                       stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                       stderr=subprocess.DEVNULL, env=clean_env(),
                                       creationflags=CREATE_NO_WINDOW)
                procs.append(p3b)
                token_ok = bool(wait_for(
                    lambda: (nodes_of(base, token, nid="n_aaaabbbbcccc") or [{}])[0].get("online"), 25))
                report("6 配对令牌在 node_id 迁移后仍有效",
                       token_ok, f"old_id={old3} new_id=n_aaaabbbbcccc online={token_ok}")
            else:
                report("6 配对令牌在 node_id 迁移后仍有效", False, "没拿到 tln_p_ 令牌")
        else:
            report("6 配对令牌在 node_id 迁移后仍有效", False, f"配对码生成失败: {pc}")

        # ── 7. hub 重启后 id 持久 ───────────────────────────────
        kill(hub); procs.remove(hub); time.sleep(0.8)
        hub2 = subprocess.Popen([exe, "hub", "--port", str(port), "--data-dir", hub_dir],
                                stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                stderr=subprocess.DEVNULL, env=clean_env(),
                                creationflags=CREATE_NO_WINDOW)
        procs.append(hub2)
        ok_up = wait_health(base)
        expect7 = migrated_new_id or hub_id
        rec7 = nodes_of(base, token, nid=expect7) if (ok_up and expect7) else []
        report("7 hub 重启后新 id 仍是持久记录", bool(rec7),
               f"hub_up={ok_up} expect={expect7} found={bool(rec7)}")

        # ── 8. 同机互斥：不带 --allow-local-hub 拒绝启动 ─────────
        nd4 = os.path.join(root, "node4")
        os.makedirs(nd4, exist_ok=True)
        p4 = subprocess.run([exe, "node", "--hub", base.replace("http://", "ws://") + "/hub",
                             "--token", token, "--data-dir", nd4, "--name", "loopback-should-fail"],
                            capture_output=True, text=True, encoding="utf-8", errors="replace",
                            timeout=20, env=clean_env(), creationflags=CREATE_NO_WINDOW)
        blob = (p4.stderr or "") + (p4.stdout or "")
        report("8 回环 hub 无 --allow-local-hub 时拒绝启动",
               p4.returncode == 2 and "allow-local-hub" in blob,
               f"exit={p4.returncode} out={blob.strip()[:140]}")

        # ── 9. 带 --allow-local-hub 能正常连 ────────────────────
        n4 = start_node(exe, base, hub_dir, nd4, "loopback-allowed", allow_local=True)
        procs.append(n4)
        ok9 = wait_for(lambda: (nodes_of(base, token, name="loopback-allowed") or [{}])[0].get("online"), 25)
        report("9 带 --allow-local-hub 能正常连上", bool(ok9), f"online={bool(ok9)}")

    finally:
        for p in reversed(procs):
            kill(p)
        time.sleep(0.8)
        if not args.keep:
            shutil.rmtree(root, ignore_errors=True)
            print("[cleanup] 已删除 " + root + " 存在=" + str(os.path.exists(root)))
        else:
            print("[cleanup] --keep，保留 " + root)
        try:
            s = socket.socket(); s.bind(("127.0.0.1", port)); s.close()
            print("[cleanup] 端口已释放")
        except OSError:
            print("[cleanup] 警告：端口仍占用")

    fails = [n for n, v, sk in RESULTS if not v and not sk]
    skips = [n for n, v, sk in RESULTS if sk]
    ok = sum(1 for _, v, sk in RESULTS if v and not sk)
    total = len(RESULTS) - len(skips)
    print(f"\n结果：{ok}/{total} 通过" + (f"（{len(skips)} 项跳过）" if skips else ""))
    print("ALL PASS" if not fails else "FAILED: " + ", ".join(fails))
    return 0 if not fails else 1


if __name__ == "__main__":
    sys.exit(main())
