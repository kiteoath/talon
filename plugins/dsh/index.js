/**
 * Talon — DeepSeek Harness (dsh) host half.
 *
 * Registers the same ten talon_* tools as plugins/hermes/__init__.py and,
 * when a webServer is available (web profile), exposes a same-origin
 * /talon-api/* proxy for the browser half (client.js). The hub bearer token
 * never leaves the host process.
 */
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import http from 'node:http'
import https from 'node:https'
import { defineTool } from '@deepseek-ai/dsh-tools'

export const name = 'talon-dsh-plugin'
export const inject = ['tools']

const DEFAULT_HUB = 'http://127.0.0.1:18790'
const CANDIDATE_DIRS = [
  'C:\\Programs\\talon',
  path.join(os.homedir(), 'talon'),
  '/opt/talon',
  '/usr/local/talon',
]
const SHOT_DIR = path.join(os.tmpdir(), 'talon-shots')
const INSTALL_BASE_DEFAULT = 'https://dashboard.kites.zone'
const API_PREFIX = '/talon-api'
const DEFAULT_SESSION = 'dsh'

// ------------------------------------------------------------------ hub config

function hubBase() {
  return String(process.env.TALON_HUB_URL || DEFAULT_HUB).replace(/\/+$/, '')
}

function dataDirs() {
  const dirs = []
  const envDir = process.env.TALON_DATA_DIR
  if (envDir) dirs.push(envDir)
  dirs.push(...CANDIDATE_DIRS)
  return dirs
}

function readConfigToken(dir) {
  try {
    const text = fs.readFileSync(path.join(dir, 'config.toml'), 'utf8')
    const m = text.match(/^[ \t]*node_token[ \t]*=[ \t]*(?:"((?:[^"\\]|\\.)*)"|'([^']*)')/m)
    if (!m) return ''
    if (m[2] !== undefined) return m[2]
    try {
      return JSON.parse('"' + m[1] + '"')
    } catch {
      return m[1]
    }
  } catch {
    return ''
  }
}

function hubToken() {
  const envToken = process.env.TALON_HUB_TOKEN
  if (envToken) return envToken
  for (const dir of dataDirs()) {
    const token = readConfigToken(dir)
    if (token) return token
  }
  return ''
}

function installBase() {
  return String(process.env.TALON_INSTALL_BASE || INSTALL_BASE_DEFAULT).replace(/\/+$/, '')
}

function noTokenMessage() {
  return `没有 Talon hub 令牌。设置 TALON_HUB_TOKEN，或确认 hub 的 config.toml 在 ${dataDirs().join('、')} 之一。`
}

// ------------------------------------------------------------------ HTTP

function abortError(signal) {
  if (signal && signal.reason instanceof Error) return signal.reason
  const e = new Error('This operation was aborted')
  e.name = 'AbortError'
  return e
}

function requestJson(method, urlStr, body, { headers = {}, timeoutMs = 30000, signal } = {}) {
  return new Promise((resolve, reject) => {
    let settled = false
    let timer = null
    const cleanup = () => {
      if (timer) {
        clearTimeout(timer)
        timer = null
      }
    }
    const finish = (fn, value) => {
      if (settled) return
      settled = true
      cleanup()
      fn(value)
    }
    if (signal && signal.aborted) {
      finish(reject, abortError(signal))
      return
    }
    let url
    try {
      url = new URL(urlStr)
    } catch (e) {
      finish(reject, e)
      return
    }
    const lib = url.protocol === 'https:' ? https : http
    const payload = body === undefined || body === null ? null : Buffer.from(JSON.stringify(body), 'utf8')
    const reqHeaders = { Accept: 'application/json', ...headers }
    if (payload) {
      reqHeaders['Content-Type'] = 'application/json'
      reqHeaders['Content-Length'] = String(payload.length)
    }
    const reqOptions = { method, headers: reqHeaders }
    if (signal) reqOptions.signal = signal
    let req
    try {
      req = lib.request(url, reqOptions, (res) => {
        const chunks = []
        res.on('data', (chunk) => chunks.push(chunk))
        res.on('error', (err) => finish(reject, err))
        res.on('end', () => {
          const text = Buffer.concat(chunks).toString('utf8')
          let parsed = null
          if (text) {
            try {
              parsed = JSON.parse(text)
            } catch {
              parsed = text
            }
          }
          finish(resolve, { status: res.statusCode || 0, headers: res.headers, text, data: parsed })
        })
      })
    } catch (e) {
      finish(reject, e)
      return
    }
    req.on('error', (err) => {
      if (signal && signal.aborted) finish(reject, abortError(signal))
      else finish(reject, err)
    })
    timer = setTimeout(() => {
      const e = new Error('request timed out')
      e.name = 'TimeoutError'
      e.code = 'TIMEOUT'
      finish(reject, e)
      req.destroy(e)
    }, timeoutMs)
    if (timer.unref) timer.unref()
    if (payload) req.write(payload)
    req.end()
  })
}

async function hubCall(method, apiPath, body, { timeoutMs = 40000, signal } = {}) {
  const base = hubBase()
  const token = hubToken()
  if (!token && apiPath !== '/health') {
    return { ok: false, error: noTokenMessage() }
  }
  const headers = token ? { Authorization: `Bearer ${token}` } : {}
  try {
    const res = await requestJson(method, base + apiPath, body, { headers, timeoutMs, signal })
    if (res.status >= 200 && res.status < 300) {
      return { ok: true, status: res.status, data: res.data }
    }
    let code
    let message
    const parsed = res.data
    if (parsed && typeof parsed === 'object') {
      code = parsed.code ?? parsed.error?.code
      message = parsed.message ?? parsed.error?.message
      if (message === undefined && typeof parsed.error === 'string') message = parsed.error
      if (message === undefined && parsed.detail !== undefined) {
        message = typeof parsed.detail === 'string' ? parsed.detail : JSON.stringify(parsed.detail)
      }
      if (message === undefined) message = res.text || `HTTP ${res.status}`
    } else {
      message = res.text || `HTTP ${res.status}`
    }
    return { ok: false, status: res.status, code, error: message, data: parsed }
  } catch (e) {
    if (signal && signal.aborted) throw abortError(signal)
    if (e && e.name === 'AbortError') throw e
    return { ok: false, error: `${e?.name || 'Error'}: ${e?.message || String(e)}` }
  }
}

function errText(err, fallback = '未知错误') {
  if (err === undefined || err === null || err === '') return fallback
  if (typeof err === 'string') return err
  if (typeof err === 'object') {
    if (typeof err.message === 'string' && err.message) return err.message
    try {
      return JSON.stringify(err)
    } catch {
      return String(err)
    }
  }
  return String(err)
}

function addCode(out, r) {
  if (r && r.code !== undefined && r.code !== null && r.code !== '') out.code = String(r.code)
  return out
}

