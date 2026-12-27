/**
 * Talon — Hermes Desktop 插件（Desktop Plugin SDK）
 *
 * 贡献面：一个整页（/talon）、一条侧边栏入口、一个状态栏条目。
 * 功能：hub 状态、节点表、批准/拒绝/移除、配对码、远端执行。
 *
 * 约束（磁盘插件，不编译、不打包）：
 *   - 只能 import '@hermes/plugin-sdk' / 'react' / 'react/jsx-runtime'
 *   - 没有 JSX，一律 jsx() / jsxs()
 *   - 数据走 ctx.rest('/nodes')，相对本插件自己的后端命名空间 /api/plugins/talon
 */

import {
  ConfirmDialog,
  host,
  ROUTES_AREA,
  SIDEBAR_NAV_AREA,
  STATUSBAR_AREAS
} from '@hermes/plugin-sdk'
import { useCallback, useEffect, useRef, useState } from 'react'
import { jsx as __jsx, jsxs as __jsxs } from 'react/jsx-runtime'

/**
 * React 的 jsx(type, props, key) —— 第三个参数是 **key**，不是 children。
 * 这里包一层，让第三个参数就是 children；列表 key 仍走 props.key（React 19
 * 会把它取走并从 props 里剔除）。props 为 null 也兜住：React 19 生产版
 * 直接读 config.key，传 null 会抛 Cannot read properties of null。
 */
const jsx = (type, props, children) =>
  __jsx(type, children === undefined ? props || {} : Object.assign({}, props || {}, { children }))
const jsxs = (type, props, children) =>
  __jsxs(type, children === undefined ? props || {} : Object.assign({}, props || {}, { children }))

const ID = 'talon'
const PAGE_PATH = '/talon'
const POLL_MS = 5000
/** 安装脚本的静态托管域名（后端 /config 的 install_base 优先，这只是兜底）。 */
const INSTALL_BASE_FALLBACK = 'https://dashboard.kites.zone'

/**
 * 磁盘插件不会被 Tailwind 扫到，布局样式只能自己带。
 * 颜色一律用宿主的 --ui-* 变量（暗色/琥珀主题都能跟着走），不写死底色。
 */
