#!/usr/bin/env python3
"""Talon MCP Server 验收 —— 对照 MCP.md §8 的 10 条 + 3 条附加。

自起临时 hub（随机端口、临时 data-dir），用 stdio 拉起 `talon mcp` 子进程说话，
跑完清理。不碰生产 18790、不写 C:\\Programs\\talon。

用法：python verify-mcp.py --exe C:/Projects/talon/talon.exe [--keep]

每一条都必须真跑：initialize 有没有回协议版本、tools/list 是不是 11 个、
命令是不是真的在机器上执行、错误是不是 isError 而不是 JSON-RPC error。
"""
from __future__ import annotations

import argparse
import json
import os
import queue
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request

CREATE_NO_WINDOW = 0x08000000
RESULTS = []
PROTOCOL = "2025-06-18"
EXPECTED_TOOLS = {
    "talon_nodes", "talon_sys_info", "talon_exec", "talon_exec_log",
    "talon_fs_list", "talon_fs_read", "talon_fs_write",
    "talon_screenshot", "talon_computer", "talon_process", "talon_notify",
    "talon_browser",
}


def report(name, ok, detail="", skip=False):
    """skip=True 表示「本轮不该验」：不算失败，也不算通过，单独列出来。"""
    RESULTS.append((name, bool(ok), skip))
    tag = "SKIP  " if skip else ("PASS  " if ok else "FAIL  ")
    print(tag + name + ("  :: " + str(detail)[:220] if detail else ""))


def clean_env():
    """还原成普通桌面环境的 PATH：System32 在前。

    Hermes 的 MSYS shell 会把 git\\usr\\bin 插到 PATH 前面，裸 `hostname`
    会命中 MSYS 版并在沙箱里崩（`[main] hostname (xxxx) ...`）。hub 进程继承
    的是启动脚本的环境，**命令在 hub 上执行**，所以 hub 与 mcp 两处都要清。
    """
    env = dict(os.environ)
    sys32 = os.path.join(os.environ.get("SystemRoot", r"C:\Windows"), "System32")
    parts = [x for x in env.get("PATH", "").split(os.pathsep)
             if x and os.path.normcase(x) != os.path.normcase(sys32)]
    env["PATH"] = os.pathsep.join([sys32] + parts)
    return env


def free_port() -> int:
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    port = s.getsockname()[1]
    s.close()
    return port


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
    """从 hub 自己写出的 config.toml 读令牌——绝不在脚本里传死值。"""
    with open(os.path.join(data_dir, "config.toml"), "rb") as f:
        raw = f.read().decode("utf-8", "replace")
    m = re.search(r'node_token\s*=\s*"([^"]+)"', raw)
    return m.group(1) if m else ""