async function invoke(host, action, params, timeoutMs = 30000, session = DEFAULT_SESSION, signal) {
  const r = await hubCall('POST', '/invoke', {
    host,
    action,
    params,
    session,
    timeout_ms: timeoutMs,
  }, { timeoutMs: timeoutMs + 20000, signal })

  if (!r.ok) {
    const out = { success: false }
    if (r.code) out.code = r.code
    out.error = errText(r.error)
    return out
  }

  const d = r.data || {}
  const raw = typeof d.output === 'string' ? d.output : ''
  let payload
  let parsed = false
  if (action !== 'shell.exec') {
    const trimmed = raw.trim()
    if (trimmed.startsWith('{') || trimmed.startsWith('[')) {
      try {
        payload = JSON.parse(raw)
        parsed = true
      } catch {
        parsed = false
      }
    }
    if (parsed && payload && typeof payload === 'object' && !Array.isArray(payload) && payload.error) {
      const out = { success: false, error: errText(payload.error) }
      if (d.exit_code !== undefined && d.exit_code !== null) out.exit_code = d.exit_code
      return out
    }
  }

  const out = { success: Boolean(d.ok) }
  if (d.exit_code !== undefined && d.exit_code !== null) out.exit_code = d.exit_code
  if (d.duration_ms !== undefined && d.duration_ms !== null) out.duration_ms = d.duration_ms
  out.result = parsed ? payload : raw
  return out
}

// ------------------------------------------------------------------ schemas

const objSchema = (properties) => ({ type: 'object', additionalProperties: false, properties })

function stringArray() {
  return { type: 'array', items: { type: 'string' } }
}

const nodesOutSchema = objSchema({
  success: { type: 'boolean', required: true },
  count: { type: 'integer' },
  nodes: {
    type: 'array',
    items: objSchema({
      id: { type: 'string', required: true },
      name: { type: 'string' },
      status: { type: 'string' },
      online: { type: 'boolean' },
      platform: { type: 'string' },
      tags: stringArray(),
      caps: stringArray(),
    }),
  },
  error: { type: 'string' },
})

const execOutSchema = objSchema({
  success: { type: 'boolean', required: true },
  executed: { type: 'boolean' },
  host: { type: 'string' },
  exit_code: { type: 'integer' },
  duration_ms: { type: 'integer' },
  output: { type: 'string' },
  error: { type: 'string' },
  code: { type: 'string' },
})

const fsListOutSchema = objSchema({
  success: { type: 'boolean', required: true },
  path: { type: 'string' },
  count: { type: 'integer' },
  truncated_list: { type: 'boolean' },
  entries: {
    type: 'array',
    items: objSchema({
      name: { type: 'string', required: true },
      size: { type: 'integer' },
      dir: { type: 'boolean' },
      mod_time: { type: 'string' },
      mode: { type: 'string' },
    }),
  },
  error: { type: 'string' },
  code: { type: 'string' },
})

const fsReadOutSchema = objSchema({
  success: { type: 'boolean', required: true },
  path: { type: 'string' },
  size: { type: 'integer' },
  offset: { type: 'integer' },
  truncated: { type: 'boolean' },
  bytes: { type: 'integer' },
  next_offset: { type: 'integer' },
  encoding: { type: 'string' },
  content: { type: 'string' },
  note: { type: 'string' },
  error: { type: 'string' },
  code: { type: 'string' },
})

const fsWriteOutSchema = objSchema({
  success: { type: 'boolean', required: true },
  host: { type: 'string' },
  exit_code: { type: 'integer' },
  duration_ms: { type: 'integer' },
  result: { type: 'json' },
  error: { type: 'string' },
  code: { type: 'string' },
})

const screenshotOutSchema = objSchema({
  success: { type: 'boolean', required: true },
  host: { type: 'string' },
  width: { type: 'integer' },
  height: { type: 'integer' },
  format: { type: 'string' },
  scaled: { type: 'boolean' },
  bytes: { type: 'integer' },
  png_bytes: { type: 'integer' },
  path: { type: 'string' },
  hint: { type: 'string' },
  error: { type: 'string' },
  code: { type: 'string' },
})

const browserOutSchema = objSchema({
  success: { type: 'boolean', required: true },
  host: { type: 'string' },
  result: { type: 'json' },
  format: { type: 'string' },
  bytes: { type: 'integer' },
  path: { type: 'string' },
  hint: { type: 'string' },
  error: { type: 'string' },
  code: { type: 'string' },
})

const processOutSchema = objSchema({
  success: { type: 'boolean', required: true },
  host: { type: 'string' },
  op: { type: 'string' },
  result: { type: 'json' },
  next_offset: { type: 'integer' },
  running: { type: 'boolean' },
  process_id: { type: 'string' },
  pid: { type: 'integer' },
  error: { type: 'string' },
  code: { type: 'string' },
})

const computerOutSchema = objSchema({
  success: { type: 'boolean', required: true },
  host: { type: 'string' },
  action: { type: 'string' },
  result: { type: 'json' },
  error: { type: 'string' },
  code: { type: 'string' },
})

const notifyOutSchema = objSchema({
  success: { type: 'boolean', required: true },
  host: { type: 'string' },
  result: { type: 'json' },
  error: { type: 'string' },
  code: { type: 'string' },
})

// ------------------------------------------------------------------ renderers

function textBlock(text) {
  return [{ type: 'text', text }]
}

function renderFailure(label, value) {
  const code = value.code ? ` (${value.code})` : ''
  return textBlock(`${label}失败：${value.error || '未知错误'}${code}`)
}

function renderNodes(_args, value) {
  if (!value.success) return renderFailure('Talon 节点查询', value)
  const lines = [`Talon 节点（${value.count ?? 0}）：`]
  const nodes = value.nodes || []
  if (nodes.length === 0) lines.push('(没有节点)')
  for (const n of nodes) {
    const state = n.status === 'pending' ? '待批准' : n.online ? '在线' : '离线'
    const meta = []
    if (n.name && n.name !== n.id) meta.push(n.name)
    if (n.platform) meta.push('平台=' + n.platform)
    if (n.tags && n.tags.length) meta.push('标签=' + n.tags.join(','))
    if (n.caps && n.caps.length) meta.push('能力=' + n.caps.join(','))
    lines.push(`- ${n.id} [${state}]${meta.length ? ' ' + meta.join(' ') : ''}`)
  }
  return textBlock(lines.join('\n'))
}

function renderExec(_args, value) {
  const head = [
    `host=${value.host ?? '?'}`,
    `success=${value.success}`,
    `executed=${value.executed ?? '?'}`,
    `exit_code=${value.exit_code ?? '?'}`,
    `duration_ms=${value.duration_ms ?? '?'}`,
  ].join(' ')
  const parts = [head]
  if (!value.success && value.error) {
    parts.push(`error: ${value.error}${value.code ? ' (' + value.code + ')' : ''}`)
  }
  parts.push('--- output ---')
  parts.push(value.output !== undefined && value.output !== '' ? value.output : '(无输出)')
  return textBlock(parts.join('\n'))
}

function renderFsList(_args, value) {
  if (!value.success) return renderFailure('列目录', value)
  const lines = [`路径 ${value.path}：${value.count ?? 0} 项${value.truncated_list ? '（列表已截断）' : ''}`]
  for (const e of value.entries || []) {
    const kind = e.dir ? 'dir ' : 'file'
    lines.push(`- ${kind} ${e.name}${e.dir ? '' : ' (' + e.size + ' B)'}${e.mod_time ? ' ' + e.mod_time : ''}`)
  }
  return textBlock(lines.join('\n'))
}