const CSS = `
.tal-dot{display:inline-block;width:7px;height:7px;border-radius:50%;flex-shrink:0}
.tal-dot--online{background:#3fb950}
.tal-dot--pending{background:#d29922}
.tal-dot--offline{background:var(--ui-text-quaternary,#6b7280)}
.tal-dot--error{background:var(--dt-destructive,#f85149)}
.tal-page{display:flex;flex-direction:column;height:100%;min-height:0;padding:14px 16px;gap:10px;font-size:13px;color:var(--ui-text-primary,inherit);overflow:hidden}
.tal-bar{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap}
.tal-bar__left{display:flex;align-items:center;gap:8px;min-width:0}
.tal-bar__title{font-weight:600}
.tal-bar__url{font-family:var(--font-mono,monospace);font-size:11px;color:var(--ui-text-tertiary);overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.tal-bar__meta{font-size:11px;color:var(--ui-text-quaternary)}
.tal-bar__right{display:flex;align-items:center;gap:6px;flex-shrink:0}
.tal-summary{display:flex;align-items:center;gap:14px;font-size:12px;color:var(--ui-text-secondary);border-bottom:1px solid var(--ui-stroke-secondary,#3333);padding-bottom:8px}
.tal-summary__warn{color:#d29922}
.tal-body{flex:1;display:grid;grid-template-columns:minmax(220px,290px) 1fr;gap:12px;min-height:0}
.tal-list{display:flex;flex-direction:column;gap:6px;overflow-y:auto;padding-right:2px}
.tal-card{display:flex;flex-direction:column;gap:6px;padding:9px 10px;border-radius:8px;background:var(--ui-bg-quaternary,#ffffff0a);box-shadow:inset 0 0 0 1px var(--ui-stroke-secondary,#ffffff14);cursor:pointer;text-align:left;border:0;color:inherit;font:inherit}
.tal-card:hover{background:var(--chrome-action-hover,#ffffff12)}
.tal-card[data-selected=true]{box-shadow:inset 0 0 0 1.5px var(--ui-accent,#4c8dff)}
.tal-card[data-pending=true]{box-shadow:inset 0 0 0 1px color-mix(in srgb,#d29922 45%,transparent)}
.tal-card__top{display:flex;align-items:center;gap:7px}
.tal-card__name{font-weight:600;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;flex:1;min-width:0}
.tal-card__status{font-size:11px;color:var(--ui-text-tertiary);flex-shrink:0}
.tal-card__meta{display:flex;align-items:center;gap:4px;flex-wrap:wrap}
.tal-card__caps{display:flex;align-items:center;gap:4px;flex-wrap:wrap}
.tal-card__actions{display:flex;gap:6px;margin-top:2px}
.tal-tag{font-size:10.5px;padding:1px 6px;border-radius:999px;background:var(--ui-bg-quaternary,#ffffff0f);color:var(--ui-text-secondary);box-shadow:inset 0 0 0 1px var(--ui-stroke-secondary,#ffffff12)}
.tal-tag--platform{color:var(--ui-accent)}
.tal-cap{font-family:var(--font-mono,monospace);font-size:10.5px;padding:1px 5px;border-radius:4px;background:var(--ui-bg-quaternary,#ffffff0f);color:var(--ui-text-tertiary)}
.tal-cap--lg{font-size:11.5px;padding:2px 7px}
.tal-caps{display:flex;flex-wrap:wrap;gap:5px}
.tal-detail{overflow-y:auto;padding:2px 4px 4px 2px;display:flex;flex-direction:column;gap:10px;min-height:0}
.tal-detail__head{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.tal-detail__name{font-size:15px;font-weight:650;margin:0}
.tal-kv{display:grid;grid-template-columns:88px 1fr;gap:4px 10px;margin:0;font-size:12px}
.tal-kv dt{color:var(--ui-text-tertiary)}
.tal-mono{font-family:var(--font-mono,monospace);font-size:11.5px;color:var(--ui-text-secondary)}
.tal-kv dd{margin:0;color:var(--ui-text-secondary);min-width:0;overflow-wrap:anywhere}
.tal-h3{font-size:12px;font-weight:600;color:var(--ui-text-secondary);margin:2px 0 0;text-transform:none}
.tal-muted{color:var(--ui-text-tertiary);font-size:12px}
.tal-banner{padding:7px 10px;border-radius:6px;background:color-mix(in srgb,var(--dt-destructive,#f85149) 12%,transparent);color:var(--dt-destructive,#f85149);font-size:12px;overflow-wrap:anywhere}
.tal-empty{color:var(--ui-text-tertiary);font-size:12px;padding:10px 0}
.tal-run{display:flex;flex-direction:column;gap:7px}
.tal-run__label{font-size:12px;color:var(--ui-text-tertiary)}
.tal-run__row{display:flex;align-items:center;gap:6px;flex-wrap:wrap}
.tal-input{width:100%;box-sizing:border-box;font-family:var(--font-mono,monospace);font-size:12px;line-height:1.5;padding:7px 9px;border-radius:6px;background:var(--ui-bg-quaternary,#ffffff08);color:var(--ui-text-primary,inherit);border:0;box-shadow:inset 0 0 0 1px var(--ui-stroke-secondary,#ffffff1f);resize:vertical;outline:none}
.tal-input:focus{box-shadow:inset 0 0 0 1.5px var(--ui-accent,#4c8dff)}
.tal-out{border-radius:6px;background:var(--ui-bg-quaternary,#ffffff08);box-shadow:inset 0 0 0 1px var(--ui-stroke-secondary,#ffffff14);overflow:hidden}
.tal-out__head{display:flex;gap:12px;padding:5px 9px;font-size:11px;color:var(--ui-text-tertiary);border-bottom:1px solid var(--ui-stroke-secondary,#ffffff12)}
.tal-out__body{margin:0;padding:9px;max-height:340px;overflow:auto;font-family:var(--font-mono,monospace);font-size:11.5px;line-height:1.55;white-space:pre-wrap;overflow-wrap:anywhere;color:var(--ui-text-secondary)}
.tal-out--err{padding:8px 10px;color:var(--dt-destructive,#f85149);font-size:12px;overflow-wrap:anywhere}
.tal-danger{display:flex;align-items:center;justify-content:space-between;gap:10px;margin-top:auto;padding-top:10px;border-top:1px solid var(--ui-stroke-secondary,#ffffff12)}
.tal-danger__text{font-size:11px;color:var(--ui-text-quaternary);max-width:70%}
.tal-btn{display:inline-flex;align-items:center;justify-content:center;gap:5px;height:26px;padding:0 10px;border-radius:5px;border:0;background:var(--ui-bg-quaternary,#ffffff10);color:var(--ui-text-primary,inherit);font:inherit;font-size:12px;cursor:pointer;white-space:nowrap}
.tal-btn:hover:not(:disabled){background:var(--chrome-action-hover,#ffffff18)}
.tal-btn:disabled{opacity:.5;cursor:default}
.tal-btn--primary{background:var(--ui-accent,#4c8dff);color:#fff}
.tal-btn--primary:hover:not(:disabled){background:var(--ui-accent,#4c8dff);filter:brightness(1.08)}
.tal-btn--danger{background:color-mix(in srgb,var(--dt-destructive,#f85149) 18%,transparent);color:var(--dt-destructive,#f85149)}
.tal-btn--ghost{background:transparent;color:var(--ui-text-tertiary)}
.tal-btn--ghost:hover:not(:disabled){background:var(--chrome-action-hover,#ffffff12);color:var(--ui-text-secondary)}
.tal-modal{position:fixed;inset:0;z-index:60;display:flex;align-items:center;justify-content:center;background:rgba(0,0,0,.45);padding:24px}
.tal-modal__box{width:min(560px,100%);max-height:100%;overflow:auto;border-radius:10px;background:var(--ui-bg-primary,#1b1b1f);box-shadow:0 18px 40px rgba(0,0,0,.5),inset 0 0 0 1px var(--ui-stroke-secondary,#ffffff1f);padding:16px}
.tal-modal__head{display:flex;align-items:center;justify-content:space-between;gap:10px;margin-bottom:6px}
.tal-modal__head h3{margin:0;font-size:14px;font-weight:600}
.tal-modal__x{border:0;background:transparent;color:var(--ui-text-tertiary);font-size:18px;line-height:1;cursor:pointer;padding:2px 6px;border-radius:4px}
.tal-modal__x:hover{background:var(--chrome-action-hover,#ffffff12);color:var(--ui-text-primary)}
.tal-modal__hint{font-size:12px;color:var(--ui-text-tertiary);margin:0 0 10px;line-height:1.5}
.tal-modal__foot{display:flex;justify-content:flex-end;gap:8px;margin-top:12px}
.tal-modal__loading{font-size:12px;color:var(--ui-text-tertiary);padding:14px 0}
.tal-pair{display:flex;flex-direction:column;align-items:center;gap:3px;padding:12px;border-radius:8px;background:var(--ui-bg-quaternary,#ffffff0a);margin-bottom:10px}
.tal-pair__code{font-family:var(--font-mono,monospace);font-size:24px;font-weight:700;letter-spacing:2.5px;color:var(--ui-accent,#4c8dff)}
.tal-pair__clock{font-size:11.5px;color:var(--ui-text-tertiary)}
.tal-pair.is-expired .tal-pair__code{color:var(--ui-text-quaternary,#6b7280);text-decoration:line-through}
.tal-os{display:flex;gap:6px;margin-bottom:8px}
.tal-os__tab{border:0;background:transparent;color:var(--ui-text-tertiary);font:inherit;font-size:12px;padding:3px 9px;border-radius:999px;cursor:pointer}
.tal-os__tab.is-active{background:var(--ui-bg-quaternary,#ffffff14);color:var(--ui-text-primary)}
.tal-cmd{display:flex;align-items:flex-start;gap:8px;padding:8px;border-radius:6px;background:var(--ui-bg-quaternary,#ffffff08);box-shadow:inset 0 0 0 1px var(--ui-stroke-secondary,#ffffff14)}
.tal-cmd__text{flex:1;min-width:0;font-family:var(--font-mono,monospace);font-size:11px;line-height:1.5;color:var(--ui-text-secondary);overflow-wrap:anywhere;white-space:pre-wrap;user-select:text}
.tal-status{display:flex;align-items:center;gap:5px;height:100%;padding:0 4px;border:0;background:transparent;font:inherit;font-size:11px;color:var(--ui-text-tertiary);cursor:pointer;border-radius:4px}
.tal-status:hover{background:var(--chrome-action-hover,#ffffff12);color:var(--ui-text-secondary)}
@media (max-width:820px){.tal-body{grid-template-columns:1fr;grid-template-rows:auto 1fr}}
`

