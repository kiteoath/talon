// Node-only tests for ui/lib/logModel.ts. Run with:
//   node ui/lib/logModel.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'

import { classifyLogLine, logLevelCounts } from './logModel.ts'

test('classifyLogLine only matches explicit levels or start-of-line markers', () => {
	assert.equal(classifyLogLine('[ERROR] boom'), 'error')
	assert.equal(classifyLogLine('ERROR failed to connect'), 'error')
	assert.equal(classifyLogLine('2026/02/03 04:05:06 WARN retrying'), 'warn')
	assert.equal(classifyLogLine('level=error msg=timeout'), 'error')
	assert.equal(classifyLogLine('{"level":"warning","msg":"slow"}'), 'warn')
	assert.equal(classifyLogLine('GET /api/error 200'), 'info')
	assert.equal(classifyLogLine('no errors found'), 'info')
	assert.equal(classifyLogLine('this line mentions warning in the message body'), 'info')
	assert.equal(classifyLogLine('2026/02/03 04:05:06 simple info line'), 'info')
	assert.equal(classifyLogLine(''), 'info')
	assert.equal(classifyLogLine(null), 'info')
})

test('logLevelCounts counts all lines and each level', () => {
	const lines = [
		'[ERROR] one',
		'WARN two',
		'INFO three',
		'GET /path/error'
	]
	assert.deepEqual(logLevelCounts(lines), { all: 4, error: 1, warn: 1, info: 2 })
	assert.deepEqual(logLevelCounts(null), { all: 0, error: 0, warn: 0, info: 0 })
})