function renderFsRead(_args, value) {
  if (!value.success) return renderFailure('读文件', value)
  const head = [
    `path=${value.path ?? '?'}`,
    `size=${value.size ?? '?'}`,
    `offset=${value.offset ?? 0}`,
    `bytes=${value.bytes ?? 0}`,
    `truncated=${Boolean(value.truncated)}`,
    `next_offset=${value.next_offset ?? '?'}`,
    `encoding=${value.encoding ?? '?'}`,
  ].join(' ')
  if (value.encoding === 'utf8') {
    return textBlock(`${head}\n--- content ---\n${value.content ?? ''}${value.note ? '\n(' + value.note + ')' : ''}`)
  }
  return textBlock(`${head}${value.note ? '\n' + value.note : ''}`)
}

function renderFsWrite(_args, value) {
  if (!value.success) return renderFailure('写文件', value)
  const head = `host=${value.host ?? '?'} success=true${value.exit_code !== undefined ? ' exit_code=' + value.exit_code : ''}${value.duration_ms !== undefined ? ' duration_ms=' + value.duration_ms : ''}`
  return textBlock(`${head}\n${JSON.stringify(value.result ?? null, null, 2)}`)
}

function renderScreenshot(_args, value) {
  if (!value.success) return renderFailure('截图', value)
  const meta = `host=${value.host ?? '?'} ${value.width ?? '?'}x${value.height ?? '?'} ${value.format ?? 'png'}${value.scaled ? ' (scaled)' : ''} ${value.bytes ?? 0} B`
  return textBlock(`${meta}\n已保存到：${value.path}\n${value.hint || ''}`.trim())
}

function renderBrowser(_args, value) {
  if (!value.success) return renderFailure('浏览器操作', value)
  if (value.path) {
    return textBlock(`host=${value.host ?? '?'} 截图 ${value.format ?? 'png'} ${value.bytes ?? 0} B\n已保存到：${value.path}\n${value.hint || ''}`.trim())
  }
  return textBlock(`host=${value.host ?? '?'} 浏览器操作成功\n${JSON.stringify(value.result ?? null, null, 2)}`)
}

function renderGenericSuccess(label, value) {
  if (!value.success) return renderFailure(label, value)
  const head = value.host ? `host=${value.host}` : ''
  return textBlock(`${label}成功${head ? ' ' + head : ''}\n${JSON.stringify(value.result ?? null, null, 2)}`)
}

function renderProcess(_args, value) {
  if (!value.success) return renderFailure('后台进程操作', value)
  const headParts = [`host=${value.host ?? '?'}`, `op=${value.op ?? '?'}`]
  if (value.process_id) headParts.push(`process_id=${value.process_id}`)
  if (value.pid !== undefined) headParts.push(`pid=${value.pid}`)
  if (value.next_offset !== undefined) headParts.push(`next_offset=${value.next_offset}`)
  if (value.running !== undefined) headParts.push(`running=${value.running}`)
  return textBlock(`${headParts.join(' ')}\n${JSON.stringify(value.result ?? null, null, 2)}`)
}

// ------------------------------------------------------------------ tool implementations

async function runNodes(_args, exec) {
  const r = await hubCall('GET', '/nodes', undefined, { timeoutMs: 10000, signal: exec?.signal })
  if (!r.ok) return { success: false, error: errText(r.error) }
  const nodes = Array.isArray(r.data) ? r.data : []
  const slim = nodes.map((n) => ({
    id: String(n?.id ?? ''),
    name: String(n?.name ?? ''),
    status: String(n?.status ?? ''),
    online: Boolean(n?.online),
    platform: String(n?.platform ?? ''),
    tags: Array.isArray(n?.tags) ? n.tags.map(String) : [],
    caps: Array.isArray(n?.caps) ? n.caps.map(String) : [],
  }))
  return { success: true, count: slim.length, nodes: slim }
}

async function runExec(args, exec) {
  const host = String(args.host ?? '').trim()
  const command = String(args.command ?? '').trim()
  if (!host) {
    return {
      success: false,
      executed: false,
      host,
      output: '',
      error: "缺少 host。先调 talon_nodes 拿节点 id，或传 host='local'。",
    }
  }
  if (!command) {
    return { success: false, executed: false, host, output: '', error: '缺少 command。' }
  }
  let timeoutMs = 20000
  if (args.timeout_ms !== undefined) {
    if (!Number.isInteger(args.timeout_ms)) {
      return { success: false, executed: false, host, output: '', error: 'timeout_ms 必须是整数。' }
    }
    timeoutMs = args.timeout_ms > 0 ? args.timeout_ms : 20000
  }
  const session = String(args.session ?? DEFAULT_SESSION).trim() || DEFAULT_SESSION
  const params = { command, timeout_ms: timeoutMs }
  if (args.cwd) params.cwd = String(args.cwd)

  const r = await invoke(host, 'shell.exec', params, timeoutMs, session, exec?.signal)
  const raw = r.result
  const output = typeof raw === 'string' ? raw : raw === undefined || raw === null ? '' : JSON.stringify(raw)
  let executed = r.exit_code !== undefined && r.exit_code !== null
  if (r.code === 'TIMEOUT') executed = true
  let executorError = null
  if (!r.success) {
    const text = typeof raw === 'string' ? raw.trim() : ''
    if (text.startsWith('{')) {
      try {
        const obj = JSON.parse(text)
        if (obj && typeof obj === 'object' && obj.source === 'executor' && obj.error) {
          executorError = String(obj.error)
          executed = false
        }
      } catch {
        /* not JSON */
      }
    }
  }

  const out = {
    success: Boolean(r.success),
    executed,
    host,
    output,
  }
  if (Number.isInteger(r.exit_code)) out.exit_code = r.exit_code
  if (Number.isInteger(r.duration_ms)) out.duration_ms = r.duration_ms
  if (!out.success) {
    if (executorError) out.error = executorError
    else if (typeof r.error === 'string' && r.error) out.error = r.error
    else if (r.error) out.error = errText(r.error)
    if (r.code) out.code = String(r.code)
    if (!out.error) {
      if (Number.isInteger(r.exit_code) && r.exit_code !== 0) {
        out.error = `命令返回非零退出码 ${r.exit_code}；output 是节点的输出（为空可能是启动失败）。`
      } else {
        out.error = '命令未能在节点上执行，详见 code/exit_code。'
      }
    }
  }
  return out
}

async function runFsList(args, exec) {
  const host = String(args.host ?? '').trim()
  const target = String(args.path ?? '').trim()
  if (!host || !target) return { success: false, error: '需要 host 和 path。' }
  const r = await invoke(host, 'fs.list', { path: target }, 30000, DEFAULT_SESSION, exec?.signal)
  if (!r.success) {
    const out = { success: false, error: errText(r.error) }
    return addCode(out, r)
  }
  const res = r.result && typeof r.result === 'object' && !Array.isArray(r.result) ? r.result : {}
  const entries = Array.isArray(res.entries) ? res.entries : []
  const head = entries.slice(0, 200).map((e) => {
    const item = {
      name: String(e?.name ?? ''),
      size: Number.isFinite(e?.size) ? e.size : 0,
      dir: Boolean(e?.dir),
      mod_time: String(e?.mod_time ?? ''),
    }
    if (typeof e?.mode === 'string') item.mode = e.mode
    return item
  })
  return {
    success: true,
    path: String(res.path ?? target),
    count: entries.length,
    truncated_list: Boolean(res.truncated) || entries.length > head.length,
    entries: head,
  }
}

