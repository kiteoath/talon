"""Talon 桌面插件后端 —— 把 /api/plugins/talon/* 的请求代理到本机 hub 的管理 API。

这个文件是 Hermes 的**插件后端**（位置由框架固定为 <plugin>/dashboard/plugin_api.py），
为 desktop/plugin.js 提供 ctx.rest 通道，不渲染任何界面。

安全说明（重要）
----------------
Hermes 挂载插件路由时只加了 ``_plugin_route_secret_scope`` 依赖，**不带会话认证**
（见 ``hermes_cli/web_server_dashboard.py::_mount_one_plugin_api``）。默认假设是
服务只绑 localhost；一旦通过反代暴露到公网，插件后端就公开可达。

所以这里在 router 级别自己挂 ``_require_session``：校验
``X-Hermes-Session-Token`` 头（或 legacy ``Authorization: Bearer``），
与 dashboard 本体同一套判定。没通过直接 401，一个字节都不给。
"""

from __future__ import annotations

import json
import os
import tomllib
import urllib.error
import urllib.request
from typing import Any, Optional

from fastapi import APIRouter, Depends, HTTPException, Request
from pydantic import BaseModel, Field

HUB = os.environ.get("TALON_HUB_URL", "http://127.0.0.1:18790").rstrip("/")
# 安装脚本的托管地址：配对弹窗里的「一行装」命令从这里拼。桌面插件不能靠
# window.location.origin（Electron 里不是 HTTP origin），所以由后端给。
INSTALL_BASE = os.environ.get("TALON_INSTALL_BASE", "https://dashboard.kites.zone").rstrip("/")
CANDIDATE_DIRS = [
    r"C:\Programs\talon",
    os.path.expanduser(r"~\talon"),
    "/opt/talon",
    "/usr/local/talon",
]


# ---------------------------------------------------------------- 凭据
def _data_dirs() -> list[str]:
    dirs = []
    env = os.environ.get("TALON_DATA_DIR")
    if env:
        dirs.append(env)
    dirs.extend(CANDIDATE_DIRS)
    return dirs


def hub_token() -> str:
    tok = os.environ.get("TALON_HUB_TOKEN", "")
    if tok:
        return tok
    for d in _data_dirs():
        try:
            with open(os.path.join(d, "config.toml"), "rb") as f:
                t = tomllib.load(f).get("node_token")
            if isinstance(t, str) and t:
                return t
        except Exception:
            continue
    return ""


# ---------------------------------------------------------------- 认证
def _require_session(request: Request) -> None:
    """Authorize a plugin API request.

    Two deployment shapes exist and they authenticate differently:

    * **Gated** (``app.state.auth_required`` — OAuth/cookie login, what
      ``dashboard.kites.zone`` runs): the SPA never receives a session token;
      ``gated_auth_middleware`` has already verified the cookie and set
      ``request.state.session`` before the router runs. Requiring the header
      token here would 401 every request.
    * **Loopback** (no auth gate): the middleware is inert, so the plugin must
      check the SPA-injected token itself or the route is world-readable.

    So: trust the gate when it is engaged, and fall back to the token only when
    it is not. Either way a request that reaches a plugin route under the gate
    has already been authenticated.
    """
    if getattr(request.app.state, "auth_required", False):
        return
    if getattr(request.state, "session", None) is not None:
        return

    from hermes_cli.web_server import _has_valid_session_token

    if _has_valid_session_token(request):
        return
    raise HTTPException(status_code=401, detail="unauthorized")


router = APIRouter(dependencies=[Depends(_require_session)])


# ---------------------------------------------------------------- 转发
def _hub(method: str, path: str, body: Any = None, timeout: float = 30.0) -> Any:
    token = hub_token()
    if not token:
        raise HTTPException(
            status_code=503,
            detail=f"找不到 Talon hub 令牌：请确认 hub 的 config.toml 在 {_data_dirs()} 之一，或设置 TALON_HUB_TOKEN。",
        )
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(
        HUB + path,
        data=data,
        headers={"Content-Type": "application/json", "Authorization": f"Bearer {token}"},
        method=method,
    )
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            payload = r.read().decode("utf-8", "replace")
            return json.loads(payload) if payload else None
    except urllib.error.HTTPError as e:
        payload = e.read().decode("utf-8", "replace")
        try:
            detail = json.loads(payload)
        except Exception:
            detail = payload
        raise HTTPException(status_code=e.code, detail=detail)
    except urllib.error.URLError as e:
        raise HTTPException(status_code=503, detail=f"hub 不可达（{HUB}）：{e.reason}")


