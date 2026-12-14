// Node-only tests for ui/lib/connectionModel.ts. Run with:
//   node ui/lib/connectionModel.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'

import {
	MAX_TAGS,
	TAG_HISTORY_LIMIT,
	addTags,
	parseTagHistory,
	proxyModeFromValue,
	proxyValueForMode,
	recentTags,
	rememberTags,
	removeTagAt,
	splitTagInput
} from './connectionModel.ts'

test('splitTagInput splits commas, Chinese commas and newlines without empties', () => {
	assert.deepEqual(splitTagInput('生产, 华东\n机房， 测试\r\n'), ['生产', '华东', '机房', '测试'])
	assert.deepEqual(splitTagInput(' ,, \n '), [])
	assert.deepEqual(splitTagInput(null), [])
})

test('addTags dedupes against existing and within one paste', () => {
	const res = addTags(['生产'], '华东, 生产\n华东\n 测试 ')
	assert.equal(res.ok, true)
	assert.deepEqual(res.tags, ['生产', '华东', '测试'])
	assert.deepEqual(res.added, ['华东', '测试'])
})

test('addTags rejects more than 8 tags and leaves the list untouched', () => {
	const eight = ['1', '2', '3', '4', '5', '6', '7', '8']
	const res = addTags(eight, '9')
	assert.equal(res.ok, false)
	assert.deepEqual(res.tags, eight)
	assert.deepEqual(res.added, [])
	assert.match(res.message, /最多 8/)
	assert.equal(MAX_TAGS, 8)
})

test('addTags rejects tags longer than 24 characters (unicode code points)', () => {
	const ok = addTags([], '标'.repeat(24))
	assert.equal(ok.ok, true)
	const bad = addTags([], '标'.repeat(25))
	assert.equal(bad.ok, false)
	assert.match(bad.message, /24/)
})

test('removeTagAt removes only the target index immutably', () => {
	const orig = ['a', 'b', 'c']
	const next = removeTagAt(orig, 1)
	assert.deepEqual(next, ['a', 'c'])
	assert.deepEqual(orig, ['a', 'b', 'c'])
	assert.deepEqual(removeTagAt(orig, 99), ['a', 'b', 'c'])
})

test('recentTags returns at most 5 history items not currently selected', () => {
	const history = ['a', 'b', 'c', 'd', 'e', 'f']
	assert.deepEqual(recentTags(history, ['a', 'c'], 5), ['b', 'd', 'e', 'f'])
	assert.deepEqual(recentTags(history, ['a'], 3), ['b', 'c', 'd'])
})

test('rememberTags moves used tags to the front and caps history', () => {
	const history = ['old1', 'old2']
	const next = rememberTags(history, ['new', 'old1', 'new'])
	assert.deepEqual(next.slice(0, 3), ['new', 'old1', 'old2'])
	const many = rememberTags(
		Array.from({ length: 20 }, (_, i) => 'h' + i),
		['x']
	)
	assert.equal(many.length, TAG_HISTORY_LIMIT)
	assert.equal(many[0], 'x')
})

test('parseTagHistory accepts arrays and JSON strings and ignores broken data', () => {
	assert.deepEqual(parseTagHistory(['a', ' a ', '']), ['a'])
	assert.deepEqual(parseTagHistory('["b","c"]'), ['b', 'c'])
	assert.deepEqual(parseTagHistory('not-json'), [])
	assert.deepEqual(parseTagHistory(null), [])
})

test('proxy mode mapping round-trips direct/system/custom', () => {
	assert.equal(proxyModeFromValue(''), 'direct')
	assert.equal(proxyModeFromValue('  '), 'direct')
	assert.equal(proxyModeFromValue('SYSTEM'), 'system')
	assert.equal(proxyModeFromValue('http://127.0.0.1:7897'), 'custom')
	assert.equal(proxyValueForMode('direct', 'http://x'), '')
	assert.equal(proxyValueForMode('system', 'http://x'), 'system')
	assert.equal(proxyValueForMode('custom', '  socks5://127.0.0.1:1080 '), 'socks5://127.0.0.1:1080')
})