// ------------------------------------------------------------------ 工具

function errText(e) {
  if (!e) return '未知错误'
  const raw = typeof e === 'string' ? e : e.message || String(e)
  // hermesApi 把响应体塞进 message；FastAPI 的 detail 可能是字符串或对象
  try {
    const parsed = JSON.parse(raw)
    const d = parsed && parsed.detail !== undefined ? parsed.detail : parsed
    if (typeof d === 'string') return d
    if (d && typeof d === 'object') {
      const m = d.message || d.code || d.error
      if (m) return String(m)
      return JSON.stringify(d)
    }
  } catch (_) {
    /* 不是 JSON，原样返回 */
  }
  return raw
}

function statusOf(node) {
  if (node.status === 'pending') return { key: 'pending', label: '待批准' }
  if (node.online) return { key: 'online', label: '在线' }
  return { key: 'offline', label: '离线' }
}

// hub 回的是 Unix 秒（10 位）；兼容毫秒，无效值显示成 —
function fmtTime(ts) {
  const n = Number(ts)
  if (!n || !isFinite(n)) return '—'
  const ms = n < 1e12 ? n * 1000 : n
  try {
    return new Date(ms).toLocaleString('zh-CN', { hour12: false })
  } catch (_) {
    return String(ts)
  }
}

