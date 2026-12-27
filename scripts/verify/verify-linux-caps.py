#!/usr/bin/env python3
"""Talon Linux 能力验收：与 Windows 节点逐项对齐。

连生产 hub，对指定 Linux 节点验证 screen.snapshot / computer.act / notify / PTY。
不修改被验机器的配置；自己开的窗口会关掉。

用法：
    python verify-linux-caps.py [--hub http://127.0.0.1:18790]
                                [--token tln_...] [--node rcoder-app-builder-518-0]
"""
from __future__ import annotations

import argparse
import base64
import io
import json
import os
import re
import sys
import time
import urllib.error
import urllib.request

RESULTS = []

WINDOWS_CAPS = {
    "sys.info", "shell.exec", "fs.list", "fs.read", "fs.write",
    "process.manage", "screen.snapshot", "computer.act", "notify",
}


def report(name, ok, detail=""):
    RESULTS.append((name, bool(ok)))
    print(("PASS  " if ok else "FAIL  ") + name + ("  :: " + str(detail) if detail else ""))


def api(base, token, method, path, body=None, timeout=90):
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


def read_token_from(path):
    with open(path, "rb") as f:
        raw = f.read().decode("utf-8", "replace")
    m = re.search(r'node_token\s*=\s*"([^"]+)"', raw)
    return m.group(1) if m else None


def sh(base, token, host, command, timeout_ms=15000, env=None):
    """shell.exec，返回 (exit_code, output_text)。"""
    params = {"command": command, "timeout_ms": timeout_ms}
    if env:
        params["env"] = env
    st, body = api(base, token, "POST", "/invoke", {
        "host": host, "action": "shell.exec", "params": params,
        "session": "verify-linux", "timeout_ms": timeout_ms + 5000})
    if st != 200:
        return -1, json.dumps(body)[:400]
    return body.get("exit_code"), body.get("output") or ""


def invoke(base, token, host, action, params, timeout_ms=30000):
    """通用能力调用，返回 (status, parsed_result)。"""
    st, body = api(base, token, "POST", "/invoke", {
        "host": host, "action": action, "params": params,
        "session": "verify-linux", "timeout_ms": timeout_ms})
    if st != 200:
        return st, {"error": body}
    raw = body.get("output") or ""
    try:
        return st, json.loads(raw) if raw.strip().startswith(("{", "[")) else {"raw": raw}
    except json.JSONDecodeError:
        return st, {"raw": raw}