function incompleteUtf8Tail(raw) {
  if (raw.length === 0) return 0
  let i = raw.length - 1
  let continuations = 0
  while (i >= 0 && continuations < 3 && (raw[i] & 0xc0) === 0x80) {
    i--
    continuations++
  }
  if (i < 0) return 0
  const lead = raw[i]
  let expected = 0
  if ((lead & 0x80) === 0) expected = 1
  else if ((lead & 0xe0) === 0xc0) expected = 2
  else if ((lead & 0xf0) === 0xe0) expected = 3
  else if ((lead & 0xf8) === 0xf0) expected = 4
  else expected = 0
  if (expected === 0) return 0
  const available = continuations + 1
  if (available < expected) return raw.length - i
  return 0
}

async function runFsRead(args, exec) {
  const host = String(args.host ?? '').trim()
  const target = String(args.path ?? '').trim()
  if (!host || !target) return { success: false, error: '需要 host 和 path。' }
  const params = { path: target }
  if (args.offset !== undefined) {
    if (!Number.isInteger(args.offset)) return { success: false, error: 'offset/limit 必须是整数。' }
    params.offset = args.offset
  }
  if (args.limit !== undefined) {
    if (!Number.isInteger(args.limit)) return { success: false, error: 'offset/limit 必须是整数。' }
    params.limit = args.limit
  }

  const r = await invoke(host, 'fs.read', params, 60000, DEFAULT_SESSION, exec?.signal)
  if (!r.success) {
    const out = { success: false, error: errText(r.error) }
    return addCode(out, r)
  }
  const res = r.result && typeof r.result === 'object' && !Array.isArray(r.result) ? r.result : {}
  let raw
  try {
    raw = Buffer.from(String(res.data ?? ''), 'base64')
  } catch (e) {
    return { success: false, error: `base64 decode failed: ${e?.message || e}` }
  }
  const baseOffset = Number.isFinite(res.offset) ? res.offset : 0
  const meta = {
    path: String(res.path ?? target),
    size: Number.isFinite(res.size) ? res.size : 0,
    offset: baseOffset,
    truncated: Boolean(res.truncated),
    bytes: raw.length,
    next_offset: baseOffset + raw.length,
  }
  let text
  try {
    text = new TextDecoder('utf-8', { fatal: true }).decode(raw)
  } catch {
    text = raw.toString('utf8')
    let bad = 0
    for (const ch of text) if (ch === '\uFFFD') bad++
    if (raw.includes(0) || bad > Math.max(16, Math.floor(text.length / 50))) {
      return {
        success: true,
        ...meta,
        encoding: 'binary',
        note: '非 UTF-8 内容，未返回正文；需要二进制可用 talon_exec 配合 certutil/base64。',
      }
    }
    let note = '读取边界切在多字节 UTF-8 字符中间；content 里的 U+FFFD 是替换字符。'
    const rollback = incompleteUtf8Tail(raw)
    if (rollback > 0) {
      meta.next_offset = baseOffset + raw.length - rollback
      note += ' next_offset 已回退到该字符起点。'
    }
    return { success: true, ...meta, encoding: 'utf8', content: text, note }
  }
  return { success: true, ...meta, encoding: 'utf8', content: text }
}

async function runFsWrite(args, exec) {
  const host = String(args.host ?? '').trim()
  const target = String(args.path ?? '').trim()
  if (!host || !target) return { success: false, host, error: '需要 host 和 path。' }
  if (args.content === undefined || args.content === null) {
    return { success: false, host, error: '缺少 content。' }
  }
  if (typeof args.content !== 'string') {
    return { success: false, host, error: 'content 必须是字符串（二进制请用 base64 编码）。' }
  }
  const params = {
    path: target,
    content: args.content,
    encoding: args.encoding || 'utf8',
    append: Boolean(args.append),
    mkdirs: args.mkdirs === undefined ? true : Boolean(args.mkdirs),
  }
  const r = await invoke(host, 'fs.write', params, 60000, DEFAULT_SESSION, exec?.signal)
  if (!r.success) {
    const out = { success: false, host, error: errText(r.error) }
    return addCode(out, r)
  }
  const out = { success: true, host, result: r.result }
  if (Number.isInteger(r.exit_code)) out.exit_code = r.exit_code
  if (Number.isInteger(r.duration_ms)) out.duration_ms = r.duration_ms
  return out
}

async function runScreenshot(args, exec) {
  const host = String(args.host ?? '').trim() || 'local'
  const params = {}
  const fmt = String(args.format ?? '').trim().toLowerCase()
  if (fmt) params.format = fmt
  if (Number.isInteger(args.max_width) && args.max_width > 0) params.max_width = args.max_width
  if (Number.isInteger(args.quality) && args.quality > 0) params.quality = args.quality

  const r = await invoke(host, 'screen.snapshot', params, 60000, DEFAULT_SESSION, exec?.signal)
  if (!r.success) {
    const out = { success: false, host, error: errText(r.error) }
    return addCode(out, r)
  }
  const res = r.result && typeof r.result === 'object' && !Array.isArray(r.result) ? r.result : {}
  const encoded = res.data
  if (typeof encoded !== 'string' || !encoded) {
    return { success: false, host, error: 'screen.snapshot 没有返回图像数据。' }
  }
  let imageBytes
  try {
    imageBytes = Buffer.from(encoded, 'base64')
  } catch (e) {
    return { success: false, host, error: `base64 decode failed: ${e?.message || e}` }
  }
  const outFmt = String(res.format || fmt || 'png').toLowerCase()
  const ext = outFmt === 'jpeg' ? 'jpg' : 'png'
  let savedPath
  try {
    fs.mkdirSync(SHOT_DIR, { recursive: true })
    savedPath = path.join(SHOT_DIR, `shot-${Date.now()}-${Math.random().toString(36).slice(2, 8)}.${ext}`)
    fs.writeFileSync(savedPath, imageBytes)
  } catch (e) {
    return { success: false, host, error: `保存截图失败: ${e?.message || e}` }
  }
  const out = {
    success: true,
    host,
    width: Number.isFinite(res.width) ? res.width : 0,
    height: Number.isFinite(res.height) ? res.height : 0,
    format: outFmt,
    scaled: Boolean(res.scaled),
    bytes: imageBytes.length,
    path: savedPath,
    hint: `用 read_image(file_path="${savedPath}") 查看画面`,
  }
  if (outFmt === 'png') out.png_bytes = imageBytes.length
  return out
}