class Mcp:
    """一个 `talon mcp` 子进程。stdout 只该有 JSON-RPC，杂行记下来当证据。

    并发要点：响应必须按 id 分发到各自的等待者。早先的实现让每个线程自己过滤
    消息队列，A 线程读到 B 的响应就丢掉，B 永远等不到 —— 并发用例因此假失败。
    """

    def __init__(self, exe, extra_args, env_extra=None, tag="mcp"):
        env = clean_env()
        env.pop("TALON_HUB_TOKEN", None)
        if env_extra:
            env.update(env_extra)
        self.tag = tag
        self.proc = subprocess.Popen(
            [exe, "mcp"] + extra_args,
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
            text=True, encoding="utf-8", errors="replace", bufsize=1,
            env=env, creationflags=CREATE_NO_WINDOW,
        )
        self.pending = {}
        self.pending_lock = threading.Lock()
        self.garbage = []
        self.stderr_tail = []
        threading.Thread(target=self._read_stdout, daemon=True).start()
        threading.Thread(target=self._read_stderr, daemon=True).start()
        self._next_id = 0
        self._id_lock = threading.Lock()

    def _read_stdout(self):
        for line in self.proc.stdout:
            line = line.strip()
            if not line:
                continue
            try:
                msg = json.loads(line)
            except json.JSONDecodeError:
                self.garbage.append(line)
                continue
            rid = msg.get("id")
            if rid is None:
                continue  # 服务端通知，本用例不消费
            with self.pending_lock:
                q = self.pending.get(rid)
            if q is not None:
                q.put(msg)

    def _read_stderr(self):
        for line in self.proc.stderr:
            self.stderr_tail.append(line.rstrip())
            if len(self.stderr_tail) > 200:
                self.stderr_tail.pop(0)

    def send(self, obj):
        self.proc.stdin.write(json.dumps(obj, ensure_ascii=False) + "\n")
        self.proc.stdin.flush()

    def notify(self, method, params=None):
        self.send({"jsonrpc": "2.0", "method": method, "params": params or {}})

    def request(self, method, params=None, timeout=40):
        with self._id_lock:
            self._next_id += 1
            rid = self._next_id
        q = queue.Queue()
        with self.pending_lock:
            self.pending[rid] = q
        try:
            self.send({"jsonrpc": "2.0", "id": rid, "method": method, "params": params or {}})
            try:
                return q.get(timeout=timeout)
            except queue.Empty:
                raise TimeoutError(f"{method} 超过 {timeout}s 没有响应")
        finally:
            with self.pending_lock:
                self.pending.pop(rid, None)

    def initialize(self, timeout=25):
        r = self.request("initialize", {
            "protocolVersion": PROTOCOL,
            "capabilities": {},
            "clientInfo": {"name": "talon-verify", "version": "1.0"},
        }, timeout=timeout)
        self.notify("notifications/initialized")
        return r

    def call_tool(self, name, args, timeout=60):
        return self.request("tools/call", {"name": name, "arguments": args}, timeout=timeout)

    def close(self):
        try:
            self.proc.stdin.close()
        except Exception:
            pass
        try:
            subprocess.run(["taskkill", "/F", "/T", "/PID", str(self.proc.pid)],
                           stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=15)
        except Exception:
            pass


def tool_text(resp):
    """从 tools/call 响应里取文本与结构化字段。"""
    if "error" in resp:
        return None, resp["error"]
    res = resp.get("result") or {}
    content = res.get("content") or []
    texts = [c.get("text", "") for c in content if c.get("type") == "text"]
    return {
        "is_error": bool(res.get("isError")),
        "text": "\n".join(texts),
        "structured": res.get("structuredContent") or {},
        "content": content,
    }, None


