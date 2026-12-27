#!/usr/bin/env python3
"""Talon 浏览器 CDP 验收（browser.cdp 九个 op）。

自起临时 hub + node（随机端口、临时目录），再自起一个带独立 profile 的
headless Edge；所有 op 都经 hub /invoke 打到本机 node。
不占 18790、不写 C:\\Programs\\talon、不碰生产 config.toml。

覆盖：launch / targets / navigate / snapshot / evaluate / click / type /
screenshot / cookies / pdf。click 与 type 都消费 snapshot 返回的 ref（不是
selector），断言读的是页面真实状态：navigate 的标题、click 后的 DOM 文本与
isTrusted、type 后的 input.value。

用法：python verify-cdp.py --exe <talon.exe>
"""
from __future__ import annotations

import argparse
import base64
import http.server
import json
import os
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
EDGE = r"C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe"
RESULTS = []

COOKIE_PLAIN = "talon_verify"
COOKIE_PLAIN_VALUE = "ok"
COOKIE_HTTP = "talon_http_only"
COOKIE_HTTP_VALUE = "secret"

PAGE_HTML = """<!doctype html>
<html>
<head><meta charset="utf-8"><title>Talon CDP Verify</title></head>
<body>
  <h1>Talon CDP Verify</h1>
  <button id="press">Press me</button>
  <p id="status">idle</p>
  <input id="name" type="text" aria-label="Name field">
  <script>
    window.__verify = { clicks: 0, trusted: null, inputs: 0 };
    document.getElementById('press').addEventListener('click', function (e) {
      window.__verify.clicks += 1;
      window.__verify.trusted = e.isTrusted;
      document.getElementById('status').textContent = 'clicked';
    });
    document.getElementById('name').addEventListener('input', function () {
      window.__verify.inputs += 1;
    });
  </script>
</body>
</html>
"""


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


def wait_for(fn, timeout=20, interval=0.3):
    end = time.time() + timeout
    while time.time() < end:
        try:
            v = fn()
            if v:
                return v
        except Exception:
            pass
        time.sleep(interval)
    return None


def read_token(data_dir):
    with open(os.path.join(data_dir, "config.toml"), "rb") as f:
        raw = f.read().decode("utf-8", "replace")
    m = re.search(r'node_token\s*=\s*"([^"]+)"', raw)
    if not m:
        raise RuntimeError("config.toml 里没有 node_token")
    return m.group(1)


def http_json(url, timeout=1.0):
    try:
        with urllib.request.urlopen(url, timeout=timeout) as r:
            if r.status != 200:
                return None
            return json.loads(r.read().decode() or "{}")
    except Exception:
        return None


def port_open(port):
    s = socket.socket()
    s.settimeout(0.5)
    try:
        return s.connect_ex(("127.0.0.1", port)) == 0
    finally:
        s.close()


def pid_alive(pid):
    out = subprocess.run(["tasklist", "/FI", f"PID eq {pid}", "/NH"],
                         capture_output=True, text=True, timeout=15).stdout
    return str(pid) in out


def kill_tree(pid):
    if not pid:
        return
    try:
        subprocess.run(["taskkill", "/F", "/T", "/PID", str(pid)],
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=20)
    except Exception:
        pass


def rmtree_retry(path, attempts=6):
    for _ in range(attempts):
        shutil.rmtree(path, ignore_errors=True)
        if not os.path.exists(path):
            return True
        time.sleep(1)
    return not os.path.exists(path)


class PageHandler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = PAGE_HTML.encode("utf-8")
        self.send_response(200)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Set-Cookie", COOKIE_PLAIN + "=" + COOKIE_PLAIN_VALUE + "; Path=/")
        self.send_header("Set-Cookie", COOKIE_HTTP + "=" + COOKIE_HTTP_VALUE + "; Path=/; HttpOnly")
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


def start_edge(edge, profile_dir, port):
    return subprocess.Popen(
        [edge, f"--remote-debugging-port={port}", f"--user-data-dir={profile_dir}",
         "--no-first-run", "--no-default-browser-check", "--disable-gpu",
         "--headless=new", "--no-sandbox", "about:blank"],
        stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)


