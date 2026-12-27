/**
 * Talon — DeepSeek Harness Web Client half.
 *
 * Registers a "Talon" entry in the sidebar panel list and the matching main
 * panel. All data goes through the same-origin /talon-api proxy registered by
 * the host half (index.js); the hub bearer token lives only on the host.
 */
window.__ModuleLoader__.load({
  id: 'talon-dsh-plugin',
  factory(require) {
    const React = require('react')
    const h = React.createElement
    const { useCallback, useEffect, useRef, useState } = React

    const POLL_MS = 5000
    const INSTALL_BASE_FALLBACK = 'https://dashboard.kites.zone'
    const API_PREFIX = '/talon-api'

    const CSS = `
.tal-dot{display:inline-block;width:7px;height:7px;border-radius:50%;flex-shrink:0}
.tal-dot--online{background:var(--dsw-alias-state-success-primary,#3fb950)}
.tal-dot--pending{background:var(--dsw-alias-state-warn-primary,#d29922)}
.tal-dot--offline{background:var(--dsw-alias-label-tertiary,#6b7280)}
.tal-dot--error{background:var(--dsw-alias-state-error-primary,#f85149)}
.tal-page{display:flex;flex-direction:column;height:100%;min-height:0;box-sizing:border-box;padding:22px clamp(20px,4vw,48px) 28px;gap:10px;font-size:13px;line-height:1.5;color:var(--dsw-alias-label-primary);background:var(--dsw-alias-bg-base);overflow:hidden}
.tal-bar{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap}
.tal-bar__left{display:flex;align-items:center;gap:8px;min-width:0}
.tal-bar__title{font-weight:600;font-size:15px;letter-spacing:-0.01em}
.tal-bar__url{font-family:var(--dsw-font-mono,monospace);font-size:11px;color:var(--dsw-alias-label-secondary);overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.tal-bar__meta{font-size:11px;color:var(--dsw-alias-label-tertiary)}
.tal-bar__right{display:flex;align-items:center;gap:6px;flex-shrink:0}
.tal-summary{display:flex;align-items:center;gap:14px;font-size:12px;color:var(--dsw-alias-label-secondary);border-bottom:1px solid var(--dsw-alias-border-l2);padding-bottom:8px}
.tal-summary__warn{color:var(--dsw-alias-state-warn-primary,#d29922)}
.tal-pending{display:flex;flex-direction:column;gap:6px;padding:9px 10px;border-radius:var(--dsw-radius-md,8px);background:color-mix(in srgb,var(--dsw-alias-state-warn-primary,#d29922) 9%,transparent);box-shadow:inset 0 0 0 1px color-mix(in srgb,var(--dsw-alias-state-warn-primary,#d29922) 35%,transparent)}
.tal-pending__title{font-size:12px;font-weight:600;color:var(--dsw-alias-state-warn-primary,#d29922)}
.tal-pending__row{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.tal-pending__name{font-weight:600;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.tal-pending__id{font-family:var(--dsw-font-mono,monospace);font-size:11px;color:var(--dsw-alias-label-tertiary);min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.tal-pending__spacer{flex:1}
.tal-body{flex:1;display:grid;grid-template-columns:minmax(220px,300px) 1fr;gap:14px;min-height:0}
.tal-list{display:flex;flex-direction:column;gap:6px;overflow-y:auto;padding:2px 4px 2px 0}
.tal-card{display:flex;flex-direction:column;gap:6px;padding:9px 10px;border-radius:var(--dsw-radius-md,8px);background:var(--dsw-alias-bg-layer-1);box-shadow:inset 0 0 0 1px var(--dsw-alias-border-l2);cursor:pointer;text-align:left;border:0;color:inherit;font:inherit;outline:none}
.tal-card:hover{background:var(--dsw-alias-interactive-bg-hover)}
.tal-card:focus-visible{box-shadow:inset 0 0 0 1.5px var(--dsw-focus-ring-color,var(--dsw-alias-brand-primary))}
.tal-card[data-selected=true]{background:var(--dsw-alias-bg-layer-2);box-shadow:inset 0 0 0 1.5px var(--dsw-alias-brand-primary)}
.tal-card[data-pending=true]{box-shadow:inset 0 0 0 1px color-mix(in srgb,var(--dsw-alias-state-warn-primary,#d29922) 45%,transparent)}
.tal-card__top{display:flex;align-items:center;gap:7px}
.tal-card__name{font-weight:600;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;flex:1;min-width:0}
.tal-card__status{font-size:11px;color:var(--dsw-alias-label-tertiary);flex-shrink:0}
.tal-card__meta{display:flex;align-items:center;gap:4px;flex-wrap:wrap}
.tal-card__caps{display:flex;align-items:center;gap:4px;flex-wrap:wrap}
.tal-card__actions{display:flex;gap:6px;margin-top:2px}
.tal-tag{font-size:10.5px;padding:1px 6px;border-radius:999px;background:var(--dsw-alias-bg-layer-2);color:var(--dsw-alias-label-secondary);box-shadow:inset 0 0 0 1px var(--dsw-alias-border-l2)}
.tal-tag--platform{color:var(--dsw-alias-brand-primary)}
.tal-cap{font-family:var(--dsw-font-mono,monospace);font-size:10.5px;padding:1px 5px;border-radius:var(--dsw-radius-xs,4px);background:var(--dsw-alias-bg-layer-2);color:var(--dsw-alias-label-tertiary);box-shadow:inset 0 0 0 1px var(--dsw-alias-border-l1)}
.tal-cap--lg{font-size:11.5px;padding:2px 7px}
.tal-caps{display:flex;flex-wrap:wrap;gap:5px}
.tal-detail{overflow-y:auto;padding:2px 4px 8px 2px;display:flex;flex-direction:column;gap:10px;min-height:0}
.tal-detail__head{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.tal-detail__name{font-size:16px;font-weight:650;margin:0;letter-spacing:-0.01em}
.tal-kv{display:grid;grid-template-columns:88px 1fr;gap:4px 10px;margin:0;font-size:12px}
.tal-kv dt{color:var(--dsw-alias-label-tertiary)}
.tal-kv dd{margin:0;color:var(--dsw-alias-label-secondary);min-width:0;overflow-wrap:anywhere}
.tal-mono{font-family:var(--dsw-font-mono,monospace);font-size:11.5px;color:var(--dsw-alias-label-secondary)}
.tal-h3{font-size:12px;font-weight:600;color:var(--dsw-alias-label-secondary);margin:2px 0 0}
.tal-muted{color:var(--dsw-alias-label-tertiary);font-size:12px}
.tal-banner{padding:7px 10px;border-radius:var(--dsw-radius-sm,6px);background:color-mix(in srgb,var(--dsw-alias-state-error-primary,#f85149) 12%,transparent);color:var(--dsw-alias-state-error-primary,#f85149);font-size:12px;overflow-wrap:anywhere}
.tal-empty{color:var(--dsw-alias-label-tertiary);font-size:12px;padding:10px 0}
.tal-run{display:flex;flex-direction:column;gap:7px}
.tal-run__label{font-size:12px;color:var(--dsw-alias-label-tertiary)}
.tal-run__row{display:flex;align-items:center;gap:6px;flex-wrap:wrap}
.tal-input{width:100%;box-sizing:border-box;font-family:var(--dsw-font-mono,monospace);font-size:12px;line-height:1.5;padding:7px 9px;border-radius:var(--dsw-radius-sm,6px);background:var(--dsw-alias-bg-layer-1);color:var(--dsw-alias-label-primary);border:0;box-shadow:inset 0 0 0 1px var(--dsw-alias-border-l2);resize:vertical;outline:none}
.tal-input:focus{box-shadow:inset 0 0 0 1.5px var(--dsw-focus-ring-color,var(--dsw-alias-brand-primary))}
.tal-out{border-radius:var(--dsw-radius-sm,6px);background:var(--dsw-alias-bg-layer-1);box-shadow:inset 0 0 0 1px var(--dsw-alias-border-l2);overflow:hidden}
.tal-out__head{display:flex;gap:12px;flex-wrap:wrap;padding:5px 9px;font-size:11px;color:var(--dsw-alias-label-tertiary);border-bottom:1px solid var(--dsw-alias-border-l1)}
.tal-out__body{margin:0;padding:9px;max-height:340px;overflow:auto;font-family:var(--dsw-font-mono,monospace);font-size:11.5px;line-height:1.55;white-space:pre-wrap;overflow-wrap:anywhere;color:var(--dsw-alias-label-secondary)}
.tal-out--err{padding:8px 10px;color:var(--dsw-alias-state-error-primary,#f85149);font-size:12px;overflow-wrap:anywhere;border-radius:var(--dsw-radius-sm,6px);background:color-mix(in srgb,var(--dsw-alias-state-error-primary,#f85149) 10%,transparent)}
.tal-danger{display:flex;align-items:center;justify-content:space-between;gap:10px;margin-top:auto;padding-top:10px;border-top:1px solid var(--dsw-alias-border-l2)}
.tal-danger__text{font-size:11px;color:var(--dsw-alias-label-tertiary);max-width:70%}
.tal-btn{display:inline-flex;align-items:center;justify-content:center;gap:5px;height:28px;padding:0 11px;border-radius:var(--dsw-radius-sm,6px);border:0;background:var(--dsw-alias-bg-layer-2);color:var(--dsw-alias-label-primary);font:inherit;font-size:12px;cursor:pointer;white-space:nowrap;box-shadow:inset 0 0 0 1px var(--dsw-alias-border-l2)}
.tal-btn:hover:not(:disabled){background:var(--dsw-alias-interactive-bg-hover)}
.tal-btn:focus-visible{outline:2px solid var(--dsw-focus-ring-color,var(--dsw-alias-brand-primary));outline-offset:1px}
.tal-btn:disabled{opacity:.5;cursor:default}
.tal-btn--primary{background:var(--dsw-alias-button-primary-fill,var(--dsw-alias-brand-primary));color:var(--dsw-alias-label-primary-foreground,#fff);box-shadow:none}
.tal-btn--primary:hover:not(:disabled){background:var(--dsw-alias-button-primary-hover,var(--dsw-alias-brand-primary));filter:brightness(1.06)}
.tal-btn--danger{background:color-mix(in srgb,var(--dsw-alias-state-error-primary,#f85149) 16%,transparent);color:var(--dsw-alias-state-error-primary,#f85149);box-shadow:inset 0 0 0 1px color-mix(in srgb,var(--dsw-alias-state-error-primary,#f85149) 30%,transparent)}
.tal-btn--danger:hover:not(:disabled){background:var(--dsw-alias-interactive-bg-hover-danger,color-mix(in srgb,var(--dsw-alias-state-error-primary,#f85149) 24%,transparent))}
.tal-btn--ghost{background:transparent;color:var(--dsw-alias-label-tertiary);box-shadow:none}
.tal-btn--ghost:hover:not(:disabled){background:var(--dsw-alias-interactive-bg-hover);color:var(--dsw-alias-label-secondary)}
.tal-modal{position:fixed;inset:0;z-index:100;display:flex;align-items:center;justify-content:center;background:rgba(0,0,0,.45);padding:24px}
.tal-modal__box{width:min(560px,100%);max-height:100%;overflow:auto;border-radius:var(--dsw-radius-lg,10px);background:var(--dsw-alias-bg-layer-1);box-shadow:var(--dsw-elevation-prominent,0 18px 40px rgba(0,0,0,.5)),inset 0 0 0 1px var(--dsw-alias-border-l2);padding:16px}
.tal-modal__head{display:flex;align-items:center;justify-content:space-between;gap:10px;margin-bottom:6px}
.tal-modal__head h3{margin:0;font-size:14px;font-weight:600}
.tal-modal__x{border:0;background:transparent;color:var(--dsw-alias-label-tertiary);font-size:18px;line-height:1;cursor:pointer;padding:2px 6px;border-radius:var(--dsw-radius-xs,4px)}
.tal-modal__x:hover{background:var(--dsw-alias-interactive-bg-hover);color:var(--dsw-alias-label-primary)}
.tal-modal__hint{font-size:12px;color:var(--dsw-alias-label-tertiary);margin:0 0 10px;line-height:1.55}
.tal-modal__foot{display:flex;justify-content:flex-end;gap:8px;margin-top:12px}
.tal-modal__loading{font-size:12px;color:var(--dsw-alias-label-tertiary);padding:14px 0}
.tal-pair{display:flex;flex-direction:column;align-items:center;gap:3px;padding:12px;border-radius:var(--dsw-radius-md,8px);background:var(--dsw-alias-bg-layer-2);margin-bottom:10px}
.tal-pair__code{font-family:var(--dsw-font-mono,monospace);font-size:24px;font-weight:700;letter-spacing:2.5px;color:var(--dsw-alias-brand-primary)}
.tal-pair__clock{font-size:11.5px;color:var(--dsw-alias-label-tertiary)}
.tal-pair.is-expired .tal-pair__code{color:var(--dsw-alias-label-tertiary);text-decoration:line-through}
.tal-os{display:flex;gap:6px;margin-bottom:8px}
.tal-os__tab{border:0;background:transparent;color:var(--dsw-alias-label-tertiary);font:inherit;font-size:12px;padding:3px 9px;border-radius:999px;cursor:pointer}
.tal-os__tab.is-active{background:var(--dsw-alias-bg-layer-2);color:var(--dsw-alias-label-primary)}
.tal-cmd{display:flex;align-items:flex-start;gap:8px;padding:8px;border-radius:var(--dsw-radius-sm,6px);background:var(--dsw-alias-bg-layer-2);box-shadow:inset 0 0 0 1px var(--dsw-alias-border-l2)}
.tal-cmd__text{flex:1;min-width:0;font-family:var(--dsw-font-mono,monospace);font-size:11px;line-height:1.5;color:var(--dsw-alias-label-secondary);overflow-wrap:anywhere;white-space:pre-wrap;user-select:text}
@media (max-width:820px){.tal-body{grid-template-columns:1fr;grid-template-rows:auto 1fr}}
`

    // ------------------------------------------------------------------ helpers

    function errText(e) {
      if (!e) return '未知错误'
      const raw = typeof e === 'string' ? e : e.message || String(e)
      try {
        const parsed = JSON.parse(raw)
        const d = parsed && parsed.detail !== undefined ? parsed.detail : parsed
        if (typeof d === 'string') return d
        if (d && typeof d === 'object') {
          const m = d.message || d.code || d.error
          if (m) return String(m)
          return JSON.stringify(d)
        }
      } catch {
        /* not JSON */
      }
      return raw
    }

    function statusOf(node) {
      if (node.status === 'pending') return { key: 'pending', label: '待批准' }
      if (node.online) return { key: 'online', label: '在线' }
      return { key: 'offline', label: '离线' }
    }

    function fmtTime(ts) {
      const n = Number(ts)
      if (!n || !Number.isFinite(n)) return '—'
      const ms = n < 1e12 ? n * 1000 : n
      try {
        return new Date(ms).toLocaleString('zh-CN', { hour12: false })
      } catch {
        return String(ts)
      }
    }

    async function fetchJson(path, opts) {
      const method = (opts && opts.method) || 'GET'
      const init = { method, headers: {} }
      if (opts && opts.body !== undefined) {
        init.headers['Content-Type'] = 'application/json'
        init.body = JSON.stringify(opts.body)
      }
      let res
      try {
        res = await fetch(API_PREFIX + path, init)
      } catch (e) {
        throw new Error('无法连接 dsh host 的 /talon-api 代理：' + errText(e))
      }
      const text = await res.text()
      let body = null
      try {
        body = text ? JSON.parse(text) : null
      } catch {
        body = text
      }
      if (!res.ok) {
        const d = body && typeof body === 'object' ? body.error || body.message || body : body
        throw new Error(errText(d || 'HTTP ' + res.status))
      }
      return body
    }

    async function rest(path, opts) {
      const body = await fetchJson(path, opts)
      if (body && body.ok === false) {
        throw new Error(typeof body.error === 'string' ? body.error : JSON.stringify(body.error || body))
      }
      return body
    }

    function Dot(props) {
      return h('span', { className: 'tal-dot tal-dot--' + props.kind })
    }

    // ------------------------------------------------------------------ sidebar icon

    function TalonIcon(props) {
      const size = props && Number.isFinite(props.size) ? props.size : 16
      return h('svg', {
        width: size,
        height: size,
        viewBox: '0 0 24 24',
        fill: 'none',
        stroke: 'currentColor',
        strokeWidth: 1.6,
        strokeLinecap: 'round',
        strokeLinejoin: 'round',
        'aria-hidden': true,
        style: { display: 'block' },
      },
        h('rect', { x: 3, y: 4, width: 18, height: 7, rx: 2 }),
        h('rect', { x: 3, y: 13, width: 18, height: 7, rx: 2 }),
        h('path', { d: 'M7 7.5h.01M7 16.5h.01' }),
        h('path', { d: 'M11 7.5h7M11 16.5h7' })
      )
    }

    // ------------------------------------------------------------------ modal

    function Modal(props) {
      const { title, onClose, children, footer } = props
      useEffect(function () {
        function onKey(e) {
          if (e.key === 'Escape') {
            e.stopPropagation()
            onClose()
          }
        }
        window.addEventListener('keydown', onKey)
        return function () { window.removeEventListener('keydown', onKey) }
      }, [onClose])
      return h('div', {
        className: 'tal-modal',
        onMouseDown: function (e) { if (e.target === e.currentTarget) onClose() },
      }, h('div', {
        className: 'tal-modal__box',
        role: 'dialog',
        'aria-modal': 'true',
        'aria-label': title,
      },
        h('div', { className: 'tal-modal__head' },
          h('h3', null, title),
          h('button', {
            className: 'tal-modal__x',
            type: 'button',
            onClick: onClose,
            title: '关闭',
            'aria-label': '关闭',
          }, '×')
        ),
        children,
        footer ? h('div', { className: 'tal-modal__foot' }, footer) : null
      ))
    }

    // ------------------------------------------------------------------ pair dialog

    function PairDialog(props) {
      const { open, onClose } = props
      const [data, setData] = useState(null)
      const [busy, setBusy] = useState(false)
      const [err, setErr] = useState(null)
      const [now, setNow] = useState(Date.now())
      const [os, setOs] = useState('windows')
      const [copied, setCopied] = useState('')
      const [installBase, setInstallBase] = useState(INSTALL_BASE_FALLBACK)

      const gen = useCallback(async function () {
        setBusy(true)
        setErr(null)
        setCopied('')
        try {
          const cfg = await fetchJson('/config').catch(function () { return null })
          if (cfg && cfg.install_base) setInstallBase(cfg.install_base)
          const d = await rest('/pair/code', { method: 'POST', body: {} })
          const c = (d && d.code) || {}
          if (!c.code) throw new Error('hub 没有返回配对码')
          setData({
            code: c.code,
            expiresAt: Number(c.expires_at) || Math.floor(Date.now() / 1000) + 600,
          })
        } catch (e) {
          setErr(errText(e))
        } finally {
          setBusy(false)
        }
      }, [])

      useEffect(function () {
        if (!open) return undefined
        setNow(Date.now())
        const t = window.setInterval(function () { setNow(Date.now()) }, 1000)
        return function () { window.clearInterval(t) }
      }, [open])

      useEffect(function () {
        if (open) {
          setData(null)
          setErr(null)
          setCopied('')
          gen()
        } else {
          setData(null)
          setErr(null)
          setCopied('')
        }
      }, [open, gen])

      if (!open) return null

      const remain = data ? Math.max(0, data.expiresAt - Math.floor(now / 1000)) : 0
      const expired = Boolean(data) && remain <= 0
      const mm = String(Math.floor(remain / 60)).padStart(2, '0')
      const ss = String(remain % 60).padStart(2, '0')

      const cmds = {
        windows: data
          ? "$env:TALON_PAIR='" + data.code + "'; irm " + installBase + '/talon-bin/install.ps1 | iex'
          : '',
        linux: data
          ? "TALON_PAIR='" + data.code + "' bash <(curl -fsSL " + installBase + '/talon-bin/install-linux.sh)'
          : '',
      }

      async function copy(text, what) {
        let ok = false
        try {
          if (navigator.clipboard && navigator.clipboard.writeText) {
            await navigator.clipboard.writeText(text)
            ok = true
          }
        } catch {
          ok = false
        }
        if (!ok) {
          try {
            const ta = document.createElement('textarea')
            ta.value = text
            ta.style.position = 'fixed'
            ta.style.opacity = '0'
            document.body.appendChild(ta)
            ta.select()
            ok = document.execCommand('copy')
            ta.remove()
          } catch {
            ok = false
          }
        }
        if (ok) {
          setCopied(what)
          window.setTimeout(function () { setCopied('') }, 1500)
        } else {
          setErr('复制失败，请手动选中命令')
        }
      }

      return h(Modal, {
        title: '添加节点',
        onClose: onClose,
        footer: data ? [
          h('button', {
            key: 'regen',
            className: 'tal-btn',
            type: 'button',
            onClick: gen,
            disabled: busy,
          }, busy ? '生成中…' : '重新生成'),
          h('button', {
            key: 'done',
            className: 'tal-btn tal-btn--primary',
            type: 'button',
            onClick: onClose,
          }, '完成'),
        ] : null,
      },
        h('p', {
          className: 'tal-modal__hint',
        }, '在要接入的机器上运行下面的命令。配对码只能用一次，10 分钟内有效；节点连上来之后还要在列表里点「批准连接」。'),
        err ? h('div', { className: 'tal-banner' }, err) : null,
        data ? h(React.Fragment, null,
          h('div', { className: 'tal-pair' + (expired ? ' is-expired' : '') },
            h('div', { className: 'tal-pair__code' }, data.code),
            h('div', { className: 'tal-pair__clock' }, expired ? '已过期，重新生成' : '剩余 ' + mm + ':' + ss)
          ),
          h('div', { className: 'tal-os' },
            ['windows', 'linux'].map(function (k) {
              return h('button', {
                key: k,
                type: 'button',
                className: 'tal-os__tab' + (os === k ? ' is-active' : ''),
                onClick: function () { setOs(k) },
              }, k === 'windows' ? 'Windows' : 'Linux')
            })
          ),
          h('div', { className: 'tal-cmd' },
            h('span', { className: 'tal-cmd__text' }, cmds[os]),
            h('button', {
              className: 'tal-btn',
              type: 'button',
              disabled: expired,
              onClick: function () { copy(cmds[os], 'cmd') },
            }, copied === 'cmd' ? '已复制' : '复制')
          )
        ) : h('div', { className: 'tal-modal__loading' }, busy ? '正在生成配对码…' : '…')
      )
    }

    // ------------------------------------------------------------------ confirm dialog

    function ConfirmDialog(props) {
      const { open, title, description, confirmLabel, onConfirm, onClose } = props
      const [busy, setBusy] = useState(false)
      useEffect(function () { if (open) setBusy(false) }, [open])
      if (!open) return null
      async function confirm() {
        setBusy(true)
        try {
          await onConfirm()
        } finally {
          setBusy(false)
        }
      }
      return h(Modal, {
        title: title,
        onClose: function () { if (!busy) onClose() },
        footer: [
          h('button', {
            key: 'cancel',
            className: 'tal-btn',
            type: 'button',
            disabled: busy,
            onClick: onClose,
          }, '取消'),
          h('button', {
            key: 'confirm',
            className: 'tal-btn tal-btn--danger',
            type: 'button',
            disabled: busy,
            onClick: confirm,
          }, busy ? '处理中…' : (confirmLabel || '确认')),
        ],
      }, h('p', { className: 'tal-modal__hint', style: { marginBottom: 0 } }, description))
    }

    // ------------------------------------------------------------------ nodes

    function NodeCard(props) {
      const { node, selected, onSelect, onApprove, onReject, busy } = props
      const st = statusOf(node)
      const caps = Array.isArray(node.caps) ? node.caps : []
      const tags = Array.isArray(node.tags) ? node.tags : []
      const isPending = st.key === 'pending'
      return h('div', {
        role: 'button',
        tabIndex: 0,
        className: 'tal-card',
        'data-selected': selected ? 'true' : 'false',
        'data-pending': isPending ? 'true' : 'false',
        onClick: function () { onSelect(node.id) },
        onKeyDown: function (e) {
          if (e.key === 'Enter' || e.key === ' ') {
            e.preventDefault()
            onSelect(node.id)
          }
        },
      },
        h('div', { className: 'tal-card__top' },
          h(Dot, { kind: st.key }),
          h('span', { className: 'tal-card__name' }, node.name || node.id),
          h('span', { className: 'tal-card__status' }, st.label)
        ),
        h('div', { className: 'tal-card__meta' },
          h('span', { className: 'tal-tag tal-tag--platform' }, node.platform || '?'),
          tags.map(function (t, i) {
            return h('span', { className: 'tal-tag', key: t + '-' + i }, t)
          })
        ),
        h('div', { className: 'tal-card__caps' },
          caps.length
            ? caps.slice(0, 3).map(function (c) {
                return h('span', { className: 'tal-cap', key: c }, c)
              })
            : h('span', { className: 'tal-muted' }, '未上报能力'),
          caps.length > 3 ? h('span', { className: 'tal-muted' }, '+' + (caps.length - 3)) : null
        ),
        isPending ? h('div', { className: 'tal-card__actions' },
          h('button', {
            className: 'tal-btn tal-btn--primary',
            type: 'button',
            disabled: busy,
            onClick: function (e) { e.stopPropagation(); onApprove(node) },
          }, '批准连接'),
          h('button', {
            className: 'tal-btn tal-btn--danger',
            type: 'button',
            disabled: busy,
            onClick: function (e) { e.stopPropagation(); onReject(node) },
          }, '拒绝')
        ) : null
      )
    }

    function PendingSection(props) {
      const { nodes, approve, reject, busy } = props
      if (!nodes.length) return null
      return h('div', { className: 'tal-pending' },
        h('div', { className: 'tal-pending__title' }, '待批准节点（' + nodes.length + '）'),
        nodes.map(function (node) {
          return h('div', { className: 'tal-pending__row', key: node.id },
            h(Dot, { kind: 'pending' }),
            h('span', { className: 'tal-pending__name' }, node.name || node.id),
            h('span', { className: 'tal-pending__id' }, node.id),
            h('span', { className: 'tal-tag tal-tag--platform' }, node.platform || '?'),
            h('span', { className: 'tal-pending__spacer' }),
            h('button', {
              className: 'tal-btn tal-btn--primary',
              type: 'button',
              disabled: busy,
              onClick: function () { approve(node) },
            }, '批准连接'),
            h('button', {
              className: 'tal-btn tal-btn--danger',
              type: 'button',
              disabled: busy,
              onClick: function () { reject(node) },
            }, '拒绝')
          )
        })
      )
    }

    // ------------------------------------------------------------------ runner

    function Runner(props) {
      const { node } = props
      const [cmd, setCmd] = useState('hostname')
      const [busy, setBusy] = useState(false)
      const [result, setResult] = useState(null)
      const [err, setErr] = useState(null)

      useEffect(function () {
        setResult(null)
        setErr(null)
      }, [node.id])

      const run = useCallback(async function () {
        if (!cmd.trim() || busy) return
        setBusy(true)
        setErr(null)
        setResult(null)
        try {
          const d = await rest('/invoke', {
            method: 'POST',
            body: {
              host: node.id,
              action: 'shell.exec',
              params: { command: cmd, timeout_ms: 30000 },
              session: 'dsh-ui',
              timeout_ms: 30000,
            },
          })
          setResult(d && d.result ? d.result : null)
        } catch (e) {
          setErr(errText(e))
        } finally {
          setBusy(false)
        }
      }, [cmd, node.id, busy])

      return h('div', { className: 'tal-run' },
        h('div', { className: 'tal-run__label' }, '在 ' + (node.name || node.id) + ' 上执行'),
        h('textarea', {
          className: 'tal-input',
          value: cmd,
          spellCheck: false,
          rows: 3,
          onChange: function (e) { setCmd(e.target.value) },
          onKeyDown: function (e) {
            if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
              e.preventDefault()
              run()
            }
          },
        }),
        h('div', { className: 'tal-run__row' },
          h('button', {
            className: 'tal-btn tal-btn--primary',
            type: 'button',
            onClick: run,
            disabled: busy || !node.online,
          }, busy ? '执行中…' : '执行 (Ctrl+Enter)'),
          ['hostname', 'whoami', 'Get-Date', 'pwd'].map(function (c) {
            return h('button', {
              className: 'tal-btn tal-btn--ghost',
              type: 'button',
              key: c,
              onClick: function () { setCmd(c) },
            }, c)
          }),
          !node.online ? h('span', { className: 'tal-muted' }, '节点不在线，无法执行') : null
        ),
        err ? h('div', { className: 'tal-out tal-out--err' }, err) : null,
        result ? h('div', { className: 'tal-out' },
          h('div', { className: 'tal-out__head' },
            h('span', null, 'exit ' + (result.exit_code == null ? '?' : result.exit_code)),
            h('span', null, (result.duration_ms == null ? '?' : result.duration_ms) + ' ms'),
            h('span', null, String(result.output || '').length + ' 字符')
          ),
          h('pre', { className: 'tal-out__body' }, result.output || '(无输出)')
        ) : null
      )
    }

    function Detail(props) {
      const { node, onRemove, busy } = props
      if (!node) return h('div', { className: 'tal-empty' }, '从左边选一个节点。')
      const st = statusOf(node)
      const tags = Array.isArray(node.tags) ? node.tags : []
      const caps = Array.isArray(node.caps) ? node.caps : []
      return h('div', { className: 'tal-detail' },
        h('div', { className: 'tal-detail__head' },
          h(Dot, { kind: st.key }),
          h('h2', { className: 'tal-detail__name' }, node.name || node.id),
          h('span', { className: 'tal-tag tal-tag--platform' }, node.platform || '?'),
          h('span', { className: 'tal-card__status' }, st.label)
        ),
        h('dl', { className: 'tal-kv' },
          h('dt', null, '节点 ID'),
          h('dd', null, h('span', { className: 'tal-mono' }, node.id)),
          h('dt', null, '状态'),
          h('dd', null, st.label),
          node.last_seen ? h('dt', null, '最后在线') : null,
          node.last_seen ? h('dd', null, fmtTime(node.last_seen)) : null,
          tags.length ? h('dt', null, '标签') : null,
          tags.length ? h('dd', null, tags.map(function (t, i) {
            return h('span', { className: 'tal-tag', key: t + '-' + i }, t)
          })) : null
        ),
        h('h3', { className: 'tal-h3' }, '能力'),
        caps.length
          ? h('div', { className: 'tal-caps' }, caps.map(function (c, i) {
              return h('span', { className: 'tal-cap tal-cap--lg', key: c + '-' + i }, c)
            }))
          : h('div', { className: 'tal-muted' }, '这个节点没有上报能力。'),
        h('h3', { className: 'tal-h3' }, '执行'),
        st.key === 'pending'
          ? h('div', { className: 'tal-muted' }, '节点还没批准，先在上面点「批准连接」。')
          : h(Runner, { node: node }),
        h('div', { className: 'tal-danger' },
          h('div', {
            className: 'tal-danger__text',
          }, node.id === 'local'
            ? '内置节点不能移除。'
            : '移除会断开连接并删除审批记录；节点若仍在运行，会重新以「待批准」出现。'),
          h('button', {
            className: 'tal-btn tal-btn--danger',
            type: 'button',
            disabled: busy || node.id === 'local',
            onClick: function () { onRemove(node) },
          }, '移除节点')
        )
      )
    }

    // ------------------------------------------------------------------ main page

    function TalonPage() {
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

      const load = useCallback(async function (silent) {
        if (!silent) setLoading(true)
        try {
          const [hres, nres] = await Promise.all([
            fetchJson('/health').catch(function (e) {
              return { ok: false, error: errText(e), url: '?' }
            }),
            fetchJson('/nodes').catch(function (e) {
              return { ok: false, error: errText(e), nodes: [] }
            }),
          ])
          setHealth(hres && typeof hres === 'object' ? hres : { ok: false, error: '无效的 health 响应', url: '?' })
          const list = nres && Array.isArray(nres.nodes) ? nres.nodes : []
          setNodes(list)
          setErr(nres && nres.ok === false ? errText(nres.error || '') : null)
          const prev = selectedRef.current
          if (prev && list.some(function (n) { return n && n.id === prev })) return
          const first = list.find(function (n) { return n && n.online && n.status !== 'pending' })
            || list.find(function (n) { return n && n.online })
            || list.find(function (n) { return n && n.status !== 'rejected' })
            || list[0]
          setSelected(first ? first.id : null)
        } finally {
          if (!silent) setLoading(false)
        }
      }, [])

      useEffect(function () {
        load(false)
        const t = window.setInterval(function () { load(true) }, POLL_MS)
        return function () { window.clearInterval(t) }
      }, [load])

      const act = useCallback(async function (node, kind) {
        setBusy(true)
        setErr(null)
        try {
          await rest('/nodes/' + encodeURIComponent(node.id) + '/' + kind, { method: 'POST' })
        } catch (e) {
          setErr(errText(e))
        } finally {
          setBusy(false)
          load(true)
        }
      }, [load])

      const removeNode = useCallback(async function (node) {
        setErr(null)
        try {
          await rest('/nodes/' + encodeURIComponent(node.id), { method: 'DELETE' })
          setSelected(function (prev) { return prev === node.id ? null : prev })
        } catch (e) {
          setErr(errText(e))
        } finally {
          load(true)
        }
      }, [load])

      const visible = nodes.filter(function (n) { return n && n.status !== 'rejected' })
      const current = visible.find(function (n) { return n.id === selected }) || null
      const pendingNodes = visible.filter(function (n) { return n.status === 'pending' })
      const online = visible.filter(function (n) { return n.online }).length
      const hubOk = Boolean(health && health.ok)

      return h('div', { className: 'tal-page' },
        h('div', { className: 'tal-bar' },
          h('div', { className: 'tal-bar__left' },
            h(Dot, { kind: hubOk ? 'online' : health ? 'error' : 'offline' }),
            h('span', { className: 'tal-bar__title' }, 'Talon Hub'),
            h('span', { className: 'tal-bar__url' }, health && health.url ? String(health.url) : '…'),
            hubOk && health.hub
              ? h('span', { className: 'tal-bar__meta' }, 'protocol ' + health.hub.protocol + ' · v' + health.hub.version)
              : null
          ),
          h('div', { className: 'tal-bar__right' },
            h('button', {
              className: 'tal-btn tal-btn--primary',
              type: 'button',
              onClick: function () { setPairOpen(true) },
            }, '+ 添加节点'),
            h('button', {
              className: 'tal-btn',
              type: 'button',
              onClick: function () { load(false) },
              disabled: loading,
            }, loading ? '刷新中…' : '刷新')
          )
        ),
        err ? h('div', { className: 'tal-banner' }, err) : null,
        !hubOk && health && health.error
          ? h('div', { className: 'tal-banner' }, 'hub 不可达：' + String(health.error).slice(0, 240))
          : null,
        h('div', { className: 'tal-summary' },
          h('span', null, visible.length + ' 个节点'),
          h('span', null, online + ' 在线'),
          pendingNodes.length ? h('span', { className: 'tal-summary__warn' }, pendingNodes.length + ' 待批准') : null
        ),
        h(PendingSection, {
          nodes: pendingNodes,
          busy: busy,
          approve: function (n) { act(n, 'approve') },
          reject: function (n) { act(n, 'reject') },
        }),
        h('div', { className: 'tal-body' },
          h('div', { className: 'tal-list' },
            nodes.length === 0
              ? h('div', { className: 'tal-empty' }, loading ? '加载中…' : '还没有节点连上来。')
              : visible.map(function (n) {
                  return h(NodeCard, {
                    key: n.id,
                    node: n,
                    selected: n.id === selected,
                    onSelect: setSelected,
                    onApprove: function (x) { act(x, 'approve') },
                    onReject: function (x) { act(x, 'reject') },
                    busy: busy,
                  })
                })
          ),
          h(Detail, {
            node: current,
            onRemove: setConfirmNode,
            busy: busy,
          })
        ),
        h(PairDialog, { open: pairOpen, onClose: function () { setPairOpen(false) } }),
        h(ConfirmDialog, {
          open: Boolean(confirmNode),
          title: '移除节点「' + (confirmNode ? confirmNode.name || confirmNode.id : '') + '」？',
          description: '这会断开连接并删除审批记录。节点如果还在运行，会自动重连并重新出现在待批准列表里。',
          confirmLabel: '移除',
          onClose: function () { setConfirmNode(null) },
          onConfirm: async function () {
            const node = confirmNode
            setConfirmNode(null)
            if (node) await removeNode(node)
          },
        })
      )
    }

    // ------------------------------------------------------------------ plugin entry

    return {
      inject: ['slots'],
      apply(ctx) {
        const style = document.createElement('style')
        style.setAttribute('data-talon-dsh', '')
        style.textContent = CSS
        ctx.effect(function () {
          document.head.appendChild(style)
          return function () { style.remove() }
        })

        ctx.slots.inject('sidebar.panellist', function () {
          return ctx.slots.register({
            name: 'sidebar.panellist',
            id: 'talon',
            order: 20,
            label: 'Talon',
          }, TalonIcon)
        })

        ctx.slots.inject('main', function () {
          return ctx.slots.register({
            name: 'main',
            key: 'talon',
          }, TalonPage)
        })
      },
    }
  },
})