async function runBrowser(args, exec) {
  const host = String(args.host ?? '').trim() || 'local'
  const action = String(args.action ?? '').trim().toLowerCase()
  const params = {}
  const endpoint = String(args.endpoint ?? '').trim()
  if (endpoint) params.endpoint = endpoint
  const targetId = String(args.target_id ?? '').trim()
  if (targetId) params.target_id = targetId

  if (action === 'tabs' || action === 'list') {
    params.op = 'targets'
  } else if (action === 'open' || action === 'navigate') {
    const url = String(args.url ?? '').trim()
    if (!url) return { success: false, host, error: 'action=open 需要 url。' }
    params.op = 'navigate'
    params.url = url
  } else if (action === 'snapshot') {
    params.op = 'snapshot'
    if (Number.isInteger(args.max_chars) && args.max_chars > 0) params.max_chars = args.max_chars
  } else if (action === 'screenshot') {
    params.op = 'screenshot'
    const fmt = String(args.format ?? '').trim().toLowerCase()
    if (fmt) params.format = fmt
    if (Number.isInteger(args.quality) && args.quality > 0) params.quality = args.quality
  } else if (action === 'evaluate') {
    const expression = args.expression === undefined || args.expression === null ? '' : String(args.expression)
    if (!expression.trim()) return { success: false, host, error: 'action=evaluate 需要 expression。' }
    params.op = 'evaluate'
    params.expression = expression
  } else if (action === 'act') {
    const kind = String(args.kind ?? '').trim().toLowerCase()
    if (kind !== 'click' && kind !== 'type') {
      return { success: false, host, error: 'action=act 需要 kind=click 或 kind=type。' }
    }
    const ref = args.ref
    if (ref === undefined || ref === null || String(ref).trim() === '') {
      return { success: false, host, error: 'action=act 需要 ref —— 先 snapshot，取 nodes[].ref。' }
    }
    params.op = kind
    params.ref = String(ref).trim()
    if (kind === 'type') {
      if (args.text === undefined || args.text === null) {
        return { success: false, host, error: 'kind=type 需要 text。' }
      }
      params.text = String(args.text)
    }
  } else {
    return {
      success: false,
      host,
      error: `不认识的 action: ${action || '(空)'}；可用 tabs / open / navigate / snapshot / screenshot / evaluate / act。`,
    }
  }

  const r = await invoke(host, 'browser.cdp', params, 60000, DEFAULT_SESSION, exec?.signal)
  if (!r.success) {
    const out = { success: false, host, error: errText(r.error) }
    return addCode(out, r)
  }
  const res = r.result
  if (params.op === 'screenshot') {
    const obj = res && typeof res === 'object' && !Array.isArray(res) ? res : {}
    const encoded = obj.data
    if (typeof encoded !== 'string' || !encoded) {
      return { success: false, host, error: 'browser.cdp 没有返回图像数据。' }
    }
    let imageBytes
    try {
      imageBytes = Buffer.from(encoded, 'base64')
    } catch (e) {
      return { success: false, host, error: `base64 decode failed: ${e?.message || e}` }
    }
    const fmt = String(obj.format ?? params.format ?? 'png').toLowerCase()
    const ext = fmt === 'jpeg' ? 'jpg' : 'png'
    let savedPath
    try {
      fs.mkdirSync(SHOT_DIR, { recursive: true })
      savedPath = path.join(SHOT_DIR, `browser-${Date.now()}-${Math.random().toString(36).slice(2, 8)}.${ext}`)
      fs.writeFileSync(savedPath, imageBytes)
    } catch (e) {
      return { success: false, host, error: `保存截图失败: ${e?.message || e}` }
    }
    return {
      success: true,
      host,
      format: fmt,
      bytes: imageBytes.length,
      path: savedPath,
      hint: `用 read_image(file_path="${savedPath}") 查看画面`,
    }
  }
  return { success: true, host, result: res }
}

async function runProcess(args, exec) {
  const host = String(args.host ?? '').trim()
  const op = String(args.op ?? '').trim().toLowerCase()
  if (!host) return { success: false, host, op, error: '缺少 host。先调 talon_nodes。' }
  if (!['start', 'list', 'log', 'kill'].includes(op)) {
    return { success: false, host, op, error: 'op 必须是 start / list / log / kill 之一。' }
  }
  const session = String(args.session ?? DEFAULT_SESSION).trim() || DEFAULT_SESSION
  const params = { session }
  if (op === 'start') {
    const command = String(args.command ?? '').trim()
    if (!command) return { success: false, host, op, error: 'start 需要 command。' }
    params.command = command
    if (args.name) params.name = String(args.name)
    if (args.cwd) params.cwd = String(args.cwd)
  } else {
    const processId = String(args.process_id ?? '').trim()
    if ((op === 'log' || op === 'kill') && !processId) {
      return { success: false, host, op, error: `${op} 需要 process_id。` }
    }
    if (processId) params.process_id = processId
    if (op === 'log') {
      if (args.offset !== undefined && !Number.isInteger(args.offset)) {
        return { success: false, host, op, error: 'offset 必须是整数。' }
      }
      params.offset = args.offset ?? 0
    }
  }

  const r = await invoke(host, `process.${op}`, params, 30000, session, exec?.signal)
  if (!r.success) {
    const out = { success: false, host, op, error: errText(r.error) }
    return addCode(out, r)
  }
  const out = { success: true, host, op, result: r.result }
  const res = r.result && typeof r.result === 'object' && !Array.isArray(r.result) ? r.result : null
  if (res) {
    if (op === 'log') {
      if (Number.isInteger(res.next_offset)) out.next_offset = res.next_offset
      if (typeof res.running === 'boolean') out.running = res.running
    }
    if (op === 'start') {
      if (typeof res.process_id === 'string') out.process_id = res.process_id
      if (Number.isInteger(res.pid)) out.pid = res.pid
    }
  }
  return out
}

async function runComputer(args, exec) {
  const host = String(args.host ?? '').trim()
  const action = String(args.action ?? '').trim().toLowerCase()
  if (!host) return { success: false, host, action, error: '缺少 host。' }
  if (!['click', 'type', 'key', 'scroll', 'drag'].includes(action)) {
    return { success: false, host, action, error: 'action 必须是 click / type / key / scroll / drag。' }
  }
  const params = { action }
  for (const key of ['x', 'y', 'count', 'delta', 'from_x', 'from_y', 'to_x', 'to_y', 'duration_ms']) {
    if (args[key] !== undefined && args[key] !== null) params[key] = args[key]
  }
  for (const key of ['button', 'text', 'keys', 'lease_id']) {
    if (args[key]) params[key] = String(args[key])
  }
  if (action === 'click' && (params.x === undefined || params.y === undefined)) {
    return { success: false, host, action, error: 'click 需要 x 和 y（虚拟桌面绝对坐标）。' }
  }
  if (action === 'drag' && ['from_x', 'from_y', 'to_x', 'to_y'].some((k) => params[k] === undefined)) {
    return { success: false, host, action, error: 'drag 需要 from_x / from_y / to_x / to_y。' }
  }
  const session = String(args.session ?? DEFAULT_SESSION).trim() || DEFAULT_SESSION
  const r = await invoke(host, 'computer.act', params, 30000, session, exec?.signal)
  if (!r.success) {
    const out = { success: false, host, action, error: errText(r.error) }
    return addCode(out, r)
  }
  return { success: true, host, action, result: r.result }
}