# ---------------------------------------------------------------- 模型
class InvokeBody(BaseModel):
    host: str
    action: str = "shell.exec"
    params: dict = Field(default_factory=dict)
    session: str = "dashboard"
    timeout_ms: int = 30000


# ---------------------------------------------------------------- 路由
@router.get("/health")
async def health() -> dict:
    """hub 是否活着。不可达时返回 ok=false 而不是 5xx，前端好渲染。"""
    try:
        info = _hub("GET", "/health", timeout=5)
        return {"ok": True, "hub": info, "url": HUB}
    except HTTPException as e:
        return {"ok": False, "error": e.detail, "url": HUB}


@router.get("/nodes")
async def nodes() -> dict:
    try:
        return {"ok": True, "nodes": _hub("GET", "/nodes", timeout=10) or []}
    except HTTPException as e:
        return {"ok": False, "error": e.detail, "nodes": []}


@router.post("/nodes/{node_id}/approve")
async def approve(node_id: str) -> dict:
    return {"ok": True, "result": _hub("POST", f"/nodes/{node_id}/approve", {})}


@router.post("/pair/code")
async def pair_code(body: dict | None = None) -> dict:
    """生成一次性配对码（10 分钟有效、只能用一次）。

    hub 侧是 POST /pair/code，回 ``{"code": "XXXX-XXXX", "expires_at": <unix 秒>}``。
    这里只做转发，令牌由 _hub 统一注入；可选 name 给码打标签，方便事后对账。
    """
    payload: dict = {}
    if isinstance(body, dict):
        name = body.get("name")
        if isinstance(name, str) and name.strip():
            payload["name"] = name.strip()[:64]
    try:
        return {"ok": True, "code": _hub("POST", "/pair/code", payload, timeout=10)}
    except HTTPException as e:
        if e.status_code == 404:
            return {"ok": False, "error": "hub 不支持配对码接口（版本较旧）"}
        raise


@router.post("/nodes/{node_id}/reject")
async def reject(node_id: str) -> dict:
    try:
        return {"ok": True, "result": _hub("POST", f"/nodes/{node_id}/reject", {})}
    except HTTPException as e:
        # 老版本 hub 可能没有 reject，把 404 讲清楚
        if e.status_code == 404:
            return {"ok": False, "error": "hub 不支持拒绝接口（版本较旧）"}
        raise


@router.delete("/nodes/{node_id}")
async def remove_node(node_id: str) -> dict:
    """彻底移除一个节点：断开连接、删除记录与审批状态。

    内置的 ``local`` 节点 hub 会拒绝（403），这里原样透传。
    被移除的节点若仍在运行，会自动重连并以「待批准」重新出现。
    """
    try:
        return {"ok": True, "result": _hub("DELETE", f"/nodes/{node_id}")}
    except HTTPException as e:
        detail = e.detail
        msg = detail.get("message") if isinstance(detail, dict) else detail
        return {"ok": False, "error": msg or "移除失败", "status": e.status_code}


@router.post("/invoke")
async def invoke(body: InvokeBody) -> dict:
    payload = {
        "host": body.host,
        "action": body.action,
        "params": body.params,
        "session": body.session,
        "timeout_ms": body.timeout_ms,
    }
    try:
        return {"ok": True, "result": _hub("POST", "/invoke", payload, timeout=(body.timeout_ms / 1000) + 20)}
    except HTTPException as e:
        return {"ok": False, "error": e.detail}


@router.post("/admin/token/reset")
async def reset_token() -> dict:
    return {"ok": True, "result": _hub("POST", "/admin/token/reset", {})}


@router.get("/config")
async def config() -> dict:
    """给前端显示 hub 地址和令牌来源（不返回令牌本身）。"""
    return {
        "hub": HUB,
        "has_token": bool(hub_token()),
        "data_dirs": _data_dirs(),
        "install_base": INSTALL_BASE,
    }