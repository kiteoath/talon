// Pure presentation helpers shared by the hub pages.
//
// Everything in this file is deliberately free of uni-app / Wails APIs so the
// action matrix, the mutually-exclusive node counts, the relative time and the
// role wording can be unit-tested with plain Node:
//
//   node ui/lib/hubModel.test.mjs
//
// Keep this file ES-module JavaScript inside a .ts extension: no TypeScript
// annotations, so Node can both `--check` it and run the tests without a build
// step while the uni-app x project keeps a native TypeScript import.

/**
 * Action matrix for one hub node row.
 *
 * pending  -> approve / reject
 * approved -> remove
 * rejected -> re-approve / remove
 * local    -> nothing (built-in node is not manageable from this table)
 *
 * The frontend owns this matrix on purpose: the management API keeps returning
 * its historical canApprove/canReject flags for compatibility, but the table
 * must never offer "拒绝" on an already approved row.
 *
 * @param {string} status node status: pending | approved | rejected
 * @param {boolean} isLocal true for the built-in "local" node
 * @returns {{canApprove: boolean, canReject: boolean, canRemove: boolean}}
 */
export function nodeActions(status, isLocal) {
	if (isLocal) {
		return { canApprove: false, canReject: false, canRemove: false }
	}
	const s = String(status === null || status === undefined ? '' : status).trim().toLowerCase()
	if (s === 'pending') {
		return { canApprove: true, canReject: true, canRemove: false }
	}
	if (s === 'rejected') {
		return { canApprove: true, canReject: false, canRemove: true }
	}
	// approved, and legacy records without an explicit status, may only be
	// removed here; approving them again would be a no-op at best.
	return { canApprove: false, canReject: false, canRemove: true }
}

function countOf(value) {
	const n = Number(value)
	if (!Number.isFinite(n) || n <= 0) {
		return 0
	}
	return Math.floor(n)
}

/**
 * Split node counters into three mutually exclusive buckets.
 *
 * The hub overview used to compute offline = total - online, which counted
 * pending nodes twice and made online + pending + offline exceed total.
 * Here offline = total - online - pending (clamped at zero).
 *
 * @param {number} total
 * @param {number} online
 * @param {number} pending
 * @returns {{total: number, online: number, pending: number, offline: number}}
 */
export function splitCounts(total, online, pending) {
	const t = countOf(total)
	// "待批" wins over "在线": a connected node that still needs approval is
	// shown as pending, not as usable online capacity. The backend's online
	// counter includes such nodes, so cap online by the remaining slots after
	// pending to keep the three buckets mutually exclusive.
	const p = Math.min(countOf(pending), t)
	const o = Math.min(countOf(online), t - p)
	return {
		total: t,
		online: o,
		pending: p,
		offline: Math.max(t - o - p, 0)
	}
}

/**
 * Human relative time for a Unix timestamp in seconds.
 *
 * @param {number} lastSeen Unix seconds; 0/empty means "never seen"
 * @param {number} [now] Unix seconds; defaults to the current clock
 * @returns {string}
 */
export function relativeTime(lastSeen, now) {
	const ts = Number(lastSeen)
	if (!Number.isFinite(ts) || ts <= 0) {
		return '从未在线'
	}
	let base = Number(now)
	if (!Number.isFinite(base) || base <= 0) {
		base = Math.floor(Date.now() / 1000)
	}
	const diff = Math.max(0, Math.floor(base - ts))
	if (diff < 60) {
		return '刚刚'
	}
	if (diff < 3600) {
		return Math.floor(diff / 60) + ' 分钟前'
	}
	if (diff < 86400) {
		return Math.floor(diff / 3600) + ' 小时前'
	}
	return Math.floor(diff / 86400) + ' 天前'
}

/**
 * Hub-flavoured empty log text.
 *
 * GetLogs() is shared by node and hub and its fallback message says
 * "启动节点后这里会自动出现". The hub page must not tell the operator to
 * start a node, so rewrite that phrase locally without touching the backend.
 *
 * @param {string} message LogInfo.message from the backend
 * @returns {string}
 */
export function hubLogEmptyText(message) {
	const raw = String(message === null || message === undefined ? '' : message).trim()
	if (!raw) {
		return 'Hub 启动后，这里会自动出现最新日志。'
	}
	return raw.replace(/启动节点后这里会自动出现/g, 'Hub 启动后这里会自动出现')
}

/**
 * Whether a running hub overview carries a problem that must stay visible.
 *
 * Hub can be up while /nodes is unreadable (missing token, API error). In that
 * case the backend fills Detail with the reason but the page used to hide it
 * unless running=false, showing a misleading 0/0/0/0 statistic.
 *
 * @param {{running?: boolean, tokenConfigured?: boolean, detail?: string}} info
 * @returns {boolean}
 */
export function overviewHasProblem(info) {
	if (!info || !info.running) {
		return false
	}
	if (!info.tokenConfigured) {
		return true
	}
	const detail = String(info.detail === null || info.detail === undefined ? '' : info.detail)
	return detail.indexOf('失败') >= 0 ||
		detail.indexOf('没有 node_token') >= 0 ||
		detail.indexOf('无法读取') >= 0 ||
		detail.indexOf('无法连接') >= 0
}

/**
 * Why the hub node list is empty even though the hub is running.
 *
 * ListNodes() returns running=true with an empty Nodes slice and a Message for
 * both a genuinely empty hub and a failed read (missing token or /nodes error).
 * Only the latter has a message that does not describe the empty state; the
 * page must show that reason instead of "还没有节点接入".
 *
 * @param {{running?: boolean, nodes?: any[], message?: string}|null} list
 * @returns {string} the error reason, or '' when this is a real empty list
 */
export function nodeListProblem(list) {
	if (!list || !list.running) {
		return ''
	}
	const nodes = Array.isArray(list.nodes) ? list.nodes : []
	if (nodes.length > 0) {
		return ''
	}
	const message = String(list.message === null || list.message === undefined ? '' : list.message).trim()
	if (message === '' || message.indexOf('还没有节点') >= 0) {
		return ''
	}
	return message
}

/**
 * Wording shown for the hub config's "上次保存" row.
 *
 * GetHubConfig reports the config.toml mtime as last_saved_at (empty when the
 * file does not exist). The frontend must not cache it locally, so this helper
 * turns the backend value into the final label on every load.
 *
 * @param {string|null|undefined} value last_saved_at from GetHubConfig
 * @returns {string}
 */
export function formatLastSaved(value) {
	const s = String(value === null || value === undefined ? '' : value).trim()
	if (s === '') {
		return '从未保存'
	}
	return s
}

/**
 * Confirmation text for removing a hub node. The destructive result must be
 * spelled out before the second click executes the DELETE.
 *
 * @param {string} name node display name
 * @returns {string}
 */
export function removeConfirmText(name) {
	const label = String(name === null || name === undefined ? '' : name).trim()
	const target = label === '' ? '该节点' : '节点 ' + label
	return '确定移除' + target + '？移除后该节点会断开连接、审批记录被删除；节点若还在运行会以待批准状态重新连回来。再次点击「确认移除」才会执行。'
}

/** Built-in local node hint; used as both visible hint and view title. */
export const LOCAL_NODE_HINT = '内置本机节点，不可操作'