def png_stats(data_b64):
    """解码截图，返回 (width, height, non_black_ratio)。"""
    from PIL import Image
    raw = base64.b64decode(data_b64)
    img = Image.open(io.BytesIO(raw)).convert("RGB")
    lo, hi = img.convert("L").getextrema()
    hist = img.convert("L").histogram()
    total = sum(hist) or 1
    dark = sum(hist[:8])
    return img.width, img.height, (total - dark) / total


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--hub", default="http://127.0.0.1:18790")
    ap.add_argument("--token", default="")
    ap.add_argument("--node", default="")
    ap.add_argument("--token-file", default=r"C:\Programs\talon\config.toml")
    ap.add_argument("--keep-windows", action="store_true")
    args = ap.parse_args()

    token = args.token or read_token_from(args.token_file)
    if not token:
        print("拿不到 hub 令牌，用 --token 传")
        return 2

    st, nodes = api(args.hub, token, "GET", "/nodes")
    if st != 200 or not isinstance(nodes, list):
        print(f"读 /nodes 失败：{st} {nodes}")
        return 2

    linux = [n for n in nodes if n.get("platform") == "linux" and n.get("online")]
    if args.node:
        linux = [n for n in linux if n.get("name") == args.node or n.get("id") == args.node]
    if not linux:
        print("SKIP: 没有在线的 Linux 节点" + (f"（过滤 {args.node}）" if args.node else "")
              + " —— 本脚本只验 Linux 专属能力，当前环境不满足，不算失败")
        return 0
    node = linux[0]
    host, nname = node["id"], node.get("name")
    print(f"[env] node={nname} id={host} platform={node.get('platform')}")
    print(f"[env] caps={','.join(node.get('caps', []))}\n")

    caps = set(node.get("caps", []))

    # 1. 能力表对齐
    missing = WINDOWS_CAPS - caps
    report("能力表与 Windows 对齐（9 项）", not missing,
           "缺：" + ",".join(sorted(missing)) if missing else "9/9")
    if missing:
        print("\n后面的 GUI 用例需要这些能力，先停在能力表。")
        return 1

    # 2. 系统信息（确认平台）
    st, info = invoke(args.hub, token, host, "sys.info", {})
    report("sys.info 报告 linux", st == 200 and info.get("os") == "linux",
           f"{st} os={info.get('os')} cores={info.get('cpu', {}).get('cores')}")

    # 3. 截图
    rc, out = sh(args.hub, token, host, "xdpyinfo | awk '/dimensions:/{print $2}'")
    expected = out.strip()
    st, shot = invoke(args.hub, token, host, "screen.snapshot", {"format": "png"})
    ok = st == 200 and shot.get("data")
    w = h = 0
    ratio = 0.0
    if ok:
        try:
            w, h, ratio = png_stats(shot["data"])
        except Exception as e:  # noqa: BLE001
            ok = False
            out = repr(e)
    report("screen.snapshot png 返回合法图片", ok and w > 0, f"{st} {w}x{h} bytes={shot.get('bytes')}")
    report("截图尺寸与 X 显示一致", f"{w}x{h}" == expected, f"shot={w}x{h} xdpyinfo={expected}")
    report("截图非全黑", ratio > 0.05, f"非黑像素 {ratio:.1%}")

    st, shot_j = invoke(args.hub, token, host, "screen.snapshot",
                        {"format": "jpeg", "max_width": 640, "quality": 70})
    jw = shot_j.get("width") or 0
    report("jpeg + max_width 缩放", st == 200 and jw == 640 and shot_j.get("scaled") is True,
           f"{st} width={jw} scaled={shot_j.get('scaled')} format={shot_j.get('format')}")

    # 3. fs 读写（Linux 上真写一个文件再读回）
    test_path = "/tmp/talon-fs-test.txt"
    payload = "第一行中文\nsecond line\n第三行\n"
    st, res = invoke(args.hub, token, host, "fs.write", {"path": test_path, "content": payload})
    report("fs.write 写入成功", st == 200 and res.get("written") == len(payload.encode("utf-8")),
           f"{st} written={res.get('written')} created={res.get('created')}")
    st, res = invoke(args.hub, token, host, "fs.read", {"path": test_path})
    got_fs = ""
    if st == 200 and res.get("data"):
        got_fs = base64.b64decode(res["data"]).decode("utf-8", "replace")
    report("fs.read 读回内容一致", got_fs == payload, f"len={len(got_fs)}")
    st, res = invoke(args.hub, token, host, "fs.list", {"path": "/tmp"})
    names = [e.get("name") for e in (res.get("entries") or [])]
    report("fs.list 能看到刚写的文件", test_path.split("/")[-1] in names, f"{len(names)} 项")
    sh(args.hub, token, host, f"rm -f {test_path}")

    # 4. process.manage
    st, res = invoke(args.hub, token, host, "process.start", {
        "command": "for i in 1 2 3 4 5 6; do echo tick $i; sleep 0.2; done",
        "name": "ticker"})
    pid_ = res.get("process_id")
    report("process.start 立即返回", st == 200 and bool(pid_) and bool(res.get("pid")),
           f"{pid_} pid={res.get('pid')}")
    time.sleep(1.2)
    st, res = invoke(args.hub, token, host, "process.log", {"process_id": pid_, "offset": 0})
    tick_out = b"".join(base64.b64decode(c.get("data", "")) for c in (res.get("chunks") or []))
    report("process.log 能拉到输出", b"tick" in tick_out, f"{len(res.get('chunks') or [])} 块 {tick_out[:40]!r}")
    st, res = invoke(args.hub, token, host, "process.list", {})
    ids = [p.get("process_id") for p in (res.get("processes") or [])]
    report("process.list 在册", pid_ in ids, f"{len(ids)} 个进程")
    st, res = invoke(args.hub, token, host, "process.kill", {"process_id": pid_})
    report("process.kill", st == 200 and res.get("ok") is True, f"{st} {str(res)[:60]}")

    # 5. computer.act：真开一个窗口，点进去、打字、回车，再读回文件
    print("\n[computer.act] 开 xterm 做真实输入测试")
    # 注意：清理时不能用 `pkill -f <关键字>`——执行这条命令的 bash 命令行里
    # 也含那个关键字，会把自己一起杀掉（输出为空、退出码 1）。
    sh(args.hub, token, host, "pkill -x xterm 2>/dev/null; rm -f /tmp/talon-type-result.txt; true")
    harness = "#!/bin/sh\nread -r line\nprintf '%s' \"$line\" > /tmp/talon-type-result.txt\n"
    # 用 fs.write 原样落盘：走 shell 的 printf 拼串会让外层 shell 把 $line 先展开成空。
    st_w, res_w = invoke(args.hub, token, host, "fs.write",
                         {"path": "/tmp/talon-type-harness.sh", "content": harness})
    sh(args.hub, token, host, "chmod +x /tmp/talon-type-harness.sh")
    report("harness 脚本已写入", st_w == 200 and res_w.get("written") == len(harness.encode()),
           f"{st_w} written={res_w.get('written')}")
    rc, out = sh(args.hub, token, host,
                 "nohup xterm -T talonharness -geometry 60x10+80+80 -e /tmp/talon-type-harness.sh "
                 ">/tmp/talon-xterm.log 2>&1 & sleep 3; xdotool search --name talonharness | head -1")
    wid = out.strip().splitlines()[-1] if out.strip() else ""
    report("测试窗口已打开", bool(wid), f"window id={wid!r}")

    geo = {}
    if wid:
        rc, out = sh(args.hub, token, host,
                     f"xdotool getwindowgeometry --shell {wid}")
        for line in out.splitlines():
            if "=" in line:
                k, v = line.split("=", 1)
                geo[k.strip()] = v.strip()
    cx = int(geo.get("X", 80)) + int(geo.get("WIDTH", 400)) // 2
    cy = int(geo.get("Y", 80)) + int(geo.get("HEIGHT", 200)) // 2
    report("拿到窗口坐标", bool(geo), f"X={geo.get('X')} Y={geo.get('Y')} W={geo.get('WIDTH')} H={geo.get('HEIGHT')}")

    st, res = invoke(args.hub, token, host, "computer.act", {"action": "click", "x": cx, "y": cy})
    report("computer.act click", st == 200 and res.get("ok") is True, f"{st} {res}")

    # X11 的焦点由窗口管理器异步设置：点击后立刻发键，第一个字符会落到旧焦点窗口。
    # 人类点完窗口也要停顿一下，这里留 300ms 再输入。
    time.sleep(0.3)

    text = "Talon 中文输入 test-123"
    st, res = invoke(args.hub, token, host, "computer.act", {"action": "type", "text": text})
    report("computer.act type（含中文）", st == 200 and res.get("ok") is True, f"{st} {res}")

    st, res = invoke(args.hub, token, host, "computer.act", {"action": "key", "keys": "Return"})
    report("computer.act key Return", st == 200 and res.get("ok") is True, f"{st} {res}")

    time.sleep(1)
    rc, out = sh(args.hub, token, host, "cat /tmp/talon-type-result.txt 2>/dev/null || echo __EMPTY__")
    got = out.strip()
    report("窗口收到的文本与输入一致", got == text, f"got={got!r}")

    st, res = invoke(args.hub, token, host, "computer.act", {"action": "scroll", "delta": 1})
    report("computer.act scroll", st == 200 and res.get("ok") is True, f"{st} {res}")
    st, res = invoke(args.hub, token, host, "computer.act",
                     {"action": "drag", "from_x": 200, "from_y": 200, "to_x": 260, "to_y": 240, "duration_ms": 200})
    report("computer.act drag", st == 200 and res.get("ok") is True, f"{st} {res}")
    st, res = invoke(args.hub, token, host, "computer.act", {"action": "click", "x": 5})
    report("computer.act 缺参数被拒", st in (200, 400, 500) and res.get("error"), f"{st} {str(res)[:80]}")

    if not args.keep_windows:
        sh(args.hub, token, host, "pkill -x xterm 2>/dev/null; true")

    # 5. notify
    st, res = invoke(args.hub, token, host, "notify",
                     {"title": "Talon 验收", "body": "Linux notify 通道自测"})
    report("notify 返回 ok", st == 200 and res.get("ok") is True, f"{st} {res}")
    report("notify method 非空", bool(res.get("method")), res.get("method"))
    long_body = "长" * 400
    st, res = invoke(args.hub, token, host, "notify", {"title": "截断", "body": long_body})
    report("超长正文被截断不报错", st == 200 and res.get("ok") is True, f"{st} {str(res)[:60]}")

    # 6. PTY：真 TTY
    st, body = api(args.hub, token, "POST", "/exec/start", {
        "host": host, "action": "shell.exec",
        "params": {"command": "tty; [ -t 0 ] && echo IS_TTY || echo NOT_TTY; stty size 2>/dev/null",
                   "pty": True},
        "timeout_ms": 0, "session": "verify-linux-pty"})
    eid = (body.get("exec_id") or "") if st == 200 else ""
    pty_out = ""
    if eid:
        deadline = time.time() + 15
        while time.time() < deadline:
            time.sleep(0.5)
            st2, log = api(args.hub, token, "GET", f"/exec/{eid}/log?offset=0")
            chunks = log.get("chunks") or []
            pty_out = b"".join(base64.b64decode(c.get("data", "")) for c in chunks).decode("utf-8", "replace")
            if "IS_TTY" in pty_out or "NOT_TTY" in pty_out:
                break
        api(args.hub, token, "POST", f"/exec/{eid}/signal", {"signal": "KILL"})
    report("PTY 是真 TTY（[ -t 0 ] 为真）", "IS_TTY" in pty_out, pty_out.strip().replace("\r\n", " | ")[:120])
    report("PTY 输出里能看到 /dev/pts", "/dev/pts" in pty_out, pty_out.strip().splitlines()[0] if pty_out else "")

    # 7. Windows 上有的边界：不支持的 action 要被拒
    st, res = invoke(args.hub, token, host, "computer.act", {"action": "nonsense"})
    report("未知 action 被拒", st != 200 or res.get("error"), f"{st} {str(res)[:80]}")

    ok = sum(1 for _, v in RESULTS if v)
    print(f"\n结果：{ok}/{len(RESULTS)} 通过")
    print("ALL PASS" if ok == len(RESULTS) else "FAILED: " + ", ".join(n for n, v in RESULTS if not v))
    return 0 if ok == len(RESULTS) else 1


if __name__ == "__main__":
    sys.exit(main())