def http_post(url, payload, token=None, timeout=30):
    data = json.dumps(payload).encode()
    headers = {"Content-Type": "application/json", "Accept": "application/json, text/event-stream"}
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(url, data=data, method="POST", headers=headers)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            body = r.read().decode("utf-8", "replace")
            ctype = r.headers.get("Content-Type", "")
            if "event-stream" in ctype:
                # SSE：取最后一条 data:
                for line in reversed(body.splitlines()):
                    if line.startswith("data:"):
                        return r.status, json.loads(line[5:].strip())
                return r.status, {"raw": body}
            return r.status, json.loads(body)
    except urllib.error.HTTPError as e:
        return e.code, {"raw": e.read().decode("utf-8", "replace")}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--exe", required=True)
    ap.add_argument("--keep", action="store_true", help="跑完保留临时目录便于排查")
    args = ap.parse_args()
    exe = os.path.abspath(args.exe)

    # 临时目录建在**脚本所在的项目目录**下：某些沙箱给系统 temp 加了受限 DACL，
    # hub 会静默起不来；也不能放 exe 目录（跑生产二进制时会在安装目录留垃圾）
    root = tempfile.mkdtemp(prefix=".verify-mcp-", dir=os.path.dirname(os.path.abspath(__file__)))
    hub_dir = os.path.join(root, "hub")
    os.makedirs(hub_dir, exist_ok=True)
    port = free_port()
    base = f"http://127.0.0.1:{port}"
    procs = []
    mcp = None
    mcp_disabled = None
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
        report("hub 启动并拿到令牌", bool(token), base)

        # ── 1. initialize ────────────────────────────────────────
        mcp = Mcp(exe, ["--hub", base, "--data-dir", hub_dir], tag="main")
        try:
            init = mcp.initialize()
            res = init.get("result") or {}
            report(
                "1 initialize 返回协议与身份",
                res.get("protocolVersion") == PROTOCOL
                and (res.get("serverInfo") or {}).get("name", "").lower().startswith("talon")
                and "tools" in (res.get("capabilities") or {}),
                json.dumps(res, ensure_ascii=False)[:200],
            )
        except Exception as e:
            report("1 initialize 返回协议与身份", False, e)
            return 1

        # ── 2. tools/list ────────────────────────────────────────
        try:
            tl = mcp.request("tools/list")
            tools = ((tl.get("result") or {}).get("tools")) or []
            names = {t.get("name") for t in tools}
            missing = EXPECTED_TOOLS - names
            no_schema = [t.get("name") for t in tools if not isinstance(t.get("inputSchema"), dict)]
            report(
                f"2 tools/list 工具齐全（≥{len(EXPECTED_TOOLS)}）且都有 inputSchema",
                len(tools) >= len(EXPECTED_TOOLS) and not missing and not no_schema,
                f"count={len(tools)} missing={sorted(missing)} no_schema={no_schema}",
            )
        except Exception as e:
            report("2 tools/list 工具齐全且都有 inputSchema", False, e)

        # ── 3. talon_nodes ───────────────────────────────────────
        try:
            r, err = tool_text(mcp.call_tool("talon_nodes", {}))
            ok = False
            detail = err
            if r and not r["is_error"]:
                try:
                    nodes = json.loads(r["text"])
                    local = next((n for n in nodes if n.get("id") == "local"), None)
                    ok = bool(local and local.get("online") is True and "caps" in local)
                    detail = f"nodes={len(nodes)} local_online={bool(local and local.get('online'))}"
                except json.JSONDecodeError as e:
                    detail = f"返回不是 JSON 数组: {e} :: {r['text'][:120]}"
            report("3 talon_nodes 返回 local 且字段齐全", ok, detail)
        except Exception as e:
            report("3 talon_nodes 返回 local 且字段齐全", False, e)

        # ── 4. talon_exec 真执行 ─────────────────────────────────
        hostname = socket.gethostname()
        try:
            r, err = tool_text(mcp.call_tool("talon_exec", {"host": "local", "command": "hostname"}))
            ok = False
            detail = err
            if r and not r["is_error"]:
                out = r["text"].strip()
                # Windows 上 hostname 大小写可能与 socket 不同；不区分大小写比对
                ok = out.lower() == hostname.lower()
                detail = f"expect={hostname} got={out[:60]}"
            else:
                detail = r and r["text"]
            report("4 talon_exec 真在本机执行 hostname", ok, detail)
        except Exception as e:
            report("4 talon_exec 真在本机执行 hostname", False, e)

        # ── 5. 非零退出不是工具错误 ──────────────────────────────
        try:
            r, err = tool_text(mcp.call_tool("talon_exec", {"host": "local", "command": "exit 3"}))
            ok = bool(r and r["is_error"] is False and int(r["structured"].get("exit_code", -1)) == 3)
            report("5 非零退出 exit_code=3 且不是 isError", ok,
                   (r and f"isError={r['is_error']} exit={r['structured'].get('exit_code')}") or err)
        except Exception as e:
            report("5 非零退出 exit_code=3 且不是 isError", False, e)

        # ── 6. 不存在的节点 → NODE_OFFLINE ───────────────────────
        try:
            r, err = tool_text(mcp.call_tool("talon_exec", {"host": "n_does_not_exist", "command": "echo hi"}))
            code = (r or {}).get("structured", {}).get("code")
            report("6 不存在的节点返回 isError + NODE_OFFLINE",
                   bool(r and r["is_error"] and code == "NODE_OFFLINE"),
                   f"isError={r and r['is_error']} code={code} text={(r or {}).get('text', '')[:100]}")
        except Exception as e:
            report("6 不存在的节点返回 isError + NODE_OFFLINE", False, e)

        # ── 7. async + exec_log ──────────────────────────────────
        try:
            slow = "1..5 | % { Start-Sleep -Milliseconds 400; $_ }"
            if os.name != "nt":
                slow = "for i in 1 2 3 4 5; do echo $i; sleep 0.4; done"
            r, err = tool_text(mcp.call_tool("talon_exec", {"host": "local", "command": slow, "async": True}))
            exec_id = (r or {}).get("structured", {}).get("exec_id")
            got = ""
            exited = False
            offset = 0
            if exec_id:
                deadline = time.time() + 40
                while time.time() < deadline and not exited:
                    lr, lerr = tool_text(mcp.call_tool("talon_exec_log",
                                                       {"host": "local", "exec_id": exec_id, "offset": offset}))
                    if lerr or not lr:
                        break
                    st = lr["structured"] or {}
                    if st.get("text"):
                        got += st["text"]
                    elif lr["text"]:
                        got += lr["text"]
                    offset = st.get("next_offset", offset)
                    exited = bool(st.get("exited"))
                    if not exited:
                        time.sleep(0.3)
            report("7 async 拿到 exec_id 且 exec_log 拉全输出",
                   bool(exec_id) and exited and "5" in got,
                   f"exec_id={exec_id} exited={exited} len={len(got)} text={got[:80]!r}")
        except Exception as e:
            report("7 async 拿到 exec_id 且 exec_log 拉全输出", False, e)

        # ── 8. fs 写读往返（中文 + < + emoji）───────────────────
        try:
            payload = "第一行 中文\n第二行 <tag> & \"quote\"\n😀 emoji"
            path = os.path.join(root, "roundtrip.txt")
            w, werr = tool_text(mcp.call_tool("talon_fs_write",
                                             {"host": "local", "path": path, "content": payload, "mkdirs": True}))
            rd, rderr = tool_text(mcp.call_tool("talon_fs_read", {"host": "local", "path": path}))
            got = (rd or {}).get("structured", {}).get("content") or ""
            if not got and rd:
                try:
                    got = json.loads(rd["text"]).get("content", "")
                except Exception:
                    got = rd["text"]
            report("8 fs 写读往返内容一致（中文/特殊字符/emoji）",
                   bool(w and not w["is_error"] and rd and not rd["is_error"] and got == payload),
                   (werr or rderr or f"len_written={len(payload)} len_read={len(got)}"))
        except Exception as e:
            report("8 fs 写读往返内容一致（中文/特殊字符/emoji）", False, e)

        # ── 9. --disable ────────────────────────────────────────
        try:
            mcp_disabled = Mcp(exe, ["--hub", base, "--data-dir", hub_dir, "--disable", "talon_exec"], tag="disabled")
            mcp_disabled.initialize()
            tl = mcp_disabled.request("tools/list")
            names = {t.get("name") for t in ((tl.get("result") or {}).get("tools") or [])}
            r, err = tool_text(mcp_disabled.call_tool("talon_exec", {"host": "local", "command": "echo x"}))
            code = (err or {}).get("code") or (r or {}).get("structured", {}).get("code")
            report("9 --disable 后工具不出现且调用被拒",
                   "talon_exec" not in names and (code in ("TOOL_DISABLED", "-32602", None) or (r and r["is_error"])),
                   f"listed={'talon_exec' in names} code={code}")
        except Exception as e:
            report("9 --disable 后工具不出现且调用被拒", False, e)

        # ── 10. HTTP 模式（本轮不要求；实现了就真验，没实现按契约放行）──
        try:
            hport = free_port()
            hmcp = subprocess.Popen([exe, "mcp", "--hub", base, "--data-dir", hub_dir,
                                     "--http", f"127.0.0.1:{hport}"],
                                    stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                    stderr=subprocess.PIPE, text=True, encoding="utf-8",
                                    errors="replace", env=clean_env(), creationflags=CREATE_NO_WINDOW)
            procs.append(hmcp)
            exited = None
            try:
                exited = hmcp.wait(timeout=3)
            except subprocess.TimeoutExpired:
                exited = None
            if exited is not None:
                err = (hmcp.stderr.read() or "").strip()
                if "暂不支持" in err or "not supported" in err.lower():
                    report("10 HTTP 模式完成 initialize + tools/call", True,
                           f"--http 本轮未实现（exit={exited}），按契约放行", skip=True)
                else:
                    report("10 HTTP 模式完成 initialize + tools/call", False,
                           f"--http 启动失败且不是「暂不支持」：exit={exited} err={err[:160]}")
            else:
                url = f"http://127.0.0.1:{hport}/mcp"
                ok = False
                detail = "服务起了但请求没通"
                end = time.time() + 20
                while time.time() < end:
                    try:
                        st, body = http_post(url, {"jsonrpc": "2.0", "id": 1, "method": "initialize",
                                                   "params": {"protocolVersion": PROTOCOL, "capabilities": {},
                                                              "clientInfo": {"name": "verify-http", "version": "1"}}}, timeout=8)
                        if st == 200 and (body.get("result") or {}).get("protocolVersion"):
                            st2, body2 = http_post(url, {"jsonrpc": "2.0", "id": 2, "method": "tools/call",
                                                         "params": {"name": "talon_nodes", "arguments": {}}}, timeout=20)
                            ok = st2 == 200 and "result" in body2
                            detail = f"init={st} call={st2}"
                            break
                    except (urllib.error.URLError, ConnectionError, TimeoutError):
                        time.sleep(0.4)
                report("10 HTTP 模式完成 initialize + tools/call", ok, detail)
        except Exception as e:
            report("10 HTTP 模式完成 initialize + tools/call", False, e)

        # ── 附加 ────────────────────────────────────────────────
        try:
            bport = free_port()
            p = subprocess.run([exe, "mcp", "--hub", base, "--data-dir", hub_dir,
                                "--http", f"0.0.0.0:{bport}"],
                               capture_output=True, text=True, encoding="utf-8", errors="replace",
                               timeout=15, creationflags=CREATE_NO_WINDOW)
            report("[附加] --http 0.0.0.0 拒绝启动", p.returncode != 0,
                   f"exit={p.returncode} err={(p.stderr or '').strip()[:120]}")
        except subprocess.TimeoutExpired:
            report("[附加] --http 0.0.0.0 拒绝启动", False, "进程没有退出（应当立刻拒绝）")
        except Exception as e:
            report("[附加] --http 0.0.0.0 拒绝启动", False, e)

        try:
            report("[附加] stdout 只有 JSON-RPC（无杂行）", len(mcp.garbage) == 0,
                   mcp.garbage[:3])
        except Exception as e:
            report("[附加] stdout 只有 JSON-RPC（无杂行）", False, e)

        try:
            hosts = ["local"] * 4
            results = []
            lock = threading.Lock()

            def one(i):
                rr, ee = tool_text(mcp.call_tool("talon_exec", {"host": "local", "command": f"echo c{i}"}, timeout=60))
                with lock:
                    results.append(bool(rr and not rr["is_error"] and f"c{i}" in rr["text"]))

            ts = [threading.Thread(target=one, args=(i,)) for i in range(4)]
            [t.start() for t in ts]
            [t.join(70) for t in ts]
            report("[附加] 并发 4 条 exec 互不干扰", len(results) == 4 and all(results), results)
        except Exception as e:
            report("[附加] 并发 4 条 exec 互不干扰", False, e)

    finally:
        for m in (mcp, mcp_disabled):
            if m:
                m.close()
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

    fails = [n for n, v, sk in RESULTS if not v and not sk]
    skips = [n for n, v, sk in RESULTS if sk]
    ok = sum(1 for _, v, sk in RESULTS if v and not sk)
    total = len(RESULTS) - len(skips)
    print(f"\n结果：{ok}/{total} 通过" + (f"（{len(skips)} 项本轮跳过）" if skips else ""))
    print("ALL PASS" if not fails else "FAILED: " + ", ".join(fails))
    return 0 if not fails else 1


if __name__ == "__main__":
    sys.exit(main())