async function runNotify(args, exec) {
  const host = String(args.host ?? '').trim()
  const title = String(args.title ?? '').trim()
  const body = String(args.body ?? '').trim()
  if (!host) return { success: false, host, error: '缺少 host。' }
  if (!title || !body) return { success: false, host, error: 'title 和 body 都必须提供。' }
  const params = { title, body }
  if (args.sound !== undefined) params.sound = Boolean(args.sound)
  if (args.duration) params.duration = String(args.duration)
  const session = String(args.session ?? DEFAULT_SESSION).trim() || DEFAULT_SESSION
  const r = await invoke(host, 'notify', params, 15000, session, exec?.signal)
  if (!r.success) {
    const out = { success: false, host, error: errText(r.error) }
    return addCode(out, r)
  }
  return { success: true, host, result: r.result }
}

// ------------------------------------------------------------------ tool table

const TOOL_SPECS = [
  {
    name: 'talon_nodes',
    description:
      "列出 Talon 里所有节点及其在线状态、标签、声明的能力。" +
      "在执行远程命令前先用它确认目标节点 id；host='local' 表示 hub 所在的这台机器。",
    parameters: {},
    outputSchema: nodesOutSchema,
    render: renderNodes,
    execute: runNodes,
  },
  {
    name: 'talon_exec',
    description:
      "在一台 Talon 节点上执行 shell 命令并返回输出。" +
      "host 用 talon_nodes 返回的 id，或用 'local' 表示 hub 所在机器。" +
      "Windows 节点走 PowerShell，Linux 节点走 bash。" +
      "返回里 success 表示退出码为 0；executed 表示命令确实在节点上启动。" +
      "命令非零退出时是 success=false、executed=true，output 仍然有效。" +
      "适合需要在别的机器上查状态、跑命令的场景；服务器本机的日常操作用 terminal 工具更直接。",
    parameters: {
      host: { type: 'string', required: true, description: "节点 id，或 'local'" },
      command: { type: 'string', required: true, description: '要执行的命令' },
      cwd: { type: 'string', description: '工作目录（可选）' },
      timeout_ms: { type: 'integer', description: '超时毫秒，默认 20000' },
      session: { type: 'string', description: '调用来源标识，用于审计，默认 dsh' },
    },
    outputSchema: execOutSchema,
    render: renderExec,
    execute: runExec,
  },
  {
    name: 'talon_fs_list',
    description:
      "列出远端节点上某个目录的内容（名称、大小、是否目录、修改时间）。" +
      "路径不做根目录限制：node 进程有权限的任意目录都可访问。只对受信节点使用。",
    parameters: {
      host: { type: 'string', required: true, description: "节点 id 或 'local'" },
      path: { type: 'string', required: true, description: '绝对路径' },
    },
    outputSchema: fsListOutSchema,
    render: renderFsList,
    execute: runFsList,
  },
  {
    name: 'talon_fs_read',
    description:
      "读取远端节点上的文件。默认只读前 512 KB，大文件用 offset 分段读。" +
      "offset 是字节偏移，不是字符；UTF-8 文件可能被切在多字节字符中间，" +
      "继续读请用返回的 next_offset。文本直接返回正文；二进制返回长度提示。" +
      "路径不做根目录限制：node 进程有权限的任意文件都可读。只对受信节点使用。",
    parameters: {
      host: { type: 'string', required: true, description: "节点 id 或 'local'" },
      path: { type: 'string', required: true, description: '绝对路径' },
      offset: { type: 'integer', description: '字节偏移，默认 0' },
      limit: { type: 'integer', description: '最多读多少字节，默认 524288，上限 4 MiB' },
    },
    outputSchema: fsReadOutSchema,
    render: renderFsRead,
    execute: runFsRead,
  },
  {
    name: 'talon_fs_write',
    description:
      "在远端节点上写文件。单次上限 3 MiB；更大的内容用 append=true 分块续写。" +
      "encoding 支持 utf8（默认）和 base64（写二进制）。" +
      "内容里大量控制字符会让 JSON 转义膨胀到超过 hub 请求体上限，" +
      "这种情况改用 encoding=base64 传。" +
      "append=true 时文件不存在会被创建；mkdirs 只控制是否创建父目录（默认 true），" +
      "所以分块续写的第一块也可以直接用 append=true。" +
      "路径不做根目录限制：node 进程有权限的任意路径都可写。只对受信节点使用。",
    parameters: {
      host: { type: 'string', required: true, description: "节点 id 或 'local'" },
      path: { type: 'string', required: true, description: '绝对路径' },
      content: { type: 'string', required: true, description: '文件内容' },
      encoding: { type: 'string', description: 'utf8（默认）或 base64' },
      append: { type: 'boolean', description: '追加而不是覆盖' },
      mkdirs: { type: 'boolean', description: '自动创建父目录，默认 true' },
    },
    outputSchema: fsWriteOutSchema,
    render: renderFsWrite,
    execute: runFsWrite,
  },
  {
    name: 'talon_screenshot',
    description:
      "截取远端 Windows 节点的当前屏幕，存成本地图片并返回路径。" +
      "默认 PNG 原始尺寸；弱网下建议 format='jpeg', max_width=1280, quality=80。" +
      "返回的 path 可以直接交给 read_image 查看画面。" +
      "仅 Windows 节点支持；Session 0 或锁屏会报错。",
    parameters: {
      host: { type: 'string', description: "节点 id，默认 'local'" },
      format: {
        type: 'string',
        enum: ['png', 'jpeg'],
        description: '图片格式，默认 png；jpeg 体积更小，适合弱网',
      },
      max_width: {
        type: 'integer',
        description: '等比缩放到这个宽度；0 或不传 = 原始尺寸',
      },
      quality: {
        type: 'integer',
        description: 'jpeg 质量 1-100，默认 80；仅 jpeg 生效',
      },
    },
    outputSchema: screenshotOutSchema,
    render: renderScreenshot,
    execute: runScreenshot,
  },
  {
    name: 'talon_browser',
    description:
      "在节点的浏览器里按 DOM 操作页面：连节点上已经开着的调试端口" +
      "（Edge/Chrome 加 --remote-debugging-port 启动），不走屏幕坐标，" +
      "所以分辨率、窗口遮挡、页面滚动位置都不影响，也能复用已登录态。" +
      "action：tabs（列标签页）/ open、navigate（跳转）/ snapshot（取 AX 树和可点的 ref）/ " +
      "screenshot（截图存本地并返回 path）/ evaluate（跑 JS）/ " +
      "act（kind=click 或 type，配 ref）。" +
      "典型用法：先 snapshot 拿 nodes[].ref，再 act kind=click ref=<那个值>。" +
      "节点上没有开调试端口会返回 CDP_UNREACHABLE。",
    parameters: {
      host: { type: 'string', description: "节点 id，默认 'local'" },
      action: {
        type: 'string',
        required: true,
        enum: ['tabs', 'list', 'open', 'navigate', 'snapshot', 'screenshot', 'evaluate', 'act'],
        description: '要做的动作',
      },
      url: { type: 'string', description: 'open / navigate 的地址' },
      expression: { type: 'string', description: 'evaluate 的 JS 表达式' },
      kind: { type: 'string', enum: ['click', 'type'], description: 'act 的子动作' },
      ref: { type: 'string', description: 'act 的目标元素，来自 snapshot 的 nodes[].ref' },
      text: { type: 'string', description: 'kind=type 时要输入的文本' },
      endpoint: { type: 'string', description: '调试端口，默认 http://127.0.0.1:9222' },
      target_id: { type: 'string', description: '标签页 id，默认第一个 page' },
      format: { type: 'string', enum: ['png', 'jpeg'], description: '截图格式，默认 png' },
      quality: { type: 'integer', description: 'jpeg 质量 1-100' },
      max_chars: { type: 'integer', description: 'snapshot 文本树的截断长度，默认 8000' },
    },
    outputSchema: browserOutSchema,
    render: renderBrowser,
    execute: runBrowser,
  },
  {
    name: 'talon_process',
    description:
      "在节点上托管后台进程：start 起一个长跑进程并立刻返回 process_id；" +
      "list 列出同 session 的进程；log 按 offset 增量拉输出；kill 结束进程树。" +
      "适合跑长时间任务、守护脚本、需要事后看日志的命令，不占用 talon_exec 的同步等待。" +
      "process_id 只在 node 进程存活期间有效，node 重启后失效。",
    parameters: {
      host: { type: 'string', required: true, description: "节点 id 或 'local'" },
      op: {
        type: 'string',
        required: true,
        enum: ['start', 'list', 'log', 'kill'],
        description: '操作类型',
      },
      command: { type: 'string', description: 'op=start 时要跑的命令' },
      name: { type: 'string', description: 'op=start 时的可读标签' },
      cwd: { type: 'string', description: 'op=start 时的工作目录' },
      process_id: { type: 'string', description: 'op=log/kill 时的进程 id' },
      offset: { type: 'integer', description: 'op=log 时的字节游标，用上次返回的 next_offset' },
      session: { type: 'string', description: '隔离标识，默认 dsh' },
    },
    outputSchema: processOutSchema,
    render: renderProcess,
    execute: runProcess,
  },
  {
    name: 'talon_computer',
    description:
      "在节点上操作鼠标键盘：click / type / key / scroll / drag。" +
      "坐标是虚拟桌面的绝对坐标（与 talon_screenshot 的画面一致）。" +
      "type 支持中文（走 SendInput 的 Unicode 通道）。key 用 '+' 组合，如 ctrl+shift+esc、alt+f4。" +
      "锁屏或无输入桌面会返回 DESKTOP_LOCKED，不会假装成功。" +
      "屏幕被其他 session 持租约时会返回 LEASE_HELD。",
    parameters: {
      host: { type: 'string', required: true, description: "节点 id 或 'local'" },
      action: {
        type: 'string',
        required: true,
        enum: ['click', 'type', 'key', 'scroll', 'drag'],
      },
      x: { type: 'integer', description: 'click/scroll 的屏幕 x' },
      y: { type: 'integer', description: 'click/scroll 的屏幕 y' },
      button: { type: 'string', description: 'left（默认）/ right / middle' },
      count: { type: 'integer', description: '点击次数，1 或 2' },
      text: { type: 'string', description: 'action=type 时输入的文字' },
      keys: { type: 'string', description: 'action=key 时的组合键，如 ctrl+a' },
      delta: { type: 'integer', description: '滚轮格数，正数向上、负数向下' },
      from_x: { type: 'integer', description: 'drag 起点 x' },
      from_y: { type: 'integer', description: 'drag 起点 y' },
      to_x: { type: 'integer', description: 'drag 终点 x' },
      to_y: { type: 'integer', description: 'drag 终点 y' },
      duration_ms: { type: 'integer', description: 'drag 持续时间，默认 300' },
      lease_id: { type: 'string', description: '可选：持有中的屏幕租约 id' },
      session: { type: 'string', description: '调用来源标识，默认 dsh' },
    },
    outputSchema: computerOutSchema,
    render: (_args, value) => renderGenericSuccess('桌面操作', value),
    execute: runComputer,
  },
  {
    name: 'talon_notify',
    description:
      "在节点上弹一条系统通知（托盘气泡 / toast）。" +
      "适合告知用户任务完成、需要确认、或长任务的关键节点。" +
      "无可用通知通道（没有桌面外壳）时返回 NOTIFY_UNAVAILABLE。",
    parameters: {
      host: { type: 'string', required: true, description: "节点 id 或 'local'" },
      title: { type: 'string', required: true, description: '标题，最长 64 字符' },
      body: { type: 'string', required: true, description: '正文，最长 256 字符' },
      sound: { type: 'boolean', description: '是否提示音，默认 true' },
      duration: { type: 'string', enum: ['short', 'long'], description: '显示时长' },
      session: { type: 'string', description: '调用来源标识，默认 dsh' },
    },
    outputSchema: notifyOutSchema,
    render: (_args, value) => renderGenericSuccess('系统通知', value),
    execute: runNotify,
  },
]

