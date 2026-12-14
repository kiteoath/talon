#!/usr/bin/env python3
"""Talon CLI 执行入口验收 —— `talon exec` 六条。

任何能跑 shell 的 agent 都能用它操作远端，不需要 MCP 客户端。
自起临时 hub（随机端口、临时 data-dir），跑完清理。

用法：python verify-exec-cli.py --exe C:/Projects/talon/talon.exe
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
import urllib.request

CREATE_NO_WINDOW = 0x08000000
RESULTS = []


def report(name, ok, detail=""):
    RESULTS.append((name, bool(ok)))
    print(("PASS  " if ok else "FAIL  ") + name + ("  :: " + str(detail)[:220] if detail else ""))


def clean_env():
    """System32 提到 PATH 最前：MSYS 的 hostname 会在沙箱里崩，别让被测程序背锅。"""
    env = dict(os.environ)
    sys32 = os.path.join(os.environ.get("SystemRoot", r"C:\Windows"), "System32")
    parts = [x for x in env.get("PATH", "").split(os.pathsep)
             if x and os.path.normcase(x) != os.path.normcase(sys32)]
    env["PATH"] = os.pathsep.join([sys32] + parts)
    return env


def free_port() -> int:
    s = socket.socket(); s.bind(("127.0.0.1", 0)); port = s.getsockname()[1]; s.close(); return port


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


def read_token(data_dir):
    with open(os.path.join(data_dir, "config.toml"), "rb") as f:
        raw = f.read().decode("utf-8", "replace")
    m = re.search(r'node_token\s*=\s*"([^"]+)"', raw)
    return m.group(1) if m else ""


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--exe", required=True)
    ap.add_argument("--keep", action="store_true")
    args = ap.parse_args()
    exe = os.path.abspath(args.exe)

    root = tempfile.mkdtemp(prefix=".verify-exec-", dir=os.path.dirname(os.path.abspath(__file__)))
    hub_dir = os.path.join(root, "hub")
    os.makedirs(hub_dir, exist_ok=True)
    port = free_port()
    base = f"http://127.0.0.1:{port}"
    procs = []
    print(f"[env] exe={exe}\n[env] root={root} port={port}")

    def run_cli(argv, stdin_text=None, timeout=90, hub_override=None):
        cmd = [exe, "exec", "--hub", hub_override or base, "--data-dir", hub_dir] + argv
        return subprocess.run(cmd, input=stdin_text, capture_output=True, text=True,
                              encoding="utf-8", errors="replace", timeout=timeout,
                              env=clean_env(), creationflags=CREATE_NO_WINDOW)

    try:
        hub = subprocess.Popen([exe, "hub", "--port", str(port), "--data-dir", hub_dir],
                               stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                               stderr=subprocess.DEVNULL, env=clean_env(),
                               creationflags=CREATE_NO_WINDOW)
        procs.append(hub)
        if not wait_health(base):
            report("hub 启动", False, "健康检查超时")
            return 1
        report("hub 启动并拿到令牌", bool(read_token(hub_dir)), base)

        hostname = socket.gethostname()

        # 1. 基本执行
        try:
            p = run_cli(["--command", "hostname"])
            out = (p.stdout or "").strip()
            report("1 exec --command hostname 输出真实主机名",
                   p.returncode == 0 and out.lower() == hostname.lower(),
                   f"exit={p.returncode} out={out[:60]} err={(p.stderr or '').strip()[:120]}")
        except Exception as e:
            report("1 exec --command hostname 输出真实主机名", False, e)

        # 2. 退出码透传
        try:
            p = run_cli(["--command", "exit 3"])
            report("2 退出码透传（远端 exit 3 → 进程退出 3）",
                   p.returncode == 3, f"exit={p.returncode} err={(p.stderr or '').strip()[:120]}")
        except Exception as e:
            report("2 退出码透传（远端 exit 3 → 进程退出 3）", False, e)

        # 3. --json
        try:
            p = run_cli(["--json", "--command", "hostname"])
            obj = json.loads(p.stdout or "{}")
            ok = (p.returncode == 0 and obj.get("exit_code") == 0
                  and isinstance(obj.get("exec_id"), str) and "duration_ms" in obj
                  and hostname.lower() in str(obj.get("output", "")).lower())
            report("3 --json 返回结构完整", ok, json.dumps(obj, ensure_ascii=False)[:200])
        except Exception as e:
            report("3 --json 返回结构完整", False, e)

        # 4. 不存在的节点
        try:
            p = run_cli(["--host", "n_does_not_exist", "--command", "echo hi"])
            blob = (p.stderr or "") + (p.stdout or "")
            report("4 不存在的节点 → 退出码 1 且提到 NODE_OFFLINE",
                   p.returncode == 1 and "NODE_OFFLINE" in blob,
                   f"exit={p.returncode} blob={blob.strip()[:160]}")
        except Exception as e:
            report("4 不存在的节点 → 退出码 1 且提到 NODE_OFFLINE", False, e)

        # 5. 命令从 stdin 读
        try:
            p = run_cli(["--command", "-"], stdin_text="hostname\n")
            out = (p.stdout or "").strip()
            report("5 --command - 从 stdin 读命令",
                   p.returncode == 0 and out.lower() == hostname.lower(),
                   f"exit={p.returncode} out={out[:60]}")
        except Exception as e:
            report("5 --command - 从 stdin 读命令", False, e)

        # 6. hub 不可达
        try:
            dead = f"http://127.0.0.1:{free_port()}"
            p = run_cli(["--command", "hostname"], hub_override=dead, timeout=40)
            blob = (p.stderr or "") + (p.stdout or "")
            # 必须是「命令存在、连不上 hub」的失败；usage 里也有 "hub" 字样，别被它骗了
            ok = (p.returncode == 1 and "unknown command" not in blob
                  and ("HUB_UNREACHABLE" in blob or "hub" in blob.lower()))
            report("6 hub 不可达 → 退出码 1 且说明原因", ok,
                   f"exit={p.returncode} blob={blob.strip()[:160]}")
        except Exception as e:
            report("6 hub 不可达 → 退出码 1 且说明原因", False, e)

    finally:
        for p in reversed(procs):
            try:
                subprocess.run(["taskkill", "/F", "/T", "/PID", str(p.pid)],
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=15)
            except Exception:
                pass
        time.sleep(0.6)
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

    ok = sum(1 for _, v in RESULTS if v)
    fails = [n for n, v in RESULTS if not v]
    print(f"\n结果：{ok}/{len(RESULTS)} 通过")
    print("ALL PASS" if not fails else "FAILED: " + ", ".join(fails))
    return 0 if not fails else 1


if __name__ == "__main__":
    sys.exit(main())
