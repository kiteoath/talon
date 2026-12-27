"""Talon 插件 —— 通过 hub 在他机 / 本机执行命令。

hub 的管理 API 只绑 127.0.0.1:18790，插件在本机回环调用它。
令牌来源优先级：
  1. 环境变量 TALON_HUB_TOKEN
  2. TALON_DATA_DIR / 默认安装目录下的 config.toml 里的 node_token
"""
from __future__ import annotations

import base64
import json
import os
import time
import tomllib
import urllib.error
import urllib.request

DEFAULT_HUB = "http://127.0.0.1:18790"
CANDIDATE_DIRS = [
    r"C:\Programs\talon",
    os.path.expanduser(r"~\talon"),
]
SHOT_DIR = os.path.join(
    os.environ.get("HERMES_HOME", os.path.expanduser(r"~\AppData\Local\hermes")),
    "cache", "scratch", "talon-shots",
)


# ---------------------------------------------------------------- 基础
def _config():
    base = os.environ.get("TALON_HUB_URL", DEFAULT_HUB).rstrip("/")
    token = os.environ.get("TALON_HUB_TOKEN", "")
    if token:
        return base, token

    dirs = []
    env_dir = os.environ.get("TALON_DATA_DIR")
    if env_dir:
        dirs.append(env_dir)
    dirs.extend(CANDIDATE_DIRS)

    for d in dirs:
        try:
            with open(os.path.join(d, "config.toml"), "rb") as f:
                tok = tomllib.load(f).get("node_token")
            if isinstance(tok, str) and tok:
                return base, tok
        except Exception:
            continue
    return base, ""