function Dot(props) {
  return jsx('span', { className: 'tal-dot tal-dot--' + props.kind })
}

async function rest(ctx, path, opts) {
  const body = await ctx.rest(path, opts)
  if (body && body.ok === false) {
    throw new Error(typeof body.error === 'string' ? body.error : JSON.stringify(body.error || body))
  }
  return body
}

// ------------------------------------------------------------------ 状态栏

function TalonStatus(props) {
  const { ctx } = props
  const [snap, setSnap] = useState({ state: 'loading', online: 0, pending: 0, total: 0 })

  const refresh = useCallback(async function () {
    try {
      const [h, n] = await Promise.all([
        ctx.rest('/health').catch(function (e) { return { ok: false, error: errText(e) } }),
        ctx.rest('/nodes').catch(function () { return { ok: false, nodes: [] } })
      ])
      const list = (n && n.nodes) || []
      const visible = list.filter(function (x) { return x.status !== 'rejected' })
      setSnap({
        state: h && h.ok ? 'online' : 'error',
        online: visible.filter(function (x) { return x.online }).length,
        pending: visible.filter(function (x) { return x.status === 'pending' }).length,
        total: visible.length
      })
    } catch (_) {
      setSnap({ state: 'error', online: 0, pending: 0, total: 0 })
    }
  }, [ctx])

  useEffect(function () {
    refresh()
    return ctx.setInterval(refresh, 10000)
  }, [refresh, ctx])

  const kind = snap.state === 'error' ? 'error' : snap.pending ? 'pending' : snap.online ? 'online' : 'offline'
  const text =
    snap.state === 'loading'
      ? 'Talon'
      : snap.state === 'error'
        ? 'Talon · hub 不可达'
        : 'Talon · ' + snap.online + '/' + snap.total + (snap.pending ? ' · ' + snap.pending + ' 待批' : '')

  return jsxs('button', {
    type: 'button',
    className: 'tal-status',
    title: '打开 Talon 节点管理',
    onClick: function () {
      if (typeof host.navigate === 'function') host.navigate(PAGE_PATH)
    },
    children: [jsx(Dot, { kind: kind }), jsx('span', {}, text)]
  })
}

// ------------------------------------------------------------------ 配对码

