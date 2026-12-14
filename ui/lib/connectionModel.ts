// Pure helpers for the connection page's tag editor and connection options.
//
// No uni-app / Wails APIs live here: Node can test this file directly.
//
//   node ui/lib/connectionModel.test.mjs
//
// Keep this file ES-module JavaScript inside a .ts extension (same approach as
// hubModel.ts / drafts.ts) so uni-app can import it natively and Node can run
// it without a build step.

export const MAX_TAGS = 8
export const MAX_TAG_LENGTH = 24
export const TAG_HISTORY_LIMIT = 10
export const TAG_HISTORY_KEY = 'talon.nodeTags.history'

function tagLength(tag) {
	return Array.from(String(tag || '')).length
}

/**
 * Split a free-form input into tag candidates. Commas (ASCII and Chinese),
 * newlines and surrounding whitespace are treated as separators; empty
 * entries are dropped.
 */
export function splitTagInput(raw) {
	const text = String(raw === null || raw === undefined ? '' : raw)
	const parts = text.split(/[,，\r\n]+/)
	const out = []
	for (let i = 0; i < parts.length; i++) {
		const tag = parts[i].trim()
		if (tag !== '') {
			out.push(tag)
		}
	}
	return out
}

/**
 * Append tags parsed from raw to the current list. Existing duplicates and
 * duplicates inside the same paste are ignored; over-long tags or exceeding
 * MAX_TAGS fail with a readable message and leave the list untouched.
 *
 * @param {string[]} existing
 * @param {string} raw
 * @returns {{ok: boolean, tags: string[], added: string[], message: string}}
 */
export function addTags(existing, raw) {
	const current = Array.isArray(existing) ? existing.slice() : []
	const candidates = splitTagInput(raw)
	const added = []
	for (let i = 0; i < candidates.length; i++) {
		const tag = candidates[i]
		if (current.indexOf(tag) >= 0 || added.indexOf(tag) >= 0) {
			continue
		}
		if (tagLength(tag) > MAX_TAG_LENGTH) {
			return {
				ok: false,
				tags: current,
				added: [],
				message: '标签「' + tag + '」超过 ' + MAX_TAG_LENGTH + ' 个字'
			}
		}
		added.push(tag)
	}
	const next = current.concat(added)
	if (next.length > MAX_TAGS) {
		return {
			ok: false,
			tags: current,
			added: [],
			message: '最多 ' + MAX_TAGS + ' 个标签（当前将会有 ' + next.length + ' 个）'
		}
	}
	return { ok: true, tags: next, added: added, message: '' }
}

export function removeTagAt(tags, index) {
	const current = Array.isArray(tags) ? tags.slice() : []
	if (index < 0 || index >= current.length) {
		return current
	}
	current.splice(index, 1)
	return current
}

/**
 * Return up to `limit` recently used tags that are not already selected.
 */
export function recentTags(history, current, limit) {
	const max = typeof limit === 'number' && limit > 0 ? limit : 5
	const selected = Array.isArray(current) ? current : []
	const seen = {}
	const out = []
	const list = Array.isArray(history) ? history : []
	for (let i = 0; i < list.length && out.length < max; i++) {
		const tag = String(list[i] === null || list[i] === undefined ? '' : list[i]).trim()
		if (tag === '' || seen[tag] || selected.indexOf(tag) >= 0) {
			continue
		}
		seen[tag] = true
		out.push(tag)
	}
	return out
}

/**
 * Remember tags at the front of the history list, dropping duplicates and
 * capping the persisted list at TAG_HISTORY_LIMIT.
 */
export function rememberTags(history, used) {
	const out = []
	const seen = {}
	const push = (raw) => {
		const tag = String(raw === null || raw === undefined ? '' : raw).trim()
		if (tag === '' || seen[tag]) {
			return
		}
		seen[tag] = true
		out.push(tag)
	}
	const list = Array.isArray(used) ? used : []
	for (let i = 0; i < list.length; i++) {
		push(list[i])
	}
	const old = Array.isArray(history) ? history : []
	for (let i = 0; i < old.length && out.length < TAG_HISTORY_LIMIT; i++) {
		push(old[i])
	}
	return out.slice(0, TAG_HISTORY_LIMIT)
}

/**
 * Parse a stored history value. uni.getStorageSync may return an array or a
 * JSON string depending on platform/version; both are accepted. Broken values
 * become an empty list instead of throwing.
 */
export function parseTagHistory(raw) {
	let list = raw
	if (typeof raw === 'string') {
		try {
			list = JSON.parse(raw)
		} catch (e) {
			return []
		}
	}
	if (!Array.isArray(list)) {
		return []
	}
	const out = []
	const seen = {}
	for (let i = 0; i < list.length && out.length < TAG_HISTORY_LIMIT; i++) {
		const tag = String(list[i] === null || list[i] === undefined ? '' : list[i]).trim()
		if (tag === '' || seen[tag]) {
			continue
		}
		seen[tag] = true
		out.push(tag)
	}
	return out
}

/**
 * Map the config value of hub_proxy to the UI selector mode.
 * '' -> direct, 'system' -> system, anything else -> custom.
 */
export function proxyModeFromValue(value) {
	const s = String(value === null || value === undefined ? '' : value).trim()
	if (s === '') {
		return 'direct'
	}
	if (s.toLowerCase() === 'system') {
		return 'system'
	}
	return 'custom'
}

/**
 * Map the UI proxy mode plus the custom URL to the config value written to
 * hub_proxy.
 */
export function proxyValueForMode(mode, customUrl) {
	if (mode === 'system') {
		return 'system'
	}
	if (mode === 'custom') {
		return String(customUrl === null || customUrl === undefined ? '' : customUrl).trim()
	}
	return ''
}