def _call(method: str, path: str, body=None, timeout: float = 40.0) -> dict:
    base, token = _config()
    if not token:
        return {
            "ok": False,
            "error": f"没有 Talon hub 令牌。设置 TALON_HUB_TOKEN，或确认 hub 的 config.toml 在 {CANDIDATE_DIRS} 之一。",
        }
    data = json.dumps(body, ensure_ascii=False).encode("utf-8") if body is not None else None
    headers = {"Content-Type": "application/json", "Authorization": f"Bearer {token}"}
    req = urllib.request.Request(base + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            payload = r.read().decode("utf-8", "replace")
            return {"ok": True, "data": json.loads(payload) if payload else None}
    except urllib.error.HTTPError as e:
        payload = e.read().decode("utf-8", "replace")
        try:
            parsed = json.loads(payload)
        except Exception:
            parsed = payload
        return {"ok": False, "status": e.code, "error": parsed}
    except Exception as e:
        return {"ok": False, "error": f"{type(e).__name__}: {e}"}


def _json(obj) -> str:
    return json.dumps(obj, ensure_ascii=False)


def _invoke(host: str, action: str, params: dict, timeout_ms: int = 30000,
            session: str = "hermes") -> dict:
    """调用一个能力，并把 executor 打出来的 JSON 解开。

    shell.exec 的 stdout 是用户命令的原始文本，不是 Talon 的结果 JSON；
    不能对它做 JSON 解包，否则命令恰好打印 {"error": ...} 会被误判成
    工具失败。其余能力（fs.* / screen.snapshot）的 stdout 才是结果 JSON。
    """
    r = _call("POST", "/invoke", {
        "host": host,
        "action": action,
        "params": params,
        "session": session,
        "timeout_ms": timeout_ms,
    }, timeout=(timeout_ms / 1000) + 20)

    if not r.get("ok"):
        err = r.get("error")
        return {
            "success": False,
            "code": err.get("code") if isinstance(err, dict) else None,
            "error": err.get("message") if isinstance(err, dict) else err,
        }

    d = r.get("data") or {}
    raw = d.get("output") or ""
    payload = {}
    if action != "shell.exec":
        try:
            payload = json.loads(raw) if raw.strip()[:1] in ("{", "[") else {}
        except Exception:
            payload = {}

        # executor 把能力错误也写进了输出流（{"error": "..."}）
        if isinstance(payload, dict) and payload.get("error"):
            return {"success": False, "error": payload["error"], "exit_code": d.get("exit_code")}

    return {
        "success": bool(d.get("ok")),
        "exit_code": d.get("exit_code"),
        "duration_ms": d.get("duration_ms"),
        "result": payload if payload else raw,
    }


# ---------------------------------------------------------------- 工具
def _nodes(params, **kwargs):
    del kwargs
    r = _call("GET", "/nodes", timeout=10)
    if not r.get("ok"):
        return _json({"success": False, "error": r.get("error")})
    nodes = r["data"] or []
    slim = [
        {
            "id": n.get("id"),
            "name": n.get("name"),
            "status": n.get("status"),
            "online": n.get("online"),
            "platform": n.get("platform"),
            "tags": n.get("tags") or [],
            "caps": n.get("caps") or [],
        }
        for n in nodes
    ]
    return _json({"success": True, "count": len(slim), "nodes": slim})


def _exec(params, **kwargs):
    del kwargs
    host = (params.get("host") or "").strip()
    command = (params.get("command") or "").strip()
    if not host:
        return _json({"success": False, "error": "缺少 host。先调 talon_nodes 拿节点 id，或传 host='local'。"})
    if not command:
        return _json({"success": False, "error": "缺少 command。"})

    try:
        timeout_ms = int(params.get("timeout_ms") or 20000)
    except (TypeError, ValueError):
        return _json({"success": False, "error": "timeout_ms 必须是整数。"})
    session = str(params.get("session") or "hermes").strip() or "hermes"
    p = {"command": command, "timeout_ms": timeout_ms}
    if params.get("cwd"):
        p["cwd"] = params["cwd"]

    r = _invoke(host, "shell.exec", p, timeout_ms, session=session)
    raw = r.get("result")
    executed = r.get("exit_code") is not None
    if r.get("code") == "TIMEOUT":
        # 超时说明请求已经下发到节点，只是没有在 timeout_ms 内结束。
        executed = True
    executor_error = None
    # shell.exec 启动阶段失败（cwd 不存在、powershell 找不到）也会返回
    # 非零 exit_code，但命令并没有跑起来。executor 用 source=executor
    # 标记这类错误，和“命令跑了但退出码非零”区分开。
    if not r["success"] and isinstance(raw, str):
        text = raw.strip()
        if text.startswith("{"):
            try:
                obj = json.loads(text)
            except Exception:
                obj = None
            if isinstance(obj, dict) and obj.get("source") == "executor" and obj.get("error"):
                executor_error = obj["error"]
                executed = False

    out = {
        # success 表示命令以 0 退出；executed 表示命令确实在节点上启动了。
        # 非零退出时会有 success=false + executed=true，这不是传输失败。
        "success": r["success"],
        "executed": executed,
        "host": host,
        "exit_code": r.get("exit_code"),
        "duration_ms": r.get("duration_ms"),
        # shell.exec 的输出是纯文本，_invoke 把它放在 result 里
        "output": raw,
    }
    if not r["success"]:
        out["error"] = executor_error or r.get("error")
        out["code"] = r.get("code")
        if not out["error"]:
            code = r.get("exit_code")
            if code is not None and code != 0:
                out["error"] = f"命令返回非零退出码 {code}；output 是节点的输出（为空可能是启动失败）。"
            else:
                out["error"] = "命令未能在节点上执行，详见 code/exit_code。"
    return _json(out)


def _fs_list(params, **kwargs):
    del kwargs
    host = (params.get("host") or "").strip()
    path = (params.get("path") or "").strip()
    if not host or not path:
        return _json({"success": False, "error": "需要 host 和 path。"})
    r = _invoke(host, "fs.list", {"path": path})
    if not r["success"]:
        return _json(r)
    res = r.get("result") or {}
    entries = res.get("entries") or []
    head = entries[:200]  # 防止一次塞几千行给模型
    return _json({
        "success": True,
        "path": res.get("path"),
        "count": len(entries),
        # executor 在 2000 条时也会截断；两个截断都要让模型看见
        "truncated_list": bool(res.get("truncated")) or len(entries) > len(head),
        "entries": head,
    })


def _fs_read(params, **kwargs):
    del kwargs
    host = (params.get("host") or "").strip()
    path = (params.get("path") or "").strip()
    if not host or not path:
        return _json({"success": False, "error": "需要 host 和 path。"})

    p = {"path": path}
    try:
        if params.get("offset") is not None:
            p["offset"] = int(params["offset"])
        if params.get("limit") is not None:
            p["limit"] = int(params["limit"])
    except (TypeError, ValueError):
        return _json({"success": False, "error": "offset/limit 必须是整数。"})

    r = _invoke(host, "fs.read", p, 60000)
    if not r["success"]:
        return _json(r)

    res = r.get("result") or {}
    try:
        raw = base64.b64decode(res.get("data") or "")
    except Exception as e:
        return _json({"success": False, "error": f"base64 decode failed: {e}"})

    base_offset = res.get("offset") or 0
    meta = {
        "path": res.get("path"),
        "size": res.get("size"),
        "offset": res.get("offset"),
        "truncated": res.get("truncated"),
        "bytes": len(raw),
        "next_offset": base_offset + len(raw),
    }
    try:
        text = raw.decode("utf-8")
        return _json({"success": True, **meta, "encoding": "utf8", "content": text})
    except UnicodeDecodeError as e:
        # 一个 chunk 的边界可能正好切在多字节 UTF-8 字符中间。这时整块判成
        # binary 会让中文/emoji 文件看起来“不可读”，但直接 dump 真二进制又
        # 会把终端/模型上下文塞满。用 NUL 和替换字符比例做一个粗判别。
        text = raw.decode("utf-8", "replace")
        bad = text.count("\ufffd")
        if b"\x00" in raw or bad > max(16, len(text) // 50):
            return _json({
                "success": True, **meta,
                "encoding": "binary",
                "note": "非 UTF-8 内容，未返回正文；需要二进制可用 talon_exec 配合 certutil/base64。",
            })

        note = "读取边界切在多字节 UTF-8 字符中间；content 里的 U+FFFD 是替换字符。"
        if e.start >= len(raw) - 3:
            # 不完整的序列在块尾：把 next_offset 回退到它的起点，下一块
            # 会重新读到完整字符，不会丢字。
            meta["next_offset"] = base_offset + e.start
            note += " next_offset 已回退到该字符起点。"
        return _json({"success": True, **meta, "encoding": "utf8",
                      "content": text, "note": note})


def _fs_write(params, **kwargs):
    del kwargs
    host = (params.get("host") or "").strip()
    path = (params.get("path") or "").strip()
    if not host or not path:
        return _json({"success": False, "error": "需要 host 和 path。"})
    if params.get("content") is None:
        return _json({"success": False, "error": "缺少 content。"})
    if not isinstance(params["content"], str):
        return _json({"success": False, "error": "content 必须是字符串（二进制请用 base64 编码）。"})

    p = {
        "path": path,
        "content": params["content"],
        "encoding": params.get("encoding") or "utf8",
        "append": bool(params.get("append")),
        "mkdirs": bool(params.get("mkdirs", True)),
    }
    r = _invoke(host, "fs.write", p, 60000)
    r["host"] = host
    return _json(r)


def _screenshot(params, **kwargs):
    del kwargs
    host = (params.get("host") or "local").strip()
    p = {}
    fmt = (params.get("format") or "").strip().lower()
    if fmt:
        p["format"] = fmt
    max_width = params.get("max_width")
    if isinstance(max_width, int) and max_width > 0:
        p["max_width"] = max_width
    quality = params.get("quality")
    if isinstance(quality, int) and quality > 0:
        p["quality"] = quality
    r = _invoke(host, "screen.snapshot", p, 60000)
    if not r["success"]:
        return _json(r)

    res = r.get("result") or {}
    encoded = res.get("data")
    if not isinstance(encoded, str) or not encoded:
        return _json({"success": False, "error": "screen.snapshot 没有返回图像数据。"})
    try:
        image_bytes = base64.b64decode(encoded)
    except Exception as e:
        return _json({"success": False, "error": f"base64 decode failed: {e}"})

    fmt = (res.get("format") or "png").lower()
    ext = "jpg" if fmt == "jpeg" else "png"
    try:
        os.makedirs(SHOT_DIR, exist_ok=True)
        path = os.path.join(SHOT_DIR, f"shot-{time.time_ns()}.{ext}")
        with open(path, "wb") as f:
            f.write(image_bytes)
    except Exception as e:
        return _json({"success": False, "error": f"保存截图失败: {e}"})

    return _json({
        "success": True,
        "host": host,
        "width": res.get("width"),
        "height": res.get("height"),
        "format": fmt,
        "scaled": res.get("scaled"),
        "bytes": len(image_bytes),
        # 兼容旧调用方：默认 PNG 时 png_bytes 仍然存在。
        "png_bytes": len(image_bytes) if fmt == "png" else None,
        # 给本地路径，Hermes 可直接 vision_analyze 看这张图
        "path": path,
        "hint": f'用 vision_analyze(image_url="{path}") 查看画面',
    })


def _browser(params, **kwargs):
    """浏览器原语：连节点上已经开着的调试端口，按 DOM 操作页面。

    参数形状对齐 OpenClaw 的 browser action=... kind=... ref=...，
    内部映射到 Talon 的七个 op。不走屏幕坐标，所以分辨率、窗口遮挡、
    页面滚动位置都不影响。
    """
    del kwargs
    host = (params.get("host") or "local").strip()
    action = (params.get("action") or "").strip().lower()

    p: dict = {}
    endpoint = (params.get("endpoint") or "").strip()
    if endpoint:
        p["endpoint"] = endpoint
    target_id = (params.get("target_id") or "").strip()
    if target_id:
        p["target_id"] = target_id

    if action in ("tabs", "list"):
        p["op"] = "targets"
    elif action in ("open", "navigate"):
        url = (params.get("url") or "").strip()
        if not url:
            return _json({"success": False, "error": "action=open 需要 url。"})
        p["op"] = "navigate"
        p["url"] = url
    elif action == "snapshot":
        p["op"] = "snapshot"
        max_chars = params.get("max_chars")
        if isinstance(max_chars, int) and max_chars > 0:
            p["max_chars"] = max_chars
    elif action == "screenshot":
        p["op"] = "screenshot"
        fmt = (params.get("format") or "").strip().lower()
        if fmt:
            p["format"] = fmt
        quality = params.get("quality")
        if isinstance(quality, int) and quality > 0:
            p["quality"] = quality
    elif action == "evaluate":
        expression = params.get("expression") or ""
        if not str(expression).strip():
            return _json({"success": False, "error": "action=evaluate 需要 expression。"})
        p["op"] = "evaluate"
        p["expression"] = expression
    elif action == "act":
        kind = (params.get("kind") or "").strip().lower()
        if kind not in ("click", "type"):
            return _json({"success": False, "error": "action=act 需要 kind=click 或 kind=type。"})
        ref = params.get("ref")
        if ref is None or str(ref).strip() == "":
            return _json({"success": False,
                          "error": "action=act 需要 ref —— 先 snapshot，取 nodes[].ref。"})
        p["op"] = kind
        p["ref"] = str(ref).strip()
        if kind == "type":
            if params.get("text") is None:
                return _json({"success": False, "error": "kind=type 需要 text。"})
            p["text"] = str(params.get("text"))
    else:
        return _json({
            "success": False,
            "error": ("不认识的 action: %s；可用 tabs / open / navigate / snapshot / "
                      "screenshot / evaluate / act。" % (action or "(空)")),
        })

    r = _invoke(host, "browser.cdp", p, 60000)
    if not r["success"]:
        return _json(r)
    res = r.get("result") or {}

    # 截图落盘，方便直接交给 vision_analyze
    if p["op"] == "screenshot":
        encoded = res.get("data")
        if not isinstance(encoded, str) or not encoded:
            return _json({"success": False, "error": "browser.cdp 没有返回图像数据。"})
        try:
            image_bytes = base64.b64decode(encoded)
        except Exception as e:
            return _json({"success": False, "error": f"base64 decode failed: {e}"})
        fmt = (res.get("format") or p.get("format") or "png").lower()
        ext = "jpg" if fmt == "jpeg" else "png"
        try:
            os.makedirs(SHOT_DIR, exist_ok=True)
            path = os.path.join(SHOT_DIR, f"browser-{time.time_ns()}.{ext}")
            with open(path, "wb") as f:
                f.write(image_bytes)
        except Exception as e:
            return _json({"success": False, "error": f"保存截图失败: {e}"})
        return _json({
            "success": True,
            "host": host,
            "format": fmt,
            "bytes": len(image_bytes),
            "path": path,
            "hint": f'用 vision_analyze(image_url="{path}") 查看画面',
        })

    return _json({"success": True, "host": host, "result": res})


def _process(params, **kwargs):
    """后台进程托管：start / list / log / kill。"""
    del kwargs
    host = (params.get("host") or "").strip()
    op = (params.get("op") or "").strip().lower()
    if not host:
        return _json({"success": False, "error": "缺少 host。先调 talon_nodes。"})
    if op not in ("start", "list", "log", "kill"):
        return _json({"success": False, "error": "op 必须是 start / list / log / kill 之一。"})
    session = str(params.get("session") or "hermes").strip() or "hermes"

    p = {"session": session}
    if op == "start":
        command = (params.get("command") or "").strip()
        if not command:
            return _json({"success": False, "error": "start 需要 command。"})
        p["command"] = command
        if params.get("name"):
            p["name"] = str(params["name"])
        if params.get("cwd"):
            p["cwd"] = str(params["cwd"])
    else:
        process_id = (params.get("process_id") or "").strip()
        if op in ("log", "kill") and not process_id:
            return _json({"success": False, "error": f"{op} 需要 process_id。"})
        if process_id:
            p["process_id"] = process_id
        if op == "log":
            try:
                p["offset"] = int(params.get("offset") or 0)
            except (TypeError, ValueError):
                return _json({"success": False, "error": "offset 必须是整数。"})

    r = _invoke(host, f"process.{op}", p, 30000, session=session)
    if not r.get("success"):
        return _json(r)
    out = {"success": True, "host": host, "op": op, "result": r.get("result")}
    res = r.get("result") or {}
    if op == "log" and isinstance(res, dict):
        out["next_offset"] = res.get("next_offset")
        out["running"] = res.get("running")
    if op == "start" and isinstance(res, dict):
        out["process_id"] = res.get("process_id")
        out["pid"] = res.get("pid")
    return _json(out)


def _computer(params, **kwargs):
    """桌面操作：click / type / key / scroll / drag。"""
    del kwargs
    host = (params.get("host") or "").strip()
    action = (params.get("action") or "").strip().lower()
    if not host:
        return _json({"success": False, "error": "缺少 host。"})
    if action not in ("click", "type", "key", "scroll", "drag"):
        return _json({"success": False, "error": "action 必须是 click / type / key / scroll / drag。"})

    p = {"action": action}
    for key in ("x", "y", "count", "delta", "from_x", "from_y", "to_x", "to_y", "duration_ms"):
        if params.get(key) is not None:
            p[key] = params[key]
    for key in ("button", "text", "keys", "lease_id"):
        if params.get(key):
            p[key] = str(params[key])

    if action == "click" and (p.get("x") is None or p.get("y") is None):
        return _json({"success": False, "error": "click 需要 x 和 y（虚拟桌面绝对坐标）。"})
    if action == "drag" and any(p.get(k) is None for k in ("from_x", "from_y", "to_x", "to_y")):
        return _json({"success": False, "error": "drag 需要 from_x / from_y / to_x / to_y。"})

    session = str(params.get("session") or "hermes").strip() or "hermes"
    r = _invoke(host, "computer.act", p, 30000, session=session)
    if not r.get("success"):
        return _json(r)
    return _json({"success": True, "host": host, "action": action, "result": r.get("result")})


def _notify(params, **kwargs):
    """在节点上弹一条系统通知。"""
    del kwargs
    host = (params.get("host") or "").strip()
    title = (params.get("title") or "").strip()
    body = (params.get("body") or "").strip()
    if not host:
        return _json({"success": False, "error": "缺少 host。"})
    if not title or not body:
        return _json({"success": False, "error": "title 和 body 都必须提供。"})

    p = {"title": title, "body": body}
    if params.get("sound") is not None:
        p["sound"] = bool(params["sound"])
    if params.get("duration"):
        p["duration"] = str(params["duration"])

    session = str(params.get("session") or "hermes").strip() or "hermes"
    r = _invoke(host, "notify", p, 15000, session=session)
    if not r.get("success"):
        return _json(r)
    return _json({"success": True, "host": host, "result": r.get("result")})


TOOLS = [
    {
        "name": "talon_nodes",
        "description": (
            "列出 Talon 里所有节点及其在线状态、标签、声明的能力。"
            "在执行远程命令前先用它确认目标节点 id；host='local' 表示 hub 所在的这台机器。"
        ),
        "parameters": {"type": "object", "properties": {}, "required": []},
        "handler": _nodes,
        "toolset": "talon",
    },
    {
        "name": "talon_exec",
        "description": (
            "在一台 Talon 节点上执行 shell 命令并返回输出。"
            "host 用 talon_nodes 返回的 id，或用 'local' 表示 hub 所在机器。"
            "Windows 节点走 PowerShell，Linux 节点走 bash。"
            "返回里 success 表示退出码为 0；executed 表示命令确实在节点上启动。"
            "命令非零退出时是 success=false、executed=true，output 仍然有效。"
            "适合需要在别的机器上查状态、跑命令的场景；服务器本机的日常操作用 terminal 工具更直接。"
        ),
        "parameters": {
            "type": "object",
            "properties": {
                "host": {"type": "string", "description": "节点 id，或 'local'"},
                "command": {"type": "string", "description": "要执行的命令"},
                "cwd": {"type": "string", "description": "工作目录（可选）"},
                "timeout_ms": {"type": "integer", "description": "超时毫秒，默认 20000"},
                "session": {"type": "string", "description": "调用来源标识，用于审计，默认 hermes"},
            },
            "required": ["host", "command"],
        },
        "handler": _exec,
        "toolset": "talon",
    },
    {
        "name": "talon_fs_list",
        "description": (
            "列出远端节点上某个目录的内容（名称、大小、是否目录、修改时间）。"
            "路径不做根目录限制：node 进程有权限的任意目录都可访问。只对受信节点使用。"
        ),
        "parameters": {
            "type": "object",
            "properties": {
                "host": {"type": "string", "description": "节点 id 或 'local'"},
                "path": {"type": "string", "description": "绝对路径"},
            },
            "required": ["host", "path"],
        },
        "handler": _fs_list,
        "toolset": "talon",
    },
    {
        "name": "talon_fs_read",
        "description": (
            "读取远端节点上的文件。默认只读前 512 KB，大文件用 offset 分段读。"
            "offset 是字节偏移，不是字符；UTF-8 文件可能被切在多字节字符中间，"
            "继续读请用返回的 next_offset。文本直接返回正文；二进制返回长度提示。"
            "路径不做根目录限制：node 进程有权限的任意文件都可读。只对受信节点使用。"
        ),
        "parameters": {
            "type": "object",
            "properties": {
                "host": {"type": "string", "description": "节点 id 或 'local'"},
                "path": {"type": "string", "description": "绝对路径"},
                "offset": {"type": "integer", "description": "字节偏移，默认 0"},
                "limit": {"type": "integer", "description": "最多读多少字节，默认 524288，上限 4 MiB"},
            },
            "required": ["host", "path"],
        },
        "handler": _fs_read,
        "toolset": "talon",
    },
    {
        "name": "talon_fs_write",
        "description": (
            "在远端节点上写文件。单次上限 3 MiB；更大的内容用 append=true 分块续写。"
            "encoding 支持 utf8（默认）和 base64（写二进制）。"
            "内容里大量控制字符会让 JSON 转义膨胀到超过 hub 请求体上限，"
            "这种情况改用 encoding=base64 传。"
            "append=true 时文件不存在会被创建；mkdirs 只控制是否创建父目录（默认 true），"
            "所以分块续写的第一块也可以直接用 append=true。"
            "路径不做根目录限制：node 进程有权限的任意路径都可写。只对受信节点使用。"
        ),
        "parameters": {
            "type": "object",
            "properties": {
                "host": {"type": "string", "description": "节点 id 或 'local'"},
                "path": {"type": "string", "description": "绝对路径"},
                "content": {"type": "string", "description": "文件内容"},
                "encoding": {"type": "string", "description": "utf8（默认）或 base64"},
                "append": {"type": "boolean", "description": "追加而不是覆盖"},
                "mkdirs": {"type": "boolean", "description": "自动创建父目录，默认 true"},
            },
            "required": ["host", "path", "content"],
        },
        "handler": _fs_write,
        "toolset": "talon",
    },
    {
        "name": "talon_screenshot",
        "description": (
            "截取远端 Windows 节点的当前屏幕，存成本地图片并返回路径。"
            "默认 PNG 原始尺寸；弱网下建议 format='jpeg', max_width=1280, quality=80。"
            "返回的 path 可以直接交给 vision_analyze 查看画面。"
            "仅 Windows 节点支持；Session 0 或锁屏会报错。"
        ),
        "parameters": {
            "type": "object",
            "properties": {
                "host": {"type": "string", "description": "节点 id，默认 'local'"},
                "format": {
                    "type": "string",
                    "enum": ["png", "jpeg"],
                    "description": "图片格式，默认 png；jpeg 体积更小，适合弱网",
                },
                "max_width": {
                    "type": "integer",
                    "description": "等比缩放到这个宽度；0 或不传 = 原始尺寸",
                },
                "quality": {
                    "type": "integer",
                    "description": "jpeg 质量 1-100，默认 80；仅 jpeg 生效",
                },
            },
            "required": [],
        },
        "handler": _screenshot,
        "toolset": "talon",
    },
    {
        "name": "talon_browser",
        "description": (
            "在节点的浏览器里按 DOM 操作页面：连节点上已经开着的调试端口"
            "（Edge/Chrome 加 --remote-debugging-port 启动），不走屏幕坐标，"
            "所以分辨率、窗口遮挡、页面滚动位置都不影响，也能复用已登录态。"
            "action：tabs（列标签页）/ open、navigate（跳转）/ snapshot（取 AX 树和可点的 ref）/ "
            "screenshot（截图存本地并返回 path）/ evaluate（跑 JS）/ "
            "act（kind=click 或 type，配 ref）。"
            "典型用法：先 snapshot 拿 nodes[].ref，再 act kind=click ref=<那个值>。"
            "节点上没有开调试端口会返回 CDP_UNREACHABLE。"
        ),
        "parameters": {
            "type": "object",
            "properties": {
                "host": {"type": "string", "description": "节点 id，默认 'local'"},
                "action": {
                    "type": "string",
                    "enum": ["tabs", "list", "open", "navigate", "snapshot",
                             "screenshot", "evaluate", "act"],
                    "description": "要做的动作",
                },
                "url": {"type": "string", "description": "open / navigate 的地址"},
                "expression": {"type": "string", "description": "evaluate 的 JS 表达式"},
                "kind": {"type": "string", "enum": ["click", "type"],
                         "description": "act 的子动作"},
                "ref": {"type": "string",
                        "description": "act 的目标元素，来自 snapshot 的 nodes[].ref"},
                "text": {"type": "string", "description": "kind=type 时要输入的文本"},
                "endpoint": {"type": "string",
                             "description": "调试端口，默认 http://127.0.0.1:9222"},
                "target_id": {"type": "string",
                              "description": "标签页 id，默认第一个 page"},
                "format": {"type": "string", "enum": ["png", "jpeg"],
                           "description": "截图格式，默认 png"},
                "quality": {"type": "integer", "description": "jpeg 质量 1-100"},
                "max_chars": {"type": "integer",
                              "description": "snapshot 文本树的截断长度，默认 8000"},
            },
            "required": ["action"],
        },
        "handler": _browser,
        "toolset": "talon",
    },
    {
        "name": "talon_process",
        "description": (
            "在节点上托管后台进程：start 起一个长跑进程并立刻返回 process_id；"
            "list 列出同 session 的进程；log 按 offset 增量拉输出；kill 结束进程树。"
            "适合跑长时间任务、守护脚本、需要事后看日志的命令，不占用 talon_exec 的同步等待。"
            "process_id 只在 node 进程存活期间有效，node 重启后失效。"
        ),
        "parameters": {
            "type": "object",
            "properties": {
                "host": {"type": "string", "description": "节点 id 或 'local'"},
                "op": {
                    "type": "string",
                    "enum": ["start", "list", "log", "kill"],
                    "description": "操作类型",
                },
                "command": {"type": "string", "description": "op=start 时要跑的命令"},
                "name": {"type": "string", "description": "op=start 时的可读标签"},
                "cwd": {"type": "string", "description": "op=start 时的工作目录"},
                "process_id": {"type": "string", "description": "op=log/kill 时的进程 id"},
                "offset": {"type": "integer", "description": "op=log 时的字节游标，用上次返回的 next_offset"},
                "session": {"type": "string", "description": "隔离标识，默认 hermes"},
            },
            "required": ["host", "op"],
        },
        "handler": _process,
        "toolset": "talon",
    },
    {
        "name": "talon_computer",
        "description": (
            "在节点上操作鼠标键盘：click / type / key / scroll / drag。"
            "坐标是虚拟桌面的绝对坐标（与 talon_screenshot 的画面一致）。"
            "type 支持中文（走 SendInput 的 Unicode 通道）。key 用 '+' 组合，如 ctrl+shift+esc、alt+f4。"
            "锁屏或无输入桌面会返回 DESKTOP_LOCKED，不会假装成功。"
            "屏幕被其他 session 持租约时会返回 LEASE_HELD。"
        ),
        "parameters": {
            "type": "object",
            "properties": {
                "host": {"type": "string", "description": "节点 id 或 'local'"},
                "action": {
                    "type": "string",
                    "enum": ["click", "type", "key", "scroll", "drag"],
                },
                "x": {"type": "integer", "description": "click/scroll 的屏幕 x"},
                "y": {"type": "integer", "description": "click/scroll 的屏幕 y"},
                "button": {"type": "string", "description": "left（默认）/ right / middle"},
                "count": {"type": "integer", "description": "点击次数，1 或 2"},
                "text": {"type": "string", "description": "action=type 时输入的文字"},
                "keys": {"type": "string", "description": "action=key 时的组合键，如 ctrl+a"},
                "delta": {"type": "integer", "description": "滚轮格数，正数向上、负数向下"},
                "from_x": {"type": "integer", "description": "drag 起点 x"},
                "from_y": {"type": "integer", "description": "drag 起点 y"},
                "to_x": {"type": "integer", "description": "drag 终点 x"},
                "to_y": {"type": "integer", "description": "drag 终点 y"},
                "duration_ms": {"type": "integer", "description": "drag 持续时间，默认 300"},
                "lease_id": {"type": "string", "description": "可选：持有中的屏幕租约 id"},
                "session": {"type": "string", "description": "调用来源标识，默认 hermes"},
            },
            "required": ["host", "action"],
        },
        "handler": _computer,
        "toolset": "talon",
    },
    {
        "name": "talon_notify",
        "description": (
            "在节点上弹一条系统通知（托盘气泡 / toast）。"
            "适合告知用户任务完成、需要确认、或长任务的关键节点。"
            "无可用通知通道（没有桌面外壳）时返回 NOTIFY_UNAVAILABLE。"
        ),
        "parameters": {
            "type": "object",
            "properties": {
                "host": {"type": "string", "description": "节点 id 或 'local'"},
                "title": {"type": "string", "description": "标题，最长 64 字符"},
                "body": {"type": "string", "description": "正文，最长 256 字符"},
                "sound": {"type": "boolean", "description": "是否提示音，默认 true"},
                "duration": {"type": "string", "enum": ["short", "long"], "description": "显示时长"},
                "session": {"type": "string", "description": "调用来源标识，默认 hermes"},
            },
            "required": ["host", "title", "body"],
        },
        "handler": _notify,
        "toolset": "talon",
    },
]


def register(ctx):
    for t in TOOLS:
        ctx.register_tool(
            name=t["name"],
            toolset=t["toolset"],
            schema={
                "name": t["name"],
                "description": t["description"],
                "parameters": t["parameters"],
            },
            handler=t["handler"],
        )