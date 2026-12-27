#!/usr/bin/env python3
"""真机端到端验证：对着生产 hub 和刚装好的 Linux 节点，把一~六期的能力逐个打一遍。

第七期（browser.cdp）另行验证，这里跳过。
"""
import base64
import json
import re
import sys
import time
import urllib.error
import urllib.request

HUB = "http://127.0.0.1:18790"
LINUX = "n_ae75af5094a1"

cfg = open(r"C:\Programs\talon\config.toml", encoding="utf-8").read()
TOKEN = re.search(r'^node_token\s*=\s*"([^"]+)"', cfg, re.M).group(1)

ok_count = 0
fail_count = 0


def call(method, path, body=None, timeout=45):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(
        HUB + path, data=data, method=method,
        headers={"Authorization": "Bearer " + TOKEN,
                 "Content-Type": "application/json"})
    try:
        return json.load(urllib.request.urlopen(req, timeout=timeout))
    except urllib.error.HTTPError as e:
        return {"__http_error": e.code, "body": e.read().decode("utf-8", "replace")[:300]}


def check(name, cond, detail=""):
    global ok_count, fail_count
    if cond:
        ok_count += 1
        print(f"  PASS  {name}  {detail}")
    else:
        fail_count += 1
        print(f"  FAIL  {name}  {detail}")


def invoke(host, action, params, timeout_ms=30000):
    r = call("POST", "/invoke", {
        "host": host, "action": action, "params": params,
        "timeout_ms": timeout_ms, "session": "live-verify"})
    out = r.get("output", "")
    try:
        return r, json.loads(out) if out else None
    except Exception:
        return r, out


print("=" * 70)
print("0. hub 管理面")
print("=" * 70)
h = call("GET", "/health")
check("GET /health", h.get("ok") is True, f"version={h.get('version')}")

nodes = call("GET", "/nodes")
if isinstance(nodes, list):
    ids = [n["id"] for n in nodes]
    check("GET /nodes", LINUX in ids, f"{len(nodes)} 条")
    lin = next((n for n in nodes if n["id"] == LINUX), None)
    if lin:
        check("Linux 节点在线", lin["online"] is True, f"caps={len(lin['caps'])}")
        check("Linux 节点已批准", lin.get("status") == "approved")
        check("Linux 节点 10 项能力", len(lin["caps"]) == 10, str(lin["caps"]))
else:
    check("GET /nodes", False, str(nodes)[:200])

audit = call("GET", "/audit?limit=5")
check("GET /audit", isinstance(audit, list), f"{len(audit) if isinstance(audit, list) else '?'} 条")

print("\n" + "=" * 70)
print("1. 基础能力（对 Linux 远端）")
print("=" * 70)
r, d = invoke(LINUX, "sys.info", {})
check("sys.info", r.get("exit_code") == 0 and isinstance(d, dict), str(d)[:120] if d else "")

r, d = invoke(LINUX, "shell.exec", {"command": "echo live-ok && uname -s"})
out = d if isinstance(d, str) else (d or {}).get("output", "")
check("shell.exec", r.get("exit_code") == 0 and "live-ok" in str(out), str(out)[:80])

TMPF = "/tmp/talon-live-verify.txt"
r, d = invoke(LINUX, "fs.write", {"path": TMPF, "content": "hello-from-verify\n"})
check("fs.write", r.get("exit_code") == 0, str(d)[:80])

r, d = invoke(LINUX, "fs.read", {"path": TMPF})
# fs.read 的 data 是 base64，要解出来再比
try:
    decoded = base64.b64decode(d.get("data", "")).decode("utf-8", "replace")
except Exception:
    decoded = str(d)
check("fs.read", r.get("exit_code") == 0 and "hello-from-verify" in decoded,
      repr(decoded[:40]))

r, d = invoke(LINUX, "fs.list", {"path": "/tmp"})
check("fs.list", r.get("exit_code") == 0, str(d)[:80])

print("\n" + "=" * 70)
print("2. 桌面能力（Linux X11）")
print("=" * 70)
r, d = invoke(LINUX, "screen.snapshot", {"format": "png", "max_width": 800})
d = d or {}
b64 = d.get("data", "") if isinstance(d, dict) else ""
check("screen.snapshot", r.get("exit_code") == 0 and len(b64) > 1000,
      f"base64_len={len(b64)}")

r, d = invoke(LINUX, "computer.act", {"action": "click", "x": 5, "y": 5})
check("computer.act click", r.get("exit_code") == 0, str(d)[:80])