def call_action(base, token, nid, params, timeout=45000, session="verify-cdp"):
    st, body = api(base, token, "POST", "/invoke", {
        "host": nid, "action": "browser.cdp", "params": params,
        "session": session, "timeout_ms": timeout})
    out = body.get("output") if isinstance(body, dict) else None
    if not isinstance(out, str):
        out = ""
    try:
        parsed = json.loads(out) if out.strip() else {}
    except json.JSONDecodeError:
        parsed = {"raw": out}
    return st, (body.get("exit_code") if isinstance(body, dict) else None), parsed, body


def call_error(parsed, body):
    if isinstance(parsed, dict) and parsed.get("error"):
        return str(parsed.get("error"))[:300]
    if isinstance(body, dict) and body.get("error"):
        return str(body.get("error"))[:300]
    return str(body)[:300]


def eval_value(base, token, nid, endpoint, expression):
    st, rc, parsed, body = call_action(
        base, token, nid, {"op": "evaluate", "endpoint": endpoint, "expression": expression})
    if st != 200 or rc != 0 or not isinstance(parsed, dict) or "value" not in parsed:
        return None, call_error(parsed, body)
    return parsed.get("value"), ""


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--exe", required=True)
    ap.add_argument("--edge", default=EDGE)
    ap.add_argument("--keep", action="store_true")
    args = ap.parse_args()
    exe = os.path.abspath(args.exe)
    edge = os.path.abspath(args.edge)
    if not os.path.isfile(exe):
        print("找不到 exe: " + exe)
        return 2
    if not os.path.isfile(edge):
        print("找不到 Edge: " + edge)
        return 2

    root = tempfile.mkdtemp(prefix=".verify-cdp-", dir=os.path.dirname(exe))
    hub_dir = os.path.join(root, "hub")
    node_dir = os.path.join(root, "node")
    edge_profile = os.path.join(root, "edge-profile")
    launch_profile = os.path.join(root, "launch-profile")
    os.makedirs(hub_dir, exist_ok=True)
    os.makedirs(node_dir, exist_ok=True)
    os.makedirs(edge_profile, exist_ok=True)

    port = free_port()
    base = f"http://127.0.0.1:{port}"
    procs = []
    edge_proc = None
    launch_pid = None
    server = None
    print(f"[env] root={root} hub_port={port} edge={edge}")

    try:
        srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), PageHandler)
        server = srv
        page_port = srv.server_address[1]
        page_url = f"http://127.0.0.1:{page_port}/"
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        print(f"[env] page_url={page_url}")

        hub = subprocess.Popen([exe, "hub", "--port", str(port), "--data-dir", hub_dir],
                               stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                               stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)
        procs.append(hub)
        if not wait_health(base):
            report("hub 启动", False, "/health 未就绪")
            return 1
        token = read_token(hub_dir)
        report("hub 启动", True, base)

        node_proc = subprocess.Popen([exe, "node", "--hub", f"ws://127.0.0.1:{port}/hub",
                                      "--token", token, "--data-dir", node_dir, "--name", "cdp-verify",
                                      "--allow-local-hub"],
                                     stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                     stderr=subprocess.DEVNULL, creationflags=CREATE_NO_WINDOW)
        procs.append(node_proc)

        def node_rec():
            _, nodes = api(base, token, "GET", "/nodes")
            for n in nodes if isinstance(nodes, list) else []:
                if n.get("name") == "cdp-verify":
                    return n
            return None

        n = wait_for(node_rec, 15)
        if not n:
            report("node 连上", False)
            return 1
        if n.get("status") == "pending":
            api(base, token, "POST", f"/nodes/{n['id']}/approve", {})
            n = wait_for(lambda: (lambda r: r if r and r.get("status") == "approved" else None)(node_rec()), 10) or n
        report("node 连上并批准", bool(n and n.get("online") and "browser.cdp" in (n.get("caps") or [])),
               f"{n.get('id')} caps含browser.cdp={'browser.cdp' in (n.get('caps') or [])}")
        nid = n["id"]

        # ---------------------------------------------------------- 1 launch
        print("\n[1] browser.cdp launch（真实 Edge，九 op 之一）")
        launch_port = free_port()
        st, rc, out, body = call_action(base, token, nid, {
            "op": "launch", "executable": edge, "profile_dir": launch_profile,
            "port": launch_port, "headless": True, "url": "about:blank"}, timeout=45000)
        launch_pid = out.get("pid") if isinstance(out, dict) else None
        launch_endpoint = out.get("endpoint") if isinstance(out, dict) else None
        report("launch 返回 pid/endpoint",
               st == 200 and rc == 0 and isinstance(launch_pid, int) and launch_pid > 0
               and launch_endpoint == f"http://127.0.0.1:{launch_port}",
               f"HTTP {st} rc={rc} pid={launch_pid} endpoint={launch_endpoint} {call_error(out, body) if rc != 0 else ''}")
        report("launch profile 落在 C:\\Projects 树下",
               os.path.isdir(launch_profile)
               and os.path.abspath(launch_profile).lower().startswith("c:\\projects\\"),
               launch_profile)
        report("launch 解析到真实 Edge",
               isinstance(out, dict) and os.path.abspath(out.get("executable") or "") == edge,
               (out or {}).get("executable") if isinstance(out, dict) else "")

        if launch_endpoint:
            st2, rc2, t2, body2 = call_action(base, token, nid, {
                "op": "targets", "endpoint": launch_endpoint}, timeout=30000)
            pages = [t for t in (t2.get("targets") or []) if t.get("type") == "page"]
            report("launch 起的浏览器可连（targets 有 page）",
                   st2 == 200 and rc2 == 0 and bool(pages),
                   f"{len(pages)} 个 page {call_error(t2, body2) if rc2 != 0 else ''}")

        if launch_pid:
            kill_tree(launch_pid)
            closed = wait_for(lambda: True if not port_open(launch_port) else None, 15)
            report("launch 起的 Edge 已杀掉且端口释放",
                   not pid_alive(launch_pid) and bool(closed),
                   f"pid={launch_pid} alive={pid_alive(launch_pid)} port_open={port_open(launch_port)}")
            launch_pid = None

        # ---------------------------------------------------------- 2 自起 Edge
        print("\n[2] 自起临时 Edge（独立 profile / 随机端口 / headless）")
        edge_port = free_port()
        edge_proc = start_edge(edge, edge_profile, edge_port)
        endpoint = f"http://127.0.0.1:{edge_port}"
        ready = wait_for(lambda: http_json(endpoint + "/json/version", 1.0), 25)
        report("临时 Edge 调试端口就绪", bool(ready),
               ready.get("Browser") if isinstance(ready, dict) else f"port={edge_port}")
        if not ready:
            return 1

        # ---------------------------------------------------------- 3 targets
        print("\n[3] targets")
        st, rc, out, body = call_action(base, token, nid, {"op": "targets", "endpoint": endpoint})
        targets = out.get("targets") or []
        pages = [t for t in targets if t.get("type") == "page"]
        fields_ok = all(t.get("id") and t.get("type") and "url" in t and "title" in t for t in pages)
        report("targets 列出 page 目标", st == 200 and rc == 0 and bool(pages),
               f"{len(targets)} 目标 / {len(pages)} page {call_error(out, body) if rc != 0 else ''}")
        report("targets 字段齐全", bool(pages) and fields_ok,
               pages[0] if pages else "无 page")

        # ---------------------------------------------------------- 4 navigate
        print("\n[4] navigate")
        st, rc, out, body = call_action(base, token, nid, {
            "op": "navigate", "endpoint": endpoint, "url": page_url}, timeout=45000)
        nav_title = out.get("title") if isinstance(out, dict) else None
        nav_url = out.get("url") if isinstance(out, dict) else None
        nav_target = out.get("target_id") if isinstance(out, dict) else None
        report("navigate 标题正确", st == 200 and rc == 0 and nav_title == "Talon CDP Verify",
               f"title={nav_title!r} {call_error(out, body) if rc != 0 else ''}")
        report("navigate URL 正确", nav_url == page_url, f"url={nav_url!r}")
        report("navigate 的 target 是 page 目标",
               bool(nav_target) and any(t.get("id") == nav_target for t in pages), nav_target)

        # ---------------------------------------------------------- 5 snapshot
        print("\n[5] snapshot")
        st, rc, snap, body = call_action(base, token, nid, {"op": "snapshot", "endpoint": endpoint})
        nodes = snap.get("nodes") or []
        button = next((x for x in nodes if x.get("role") == "button" and x.get("name") == "Press me"
                       and x.get("ref")), None)
        field = next((x for x in nodes if x.get("role") == "textbox"
                      and x.get("name") == "Name field" and x.get("ref")), None)
        report("snapshot 标题正确", st == 200 and rc == 0 and snap.get("title") == "Talon CDP Verify",
               f"title={snap.get('title')!r} {call_error(snap, body) if rc != 0 else ''}")
        report("snapshot 找到按钮 ref", bool(button), f"ref={button.get('ref') if button else None}")
        report("snapshot 找到输入框 ref", bool(field), f"ref={field.get('ref') if field else None}")
        report("snapshot 文本带 ref", "[ref=" in (snap.get("text") or ""),
               f"{(snap.get('text') or '')[:60]!r}")
        report("snapshot 未截断（页面很小）", snap.get("truncated") is False, snap.get("truncated"))
        if not (button and field):
            return 1

        # ---------------------------------------------------------- 6 evaluate
        print("\n[6] evaluate")
        value, err = eval_value(base, token, nid, endpoint,
                                "document.getElementById('status').textContent")
        report("evaluate 读到初始页面状态", value == "idle", f"value={value!r} {err}")

        # ---------------------------------------------------------- 7 click
        print("\n[7] click（用 snapshot 的 ref）")
        st, rc, out, body = call_action(base, token, nid, {
            "op": "click", "endpoint": endpoint, "ref": button["ref"]})
        report("click 命中盒模型中心",
               st == 200 and rc == 0 and isinstance(out, dict) and out.get("ref") == button["ref"]
               and float(out.get("x") or 0) > 0 and float(out.get("y") or 0) > 0,
               f"ref={out.get('ref') if isinstance(out, dict) else None} "
               f"x={out.get('x') if isinstance(out, dict) else None} "
               f"y={out.get('y') if isinstance(out, dict) else None} {call_error(out, body) if rc != 0 else ''}")
        state_raw, err = eval_value(base, token, nid, endpoint,
                                    "JSON.stringify({clicks: window.__verify.clicks,"
                                    " trusted: window.__verify.trusted,"
                                    " status: document.getElementById('status').textContent})")
        try:
            state = json.loads(state_raw) if isinstance(state_raw, str) else {}
        except json.JSONDecodeError:
            state = {}
        report("click 后页面状态真的变",
               state.get("status") == "clicked" and state.get("clicks") == 1,
               f"{state} {err}")
        report("click 是 isTrusted 真实鼠标事件", state.get("trusted") is True, state.get("trusted"))

        # ---------------------------------------------------------- 8 type
        print("\n[8] type（用 snapshot 的 ref）")
        text = "talon 你好"
        st, rc, out, body = call_action(base, token, nid, {
            "op": "type", "endpoint": endpoint, "ref": str(field["ref"]), "text": text})
        report("type 返回 rune 长度",
               st == 200 and rc == 0 and isinstance(out, dict)
               and out.get("ref") == field["ref"] and out.get("text_len") == len(text),
               f"text_len={out.get('text_len') if isinstance(out, dict) else None} "
               f"want={len(text)} {call_error(out, body) if rc != 0 else ''}")
        typed_raw, err = eval_value(base, token, nid, endpoint,
                                    "JSON.stringify({value: document.getElementById('name').value,"
                                    " inputs: window.__verify.inputs})")
        try:
            typed = json.loads(typed_raw) if isinstance(typed_raw, str) else {}
        except json.JSONDecodeError:
            typed = {}
        report("type 后输入框真有值", typed.get("value") == text, f"value={typed.get('value')!r} {err}")
        report("type 触发 input 事件", (typed.get("inputs") or 0) >= 1, typed.get("inputs"))

        # ---------------------------------------------------------- 9 screenshot
        print("\n[9] screenshot")
        st, rc, out, body = call_action(base, token, nid, {"op": "screenshot", "endpoint": endpoint})
        data = out.get("data") if isinstance(out, dict) else None
        shot = b""
        if isinstance(data, str) and data:
            try:
                shot = base64.b64decode(data)
            except Exception:
                shot = b""
        report("screenshot 字节数 > 0", st == 200 and rc == 0 and len(shot) > 1000,
               f"{len(shot)} bytes fmt={out.get('format') if isinstance(out, dict) else None} "
               f"{call_error(out, body) if rc != 0 else ''}")
        report("screenshot 是 PNG", shot.startswith(b"\x89PNG\r\n\x1a\n"), shot[:8])

        # ---------------------------------------------------------- 10 cookies
        print("\n[10] cookies")
        st, rc, out, body = call_action(base, token, nid, {
            "op": "cookies", "endpoint": endpoint, "urls": [page_url]})
        jar = {c.get("name"): c for c in (out.get("cookies") or [])} if isinstance(out, dict) else {}
        report("cookies 读到普通 cookie",
               st == 200 and rc == 0 and jar.get("talon_verify", {}).get("value") == "ok",
               f"{sorted(jar)} {call_error(out, body) if rc != 0 else ''}")
        report("cookies 读到 httpOnly cookie",
               jar.get("talon_http_only", {}).get("httpOnly") is True,
               jar.get("talon_http_only"))

        # ---------------------------------------------------------- 11 pdf
        print("\n[11] pdf")
        st, rc, out, body = call_action(base, token, nid, {"op": "pdf", "endpoint": endpoint},
                                        timeout=60000)
        data = out.get("data") if isinstance(out, dict) else None
        pdf = b""
        if isinstance(data, str) and data:
            try:
                pdf = base64.b64decode(data)
            except Exception:
                pdf = b""
        report("pdf 字节数 > 0",
               st == 200 and rc == 0 and (out.get("bytes") or 0) > 0 and len(pdf) > 0,
               f"{len(pdf)} bytes ({out.get('bytes') if isinstance(out, dict) else None} 估算) "
               f"{call_error(out, body) if rc != 0 else ''}")
        report("pdf 是 %PDF", pdf.startswith(b"%PDF"), pdf[:8])

    finally:
        if server:
            try:
                server.shutdown()
                server.server_close()
            except Exception:
                pass
        if edge_proc:
            kill_tree(edge_proc.pid)
        if launch_pid:
            kill_tree(launch_pid)
        for p in reversed(procs):
            kill_tree(p.pid)
        time.sleep(1.5)
        if args.keep:
            print("[cleanup] 保留 " + root)
        else:
            gone = rmtree_retry(root)
            print("[cleanup] 已删除 " + root + " 存在=" + str(os.path.exists(root)) + " 目录已清=" + str(gone))
        closed = wait_for(lambda: True if not port_open(edge_port) else None, 10) if edge_proc else True
        print("[cleanup] Edge 端口已释放" if closed else "[cleanup] 警告：Edge 端口仍占用")

    ok = sum(1 for _, v in RESULTS if v)
    print(f"\n结果：{ok}/{len(RESULTS)} 通过")
    print("ALL PASS" if ok == len(RESULTS) else "FAILED: " + ", ".join(n for n, v in RESULTS if not v))
    return 0 if ok == len(RESULTS) else 1


if __name__ == "__main__":
    sys.exit(main())
