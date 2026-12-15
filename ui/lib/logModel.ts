// Pure log-line classification helpers for the 日志与审计 page.
//
// No uni-app / Wails APIs live here: Node can test this file directly.
//
//   node ui/lib/logModel.ts

const LEVEL_WORDS = {
	error: 'error',
	err: 'error',
	fatal: 'error',
	panic: 'error',
	warn: 'warn',
	warning: 'warn'
}

function normalizeLevel(raw) {
	const word = String(raw === null || raw === undefined ? '' : raw).trim().toLowerCase()
	return LEVEL_WORDS[word] || ''
}

/**
 * Classify one log line into error / warn / info.
 *
 * Prefer an explicit structured level field (`level=error`, `"level":"warn"`).
 * Without one, only match a level marker at the beginning of the line (after an
 * optional Go-style timestamp), such as `[ERROR]`, `ERROR ` or `WARN:`. Plain
 * words like "no errors" inside a message or a path containing "error" must
 * stay info.
 *
 * @param {string} line
 * @returns {'error'|'warn'|'info'}
 */
export function classifyLogLine(line) {
	const text = String(line === null || line === undefined ? '' : line).replace(/\r$/, '')
	if (text.trim() === '') {
		return 'info'
	}
	const structured = text.match(/(?:^|[\s,{])["']?level["']?\s*[:=]\s*["']?(error|err|fatal|panic|warn|warning)["']?(?=$|[\s,}])/i)
	if (structured) {
		return normalizeLevel(structured[1]) || 'info'
	}
	const bracket = text.match(/^\s*\[(ERROR|ERR|FATAL|PANIC|WARN|WARNING)\]/i)
	if (bracket) {
		return normalizeLevel(bracket[1]) || 'info'
	}
	// Go's standard log package prefixes lines with "2006/01/02 15:04:05 ";
	// allow a level word after that timestamp as a start-of-message marker.
	const afterTime = text.replace(/^\s*\d{4}[/-]\d{2}[/-]\d{2}[ T]\d{2}:\d{2}:\d{2}(?:\.\d+)?\s*/, '')
	const word = afterTime.match(/^(ERROR|ERR|FATAL|PANIC|WARN|WARNING)(?:\s|:|$)/i)
	if (word) {
		return normalizeLevel(word[1]) || 'info'
	}
	return 'info'
}

/**
 * Count each level for the filter chips. `all` counts every line.
 *
 * @param {string[]} lines
 * @returns {{all: number, error: number, warn: number, info: number}}
 */
export function logLevelCounts(lines) {
	const list = Array.isArray(lines) ? lines : []
	const counts = { all: list.length, error: 0, warn: 0, info: 0 }
	for (let i = 0; i < list.length; i++) {
		const level = classifyLogLine(list[i])
		if (level === 'error') {
			counts.error++
		} else if (level === 'warn') {
			counts.warn++
		} else {
			counts.info++
		}
	}
	return counts
}