r, d = invoke(LINUX, "notify", {"title": "Talon 全量验证", "body": "可忽略"})
check("notify", r.get("exit_code") == 0, str(d)[:100])

print("\n" + "=" * 70)
print("3. 后台进程")
print("=" * 70)
r, d = invoke(LINUX, "process.start", {"command": "sleep 20", "name": "livetest"})
pid = None
proc_id = None
if isinstance(d, dict):
    pid = d.get("pid")
    proc_id = d.get("process_id")
check("process.start", r.get("exit_code") == 0 and proc_id is not None, str(d)[:100])

r, d = invoke(LINUX, "process.list", {})
listed = json.dumps(d, ensure_ascii=False) if d else ""
check("process.list", r.get("exit_code") == 0 and "livetest" in listed, listed[:120])

if pid is not None:
    # process.log / process.kill 要的是 process_id（p_xxx），不是系统 pid
    r, d = invoke(LINUX, "process.log", {"process_id": proc_id})
    check("process.log", r.get("exit_code") == 0, str(d)[:80])
    r, d = invoke(LINUX, "process.kill", {"process_id": proc_id})
    check("process.kill", r.get("exit_code") == 0, str(d)[:80])

print("\n" + "=" * 70)
print("4. 流式 /invoke/stream")
print("=" * 70)
req = urllib.request.Request(
    HUB + "/invoke/stream",
    data=json.dumps({"host": LINUX, "action": "shell.exec",
                     "params": {"command": "echo s1; echo s2; echo s3"},
                     "timeout_ms": 30000, "session": "live-verify"}).encode(),
    headers={"Authorization": "Bearer " + TOKEN,
             "Content-Type": "application/json",
             "Accept": "text/event-stream"})
events = []
chunks = []
with urllib.request.urlopen(req, timeout=60) as resp:
    cur = {}
    for raw in resp:
        line = raw.decode("utf-8", "replace").rstrip("\r\n")
        if line.startswith("event:"):
            cur["event"] = line.split(":", 1)[1].strip()
        elif line.startswith("data:"):
            cur["data"] = line.split(":", 1)[1].strip()
        elif line == "" and cur:
            events.append(cur["event"])
            if cur["event"] == "data":
                try:
                    chunks.append(json.loads(cur["data"]))
                except Exception:
                    pass
            cur = {}
        if "exit" in events:
            break
check("SSE start 事件", "start" in events, str(events))
check("SSE data 事件", events.count("data") >= 1, f"{events.count('data')} 帧")
check("SSE exit 事件", "exit" in events, str(events))

print("\n" + "=" * 70)
print("5. PTY 交互会话")
print("=" * 70)
r = call("POST", "/exec/start", {
    "host": LINUX, "action": "shell.exec",
    "params": {"command": "cat", "pty": True}, "timeout_ms": 0,
    "session": "live-verify"})
eid = r.get("exec_id")
check("POST /exec/start", bool(eid), str(r)[:120])

if eid:
    time.sleep(1)
    r2 = call("POST", f"/exec/{eid}/input",
              {"data": "cHR5LWxpdmUK"})  # "pty-live\n"
    check("POST /exec/{id}/input", r2.get("ok") is True, str(r2)[:100])
    time.sleep(1.5)
    log = call("GET", f"/exec/{eid}/log?offset=0")
    # chunks[].data 同样是 base64
    chunks = log.get("chunks") or []
    try:
        text = "".join(
            base64.b64decode(c.get("data", "")).decode("utf-8", "replace")
            for c in chunks)
    except Exception:
        text = json.dumps(log, ensure_ascii=False)
    check("GET /exec/{id}/log 有回显", "pty-live" in text, repr(text[:60]))
    r3 = call("POST", f"/exec/{eid}/signal", {"signal": "TERM"})
    check("POST /exec/{id}/signal", r3.get("ok") is True, str(r3)[:80])

print("\n" + "=" * 70)
print("6. 节点标签（六期 6.2）")
print("=" * 70)
r = call("PATCH", f"/nodes/{LINUX}", {"tags": ["linux", "live-verified"]})
check("PATCH /nodes/{id}", r.get("ok") is True, str(r)[:100])
nodes2 = call("GET", "/nodes")
lin2 = next((n for n in nodes2 if n["id"] == LINUX), {}) if isinstance(nodes2, list) else {}
check("标签已落库", lin2.get("tags") == ["linux", "live-verified"], str(lin2.get("tags")))

print("\n" + "=" * 70)
print(f"结果：PASS {ok_count}  FAIL {fail_count}")
print("=" * 70)
sys.exit(0 if fail_count == 0 else 1)