// ------------------------------------------------------------------ web proxy

function sendJson(res, status, payload) {
  if (res.writableEnded) return
  const body = JSON.stringify(payload)
  res.statusCode = status
  res.setHeader('Content-Type', 'application/json; charset=utf-8')
  res.setHeader('Cache-Control', 'no-store')
  res.setHeader('X-Content-Type-Options', 'nosniff')
  res.end(body)
}

async function readJsonBody(req, limit = 8 << 20) {
  const chunks = []
  let size = 0
  for await (const chunk of req) {
    size += chunk.length
    if (size > limit) {
      const err = new Error('request body too large')
      err.code = 'TOO_LARGE'
      throw err
    }
    chunks.push(chunk)
  }
  if (chunks.length === 0) return {}
  const text = Buffer.concat(chunks).toString('utf8').trim()
  if (!text) return {}
  return JSON.parse(text)
}

function isLoopbackRequest(req) {
  const addr = req.socket?.remoteAddress || ''
  return addr === '127.0.0.1' || addr === '::1' || addr === '::ffff:127.0.0.1' || addr === ''
}

async function handleApiRequest(req, res, webCtx) {
  const connection = typeof webCtx.get === 'function' ? webCtx.get('connection') : undefined
  if (connection && typeof connection.requestRejection === 'function') {
    let rejection
    try {
      rejection = connection.requestRejection(req)
    } catch {
      rejection = 403
    }
    if (rejection) {
      sendJson(res, rejection, { ok: false, error: 'unauthorized' })
      return
    }
  } else if (!isLoopbackRequest(req)) {
    sendJson(res, 403, { ok: false, error: 'forbidden' })
    return
  }

  const method = String(req.method || 'GET').toUpperCase()
  const url = new URL(String(req.url || '/'), 'http://localhost')
  const pathname = url.pathname
  if (!pathname.startsWith(API_PREFIX)) {
    sendJson(res, 404, { ok: false, error: 'not found' })
    return
  }
  let sub = pathname.slice(API_PREFIX.length)
  if (!sub) sub = '/'

  const okOrError = (r, extra = {}) => {
    if (r.ok) return { ok: true, ...extra }
    const out = { ok: false, error: errText(r.error), ...extra }
    if (r.code) out.code = r.code
    if (r.status !== undefined) out.status = r.status
    return out
  }

  if (sub === '/health' && method === 'GET') {
    const r = await hubCall('GET', '/health', undefined, { timeoutMs: 5000 })
    if (r.ok) {
      sendJson(res, 200, { ok: true, hub: r.data, url: hubBase() })
    } else {
      sendJson(res, 200, { ok: false, error: errText(r.error), url: hubBase() })
    }
    return
  }

  if (sub === '/config' && method === 'GET') {
    sendJson(res, 200, {
      hub: hubBase(),
      has_token: Boolean(hubToken()),
      data_dirs: dataDirs(),
      install_base: installBase(),
    })
    return
  }

  if (sub === '/nodes' && method === 'GET') {
    const r = await hubCall('GET', '/nodes', undefined, { timeoutMs: 10000 })
    if (r.ok) {
      sendJson(res, 200, { ok: true, nodes: Array.isArray(r.data) ? r.data : [] })
    } else {
      sendJson(res, 200, { ok: false, error: errText(r.error), nodes: [] })
    }
    return
  }

  if (sub === '/pair/code' && method === 'POST') {
    let body = {}
    try {
      body = await readJsonBody(req)
    } catch (e) {
      sendJson(res, 400, { ok: false, error: `请求体无效：${e.message}` })
      return
    }
    const payload = {}
    if (body && typeof body === 'object' && typeof body.name === 'string' && body.name.trim()) {
      payload.name = body.name.trim().slice(0, 64)
    }
    const r = await hubCall('POST', '/pair/code', payload, { timeoutMs: 10000 })
    if (r.status === 404) {
      sendJson(res, 200, { ok: false, error: 'hub 不支持配对码接口（版本较旧）' })
      return
    }
    if (r.ok) sendJson(res, 200, { ok: true, code: r.data })
    else sendJson(res, 200, okOrError(r))
    return
  }

  if (sub === '/invoke' && method === 'POST') {
    let body
    try {
      body = await readJsonBody(req)
    } catch (e) {
      sendJson(res, e.code === 'TOO_LARGE' ? 413 : 400, { ok: false, error: `请求体无效：${e.message}` })
      return
    }
    if (!body || typeof body !== 'object' || Array.isArray(body)) {
      sendJson(res, 400, { ok: false, error: '请求体必须是 JSON 对象' })
      return
    }
    const host = typeof body.host === 'string' ? body.host : ''
    if (!host) {
      sendJson(res, 400, { ok: false, error: '缺少 host' })
      return
    }
    const action = typeof body.action === 'string' && body.action ? body.action : 'shell.exec'
    const params = body.params && typeof body.params === 'object' && !Array.isArray(body.params) ? body.params : {}
    const session = typeof body.session === 'string' && body.session ? body.session : 'dsh-ui'
    let timeoutMs = 30000
    if (body.timeout_ms !== undefined) {
      const n = Number(body.timeout_ms)
      if (!Number.isFinite(n) || n <= 0) {
        sendJson(res, 400, { ok: false, error: 'timeout_ms 必须是正数' })
        return
      }
      timeoutMs = Math.floor(n)
    }
    const r = await hubCall('POST', '/invoke', {
      host,
      action,
      params,
      session,
      timeout_ms: timeoutMs,
    }, { timeoutMs: timeoutMs + 20000 })
    if (r.ok) sendJson(res, 200, { ok: true, result: r.data })
    else sendJson(res, 200, okOrError(r))
    return
  }

  if (sub === '/admin/token/reset' && method === 'POST') {
    const r = await hubCall('POST', '/admin/token/reset', {}, { timeoutMs: 15000 })
    if (r.ok) sendJson(res, 200, { ok: true, result: r.data })
    else sendJson(res, 200, okOrError(r))
    return
  }

  const nodeMatch = sub.match(/^\/nodes\/([^/]+)(?:\/(approve|reject|tags))?$/)
  if (nodeMatch) {
    let nodeId
    try {
      nodeId = decodeURIComponent(nodeMatch[1])
    } catch {
      sendJson(res, 400, { ok: false, error: '节点 id 编码无效' })
      return
    }
    const action = nodeMatch[2]
    if (action === 'approve' || action === 'reject') {
      if (method !== 'POST') {
        sendJson(res, 405, { ok: false, error: 'method not allowed' })
        return
      }
      const r = await hubCall('POST', `/nodes/${encodeURIComponent(nodeId)}/${action}`, {}, { timeoutMs: 15000 })
      if (r.ok) sendJson(res, 200, { ok: true, result: r.data })
      else if (action === 'reject' && r.status === 404) {
        sendJson(res, 200, { ok: false, error: 'hub 不支持拒绝接口（版本较旧）' })
      } else {
        sendJson(res, 200, okOrError(r))
      }
      return
    }
    if (action === 'tags') {
      if (method !== 'PATCH' && method !== 'POST') {
        sendJson(res, 405, { ok: false, error: 'method not allowed' })
        return
      }
      let body
      try {
        body = await readJsonBody(req)
      } catch (e) {
        sendJson(res, 400, { ok: false, error: `请求体无效：${e.message}` })
        return
      }
      if (!body || !Array.isArray(body.tags) || body.tags.some((t) => typeof t !== 'string')) {
        sendJson(res, 400, { ok: false, error: 'tags 必须是字符串数组' })
        return
      }
      const tags = body.tags.map((t) => t.trim()).filter(Boolean)
      const r = await hubCall('PATCH', `/nodes/${encodeURIComponent(nodeId)}`, { tags }, { timeoutMs: 15000 })
      if (r.ok) sendJson(res, 200, { ok: true, result: r.data })
      else sendJson(res, 200, okOrError(r))
      return
    }
    if (method === 'DELETE') {
      const r = await hubCall('DELETE', `/nodes/${encodeURIComponent(nodeId)}`, undefined, { timeoutMs: 15000 })
      if (r.ok) sendJson(res, 200, { ok: true, result: r.data })
      else sendJson(res, 200, okOrError(r))
      return
    }
  }

  sendJson(res, 404, { ok: false, error: 'not found' })
}

// ------------------------------------------------------------------ apply

export function apply(ctx, config) {
  void config
  for (const spec of TOOL_SPECS) {
    ctx.tools.register(defineTool({
      name: spec.name,
      description: spec.description,
      parameters: spec.parameters,
      output: {
        schema: spec.outputSchema,
        render: spec.render,
      },
      async execute(args, exec) {
        return spec.execute(args, exec)
      },
    }))
  }

  // Optional dependency: the webServer only exists in GUI profiles. In headless
  // profiles this child fiber stays pending, while all tools keep working.
  ctx.inject(['webServer'], (webCtx) => {
    const webServer = webCtx.webServer
    if (!webServer || typeof webServer.register !== 'function') return
    webCtx.effect(() => webServer.register({
      kind: 'prefix',
      path: API_PREFIX,
      handler: (req, res) => {
        handleApiRequest(req, res, webCtx).catch((e) => {
          try {
            sendJson(res, 500, { ok: false, error: `${e?.name || 'Error'}: ${e?.message || String(e)}` })
          } catch {
            /* response already gone */
          }
        })
      },
    }), 'talon: /talon-api proxy')
  })
}
