// Pure helpers for the cross-page draft cache.
//
// The shell (ui/pages/index/index.uvue) owns one in-memory draft per form page.
// Pages compute a draft only when a real form field differs from the values the
// backend returned, so merely visiting a page never creates an "unsaved" flag.
//
// No uni-app / Wails APIs live here: Node can test this file directly.
//
//   node ui/lib/drafts.test.mjs
//
// Keep this file ES-module JavaScript inside a .ts extension (same approach as
// hubModel.ts) so uni-app can import it natively and Node can run it without a
// build step.

function normalize(value) {
	if (value === null || value === undefined) {
		return ''
	}
	return String(value).trim()
}

function hasOwn(object, key) {
	return Object.prototype.hasOwnProperty.call(object, key)
}

/**
 * Return the changed subset of `fields`, or null when nothing changed.
 *
 * Comparison is trim-normalised because the backend trims hub/name/token and
 * the hub config saves trimmed durations. Returning the raw current value keeps
 * the user's exact input in the draft.
 *
 * @param {object|null} baseline values read from the backend
 * @param {object|null} current current form values
 * @param {string[]} fields allow-listed form fields
 * @returns {object|null}
 */
export function diffDraft(baseline, current, fields) {
	if (!current) {
		return null
	}
	const base = baseline || {}
	const now = current
	const draft = {}
	let changed = false
	for (const key of fields) {
		if (normalize(base[key]) !== normalize(now[key])) {
			draft[key] = now[key]
			changed = true
		}
	}
	return changed ? draft : null
}

/**
 * Overlay a draft on freshly loaded backend values, limiting the overlay to the
 * allow-listed fields. Unknown keys in a stale draft are ignored.
 *
 * @param {object|null} loaded values read from the backend
 * @param {object|null} draft cached edits
 * @param {string[]} fields allow-listed form fields
 * @returns {object}
 */
export function mergeDraft(loaded, draft, fields) {
	const out = Object.assign({}, loaded || {})
	if (!draft) {
		return out
	}
	for (const key of fields) {
		if (hasOwn(draft, key)) {
			out[key] = draft[key]
		}
	}
	return out
}

/**
 * Immutably set or delete one page's draft. An empty draft removes the entry so
 * the shell's unsaved indicator clears when the user edits back to the original.
 *
 * @param {object|null} cache
 * @param {string} pageKey
 * @param {object|null} draft
 * @returns {object}
 */
export function setDraft(cache, pageKey, draft) {
	const next = Object.assign({}, cache || {})
	if (!draft || Object.keys(draft).length === 0) {
		delete next[pageKey]
	} else {
		next[pageKey] = draft
	}
	return next
}

/**
 * @param {object|null} cache
 * @param {string} pageKey
 * @returns {object}
 */
export function clearDraft(cache, pageKey) {
	return setDraft(cache, pageKey, null)
}

/**
 * @param {object|null} cache
 * @param {string} pageKey
 * @returns {boolean}
 */
export function hasDraft(cache, pageKey) {
	return !!(cache && cache[pageKey])
}

/**
 * @param {object|null} cache
 * @returns {boolean}
 */
export function hasAnyDraft(cache) {
	if (!cache) {
		return false
	}
	for (const key of Object.keys(cache)) {
		if (cache[key]) {
			return true
		}
	}
	return false
}