function PairDialog(props) {
  const { ctx, open, onClose } = props
  const [data, setData] = useState(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState(null)
  const [now, setNow] = useState(Date.now())
  const [os, setOs] = useState('windows')
  const [copied, setCopied] = useState('')
  const [installBase, setInstallBase] = useState(INSTALL_BASE_FALLBACK)
  const [genAt, setGenAt] = useState(0)

  const gen = useCallback(async function () {
    setBusy(true)
    setErr(null)
    setCopied('')
    try {
      const cfg = await ctx.rest('/config').catch(function () { return null })
      if (cfg && cfg.install_base) setInstallBase(cfg.install_base)
      const d = await rest(ctx, '/pair/code', { method: 'POST', body: {} })
      const c = (d && d.code) || {}
      if (!c.code) throw new Error('hub 没有返回配对码')
      setData({
        code: c.code,
        expiresAt: Number(c.expires_at) || Math.floor(Date.now() / 1000) + 600
      })
      setGenAt(Date.now())
    } catch (e) {
      setErr(errText(e))
    } finally {
      setBusy(false)
    }
  }, [ctx])

  useEffect(function () {
    if (!open) return undefined
    setNow(Date.now())
    const t = setInterval(function () { setNow(Date.now()) }, 1000)
    return function () { clearInterval(t) }
  }, [open])

  // 每次打开都重新生成，旧码不留在界面上
  useEffect(function () {
    if (open && !genAt) gen()
    if (!open) setGenAt(0)
  }, [open, genAt, gen])

  if (!open) return null

  const remain = data ? Math.max(0, data.expiresAt - Math.floor(now / 1000)) : 0
  const expired = !!data && remain <= 0
  const mm = String(Math.floor(remain / 60)).padStart(2, '0')
  const ss = String(remain % 60).padStart(2, '0')

  const cmds = {
    windows: data
      ? "$env:TALON_PAIR='" + data.code + "'; irm " + installBase + '/talon-bin/install.ps1 | iex'
      : '',
    linux: data
      ? "TALON_PAIR='" + data.code + "' bash <(curl -fsSL " + installBase + '/talon-bin/install-linux.sh)'
      : ''
  }

  async function copy(text, what) {
    let ok = false
    try {
      ok = await ctx.os.writeClipboard(text)
    } catch (_) {
      ok = false
    }
    if (!ok) {
      try {
        await navigator.clipboard.writeText(text)
        ok = true
      } catch (_) {
        ok = false
      }
    }
    if (ok) {
      setCopied(what)
      ctx.setTimeout(function () { setCopied('') }, 1500)
    } else {
      setErr('复制失败，请手动选中命令')
    }
  }

  return jsx('div', {
    className: 'tal-modal',
    onClick: onClose,
    children: jsxs('div', {
      className: 'tal-modal__box',
      onClick: function (e) { e.stopPropagation() },
      children: [
        jsxs('div', {
          className: 'tal-modal__head',
          children: [
            jsx('h3', {}, '添加节点'),
            jsx('button', { className: 'tal-modal__x', onClick: onClose, title: '关闭' }, '×')
          ]
        }),
        jsx('p', {
          className: 'tal-modal__hint',
          children: '在要接入的机器上运行下面的命令。配对码只能用一次，10 分钟内有效；节点连上来之后还要在列表里点「批准连接」。'
        }),
        err ? jsx('div', { className: 'tal-banner' }, err) : null,
        data
          ? jsxs('div', {
              children: [
                jsxs('div', {
                  className: 'tal-pair' + (expired ? ' is-expired' : ''),
                  children: [
                    jsx('div', { className: 'tal-pair__code' }, data.code),
                    jsx('div', {
                      className: 'tal-pair__clock',
                      children: expired ? '已过期，重新生成' : '剩余 ' + mm + ':' + ss
                    })
                  ]
                }),
                jsx('div', {
                  className: 'tal-os',
                  children: ['windows', 'linux'].map(function (k) {
                    return jsx('button', {
                      key: k,
                      className: 'tal-os__tab' + (os === k ? ' is-active' : ''),
                      onClick: function () { setOs(k) }
                    }, k === 'windows' ? 'Windows' : 'Linux')
                  })
                }),
                jsxs('div', {
                  className: 'tal-cmd',
                  children: [
                    jsx('span', { className: 'tal-cmd__text' }, cmds[os]),
                    jsx('button', {
                      className: 'tal-btn',
                      disabled: expired,
                      onClick: function () { copy(cmds[os], 'cmd') }
                    }, copied === 'cmd' ? '已复制' : '复制')
                  ]
                }),
                jsxs('div', {
                  className: 'tal-modal__foot',
                  children: [
                    jsx('button', { className: 'tal-btn', onClick: gen, disabled: busy }, busy ? '生成中…' : '重新生成'),
                    jsx('button', { className: 'tal-btn tal-btn--primary', onClick: onClose }, '完成')
                  ]
                })
              ]
            })
          : jsx('div', { className: 'tal-modal__loading' }, busy ? '正在生成配对码…' : '…')
      ]
    })
  })
}

// ------------------------------------------------------------------ 节点

function NodeCard(props) {
  const { node, selected, onSelect, onApprove, onReject, busy } = props
  const st = statusOf(node)
  const caps = node.caps || []
  const isPending = st.key === 'pending'

  return jsxs('button', {
    type: 'button',
    className: 'tal-card',
    'data-selected': selected ? 'true' : 'false',
    'data-pending': isPending ? 'true' : 'false',
    onClick: function () { onSelect(node.id) },
    children: [
      jsxs('div', {
        className: 'tal-card__top',
        children: [
          jsx(Dot, { kind: st.key }),
          jsx('span', { className: 'tal-card__name' }, node.name || node.id),
          jsx('span', { className: 'tal-card__status' }, st.label)
        ]
      }),
      jsxs('div', {
        className: 'tal-card__meta',
        children: [
          jsx('span', { className: 'tal-tag tal-tag--platform' }, node.platform || '?'),
          (node.tags || []).map(function (t) {
            return jsx('span', { className: 'tal-tag', key: t }, t)
          })
        ]
      }),
      jsxs('div', {
        className: 'tal-card__caps',
        children: [
          caps.length
            ? caps.slice(0, 3).map(function (c) {
                return jsx('span', { className: 'tal-cap', key: c }, c)
              })
            : jsx('span', { className: 'tal-muted' }, '未上报能力'),
          caps.length > 3 ? jsx('span', { className: 'tal-muted' }, '+' + (caps.length - 3)) : null
        ]
      }),
      isPending
        ? jsxs('div', {
            className: 'tal-card__actions',
            children: [
              jsx('button', {
                className: 'tal-btn tal-btn--primary',
                disabled: busy,
                onClick: function (e) { e.stopPropagation(); onApprove(node) }
              }, '批准连接'),
              jsx('button', {
                className: 'tal-btn tal-btn--danger',
                disabled: busy,
                onClick: function (e) { e.stopPropagation(); onReject(node) }
              }, '拒绝')
            ]
          })
        : null
    ]
  })
}

function Runner(props) {
  const { ctx, node } = props
  const [cmd, setCmd] = useState('hostname')
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState(null)
  const [err, setErr] = useState(null)

  const run = useCallback(
    async function () {
      if (!cmd.trim()) return
      setBusy(true)
      setErr(null)
      setResult(null)
      try {
        const d = await rest(ctx, '/invoke', {
          method: 'POST',
          body: {
            host: node.id,
            action: 'shell.exec',
            params: { command: cmd, timeout_ms: 30000 },
            session: 'desktop',
            timeout_ms: 30000
          }
        })
        setResult(d.result)
      } catch (e) {
        setErr(errText(e))
      } finally {
        setBusy(false)
      }
    },
    [cmd, node.id, ctx]
  )

  return jsxs('div', {
    className: 'tal-run',
    children: [
      jsx('div', { className: 'tal-run__label' }, '在 ' + (node.name || node.id) + ' 上执行'),
      jsx('textarea', {
        className: 'tal-input',
        value: cmd,
        spellCheck: false,
        rows: 3,
        onChange: function (e) { setCmd(e.target.value) },
        onKeyDown: function (e) {
          if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') run()
        }
      }),
      jsxs('div', {
        className: 'tal-run__row',
        children: [
          jsx('button', {
            className: 'tal-btn tal-btn--primary',
            onClick: run,
            disabled: busy || !node.online
          }, busy ? '执行中…' : '执行 (Ctrl+Enter)'),
          ['hostname', 'whoami', 'Get-Date', 'pwd'].map(function (c) {
            return jsx('button', {
              className: 'tal-btn tal-btn--ghost',
              key: c,
              onClick: function () { setCmd(c) }
            }, c)
          }),
          !node.online ? jsx('span', { className: 'tal-muted' }, '节点不在线，无法执行') : null
        ]
      }),
      err ? jsx('div', { className: 'tal-out tal-out--err' }, err) : null,
      result
        ? jsxs('div', {
            className: 'tal-out',
            children: [
              jsxs('div', {
                className: 'tal-out__head',
                children: [
                  jsx('span', {}, 'exit ' + (result.exit_code == null ? '?' : result.exit_code)),
                  jsx('span', {}, (result.duration_ms == null ? '?' : result.duration_ms) + ' ms'),
                  jsx('span', {}, (result.output || '').length + ' 字符')
                ]
              }),
              jsx('pre', { className: 'tal-out__body' }, result.output || '(无输出)')
            ]
          })
        : null
    ]
  })
}

function Detail(props) {
  const { ctx, node, onRemove, busy } = props
  if (!node) return jsx('div', { className: 'tal-empty' }, '从左边选一个节点。')
  const st = statusOf(node)

  return jsxs('div', {
    className: 'tal-detail',
    children: [
      jsxs('div', {
        className: 'tal-detail__head',
        children: [
          jsx(Dot, { kind: st.key }),
          jsx('h2', { className: 'tal-detail__name' }, node.name || node.id),
          jsx('span', { className: 'tal-tag tal-tag--platform' }, node.platform || '?'),
          jsx('span', { className: 'tal-card__status' }, st.label)
        ]
      }),
      jsxs('dl', {
        className: 'tal-kv',
        children: [
          jsx('dt', {}, '节点 ID'),
          jsx('dd', {}, jsx('span', { className: 'tal-mono' }, node.id)),
          jsx('dt', {}, '状态'),
          jsx('dd', {}, st.label),
          node.last_seen ? jsx('dt', {}, '最后在线') : null,
          node.last_seen ? jsx('dd', {}, fmtTime(node.last_seen)) : null,
          (node.tags || []).length ? jsx('dt', {}, '标签') : null,
          (node.tags || []).length
            ? jsx('dd', {}, (node.tags || []).map(function (t) {
                return jsx('span', { className: 'tal-tag', key: t }, t)
              }))
            : null
        ]
      }),
      jsx('h3', { className: 'tal-h3' }, '能力'),
      (node.caps || []).length
        ? jsx('div', {
            className: 'tal-caps',
            children: (node.caps || []).map(function (c) {
              return jsx('span', { className: 'tal-cap tal-cap--lg', key: c }, c)
            })
          })
        : jsx('div', { className: 'tal-muted' }, '这个节点没有上报能力。'),
      jsx('h3', { className: 'tal-h3' }, '执行'),
      st.key === 'pending'
        ? jsx('div', { className: 'tal-muted' }, '节点还没批准，先在上面点「批准连接」。')
        : jsx(Runner, { ctx: ctx, node: node }),
      // 危险操作单独隔离到底部，避免和日常操作挤在一起
      jsxs('div', {
        className: 'tal-danger',
        children: [
          jsx('div', {
            className: 'tal-danger__text',
            children:
              node.id === 'local'
                ? '内置节点不能移除。'
                : '移除会断开连接并删除审批记录；节点若仍在运行，会重新以「待批准」出现。'
          }),
          jsx('button', {
            className: 'tal-btn tal-btn--danger',
            disabled: busy || node.id === 'local',
            onClick: function () { onRemove(node) }
          }, '移除节点')
        ]
      })
    ]
  })
}

// ------------------------------------------------------------------ 主页面

function TalonPage(props) {
  const { ctx } = props
  const [health, setHealth] = useState(null)
  const [nodes, setNodes] = useState([])
  const [loading, setLoading] = useState(true)
  const [selected, setSelected] = useState(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState(null)
  const [pairOpen, setPairOpen] = useState(false)
  const [confirmNode, setConfirmNode] = useState(null)
  const selectedRef = useRef(null)
  selectedRef.current = selected

  const load = useCallback(
    async function (silent) {
      if (!silent) setLoading(true)
      try {
        const [hres, nres] = await Promise.all([
          ctx.rest('/health').catch(function (e) {
            return { ok: false, error: errText(e), url: '?' }
          }),
          ctx.rest('/nodes').catch(function (e) {
            return { ok: false, error: errText(e), nodes: [] }
          })
        ])
        setHealth(hres)
        const list = (nres && nres.nodes) || []
        setNodes(list)
        setErr(nres && nres.ok === false ? String(nres.error || '') : null)
        const prev = selectedRef.current
        if (prev && list.some(function (n) { return n.id === prev })) return
        const first = list.filter(function (n) { return n.online })[0] || list[0]
        setSelected(first ? first.id : null)
      } finally {
        if (!silent) setLoading(false)
      }
    },
    [ctx]
  )

  useEffect(
    function () {
      load(false)
      return ctx.setInterval(function () { load(true) }, POLL_MS)
    },
    [load, ctx]
  )

  const act = useCallback(
    async function (node, kind) {
      setBusy(true)
      setErr(null)
      try {
        await rest(ctx, '/nodes/' + encodeURIComponent(node.id) + '/' + kind, { method: 'POST' })
      } catch (e) {
        setErr(errText(e))
      } finally {
        setBusy(false)
        load(true)
      }
    },
    [ctx, load]
  )

  const removeNode = useCallback(
    async function (node) {
      setErr(null)
      try {
        const d = await ctx.rest('/nodes/' + encodeURIComponent(node.id), { method: 'DELETE' })
        if (d && d.ok === false) throw new Error(typeof d.error === 'string' ? d.error : '移除失败')
        setSelected(function (prev) { return prev === node.id ? null : prev })
      } catch (e) {
        setErr(errText(e))
        throw e
      } finally {
        load(true)
      }
    },
    [ctx, load]
  )

  // status=rejected 的节点保留在 hub 里用于审计，但不占列表和统计
  const visible = nodes.filter(function (n) { return n.status !== 'rejected' })
  const current = visible.filter(function (n) { return n.id === selected })[0] || null
  const pending = visible.filter(function (n) { return n.status === 'pending' }).length
  const online = visible.filter(function (n) { return n.online }).length
  const hubOk = health && health.ok

  return jsxs('div', {
    className: 'tal-page',
    children: [
      jsxs('div', {
        className: 'tal-bar',
        children: [
          jsxs('div', {
            className: 'tal-bar__left',
            children: [
              jsx(Dot, { kind: hubOk ? 'online' : health ? 'error' : 'offline' }),
              jsx('span', { className: 'tal-bar__title' }, 'Talon Hub'),
              jsx('span', { className: 'tal-bar__url' }, health ? health.url : '…'),
              hubOk && health.hub
                ? jsx('span', { className: 'tal-bar__meta' }, 'protocol ' + health.hub.protocol + ' · v' + health.hub.version)
                : null
            ]
          }),
          jsxs('div', {
            className: 'tal-bar__right',
            children: [
              jsx('button', { className: 'tal-btn tal-btn--primary', onClick: function () { setPairOpen(true) } }, '+ 添加节点'),
              jsx('button', { className: 'tal-btn', onClick: function () { load(false) }, disabled: loading }, loading ? '刷新中…' : '刷新')
            ]
          })
        ]
      }),
      err ? jsx('div', { className: 'tal-banner' }, err) : null,
      !hubOk && health && health.error
        ? jsx('div', { className: 'tal-banner' }, 'hub 不可达：' + String(health.error).slice(0, 240))
        : null,
      jsxs('div', {
        className: 'tal-summary',
        children: [
          jsx('span', {}, visible.length + ' 个节点'),
          jsx('span', {}, online + ' 在线'),
          pending ? jsx('span', { className: 'tal-summary__warn' }, pending + ' 待批准') : null
        ]
      }),
      jsxs('div', {
        className: 'tal-body',
        children: [
          jsx('div', {
            className: 'tal-list',
            children: nodes.length === 0
              ? jsx('div', { className: 'tal-empty' }, loading ? '加载中…' : '还没有节点连上来。')
              : visible.map(function (n) {
                  return jsx(NodeCard, {
                    node: n,
                    selected: n.id === selected,
                    onSelect: setSelected,
                    onApprove: function (x) { act(x, 'approve') },
                    onReject: function (x) { act(x, 'reject') },
                    busy: busy
                  }, n.id)
                })
          }),
          jsx(Detail, { ctx: ctx, node: current, onRemove: setConfirmNode, busy: busy })
        ]
      }),
      jsx(PairDialog, { ctx: ctx, open: pairOpen, onClose: function () { setPairOpen(false) } }),
      jsx(ConfirmDialog, {
        open: !!confirmNode,
        onClose: function () { setConfirmNode(null) },
        onConfirm: async function () {
          if (confirmNode) await removeNode(confirmNode)
          setConfirmNode(null)
        },
        title: '移除节点「' + (confirmNode ? confirmNode.name || confirmNode.id : '') + '」？',
        description: '这会断开连接并删除审批记录。节点如果还在运行，会自动重连并重新出现在待批准列表里。',
        confirmLabel: '移除',
        destructive: true
      })
    ]
  })
}

// ------------------------------------------------------------------ 注册

export default {
  id: ID,
  name: 'Talon',
  description: '节点管理：批准/移除远端机器、生成配对码、在任意节点上执行命令。',
  register(ctx) {
    const style = document.createElement('style')
    style.textContent = CSS
    document.head.append(style)
    ctx.onDispose(function () { style.remove() })

    ctx.registerMany([
      {
        id: 'page',
        area: ROUTES_AREA,
        data: { path: PAGE_PATH },
        render: function () { return jsx(TalonPage, { ctx: ctx }) }
      },
      {
        id: 'nav',
        area: SIDEBAR_NAV_AREA,
        order: 120,
        data: { path: PAGE_PATH, label: 'Talon', codicon: 'server-process' }
      },
      {
        id: 'status',
        area: STATUSBAR_AREAS.right,
        order: 118,
        render: function () { return jsx(TalonStatus, { ctx: ctx }) }
      }
    ])
  }
}
