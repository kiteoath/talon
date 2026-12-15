// Node-only tests for ui/lib/hubModel.ts. Run with:
//   node ui/lib/hubModel.test.mjs
// (Running the file directly keeps node:test in-process; `node --test` spawns
// a child with piped stdio, which some restricted Windows sandboxes deny.)
import test from 'node:test'
import assert from 'node:assert/strict'

import {
	nodeActions,
	splitCounts,
	relativeTime,
	hubLogEmptyText,
	overviewHasProblem,
	nodeListProblem
} from './hubModel.ts'

test('nodeActions follows the pending/approved/rejected matrix', () => {
	assert.deepEqual(nodeActions('pending', false), {
		canApprove: true,
		canReject: true,
		canRemove: false
	})
	assert.deepEqual(nodeActions('approved', false), {
		canApprove: false,
		canReject: false,
		canRemove: true
	})
	assert.deepEqual(nodeActions('rejected', false), {
		canApprove: true,
		canReject: false,
		canRemove: true
	})
})

test('nodeActions disables every action on the built-in local node', () => {
	for (const status of ['pending', 'approved', 'rejected', '']) {
		assert.deepEqual(nodeActions(status, true), {
			canApprove: false,
			canReject: false,
			canRemove: false
		})
	}
})

test('nodeActions normalises case/whitespace and never approves unknown states', () => {
	assert.deepEqual(nodeActions(' Pending ', false), {
		canApprove: true,
		canReject: true,
		canRemove: false
	})
	assert.deepEqual(nodeActions('', false), {
		canApprove: false,
		canReject: false,
		canRemove: true
	})
	assert.deepEqual(nodeActions(null, false), {
		canApprove: false,
		canReject: false,
		canRemove: true
	})
})

test('splitCounts keeps online + pending + offline equal to total', () => {
	assert.deepEqual(splitCounts(5, 2, 1), { total: 5, online: 2, pending: 1, offline: 2 })
	assert.deepEqual(splitCounts(5, 2, 3), { total: 5, online: 2, pending: 3, offline: 0 })
	assert.deepEqual(splitCounts(3, 0, 3), { total: 3, online: 0, pending: 3, offline: 0 })
	assert.deepEqual(splitCounts(4, 4, 0), { total: 4, online: 4, pending: 0, offline: 0 })
	assert.deepEqual(splitCounts(0, 0, 0), { total: 0, online: 0, pending: 0, offline: 0 })
})

test('splitCounts clamps inconsistent backend numbers instead of overflowing', () => {
	// A connected-but-pending node must stay in the pending bucket; the cap
	// keeps online + pending + offline equal to total even for odd payloads.
	assert.deepEqual(splitCounts(3, 2, 1), { total: 3, online: 2, pending: 1, offline: 0 })
	assert.deepEqual(splitCounts(2, 3, 1), { total: 2, online: 1, pending: 1, offline: 0 })
	assert.deepEqual(splitCounts(2, 0, 5), { total: 2, online: 0, pending: 2, offline: 0 })
	assert.deepEqual(splitCounts(-1, -1, -1), { total: 0, online: 0, pending: 0, offline: 0 })
	const s = splitCounts('10', '3', '2')
	assert.deepEqual(s, { total: 10, online: 3, pending: 2, offline: 5 })
	assert.equal(s.online + s.pending + s.offline, s.total)
})

test('relativeTime renders Chinese buckets and handles never-seen', () => {
	const now = 1_700_000_000
	assert.equal(relativeTime(0, now), '从未在线')
	assert.equal(relativeTime(null, now), '从未在线')
	assert.equal(relativeTime(now - 5, now), '刚刚')
	assert.equal(relativeTime(now - 59, now), '刚刚')
	assert.equal(relativeTime(now - 60, now), '1 分钟前')
	assert.equal(relativeTime(now - 90, now), '1 分钟前')
	assert.equal(relativeTime(now - 3600, now), '1 小时前')
	assert.equal(relativeTime(now - 7200, now), '2 小时前')
	assert.equal(relativeTime(now - 86400, now), '1 天前')
	assert.equal(relativeTime(now - 3 * 86400, now), '3 天前')
	// A clock skew that puts the timestamp in the future must not print negatives.
	assert.equal(relativeTime(now + 120, now), '刚刚')
})

test('hubLogEmptyText replaces the node-only backend wording', () => {
	const raw = '还没有日志文件（C:\\data\\logs）。启动节点后这里会自动出现。'
	const text = hubLogEmptyText(raw)
	assert.ok(text.indexOf('Hub 启动后这里会自动出现') >= 0)
	assert.equal(text.indexOf('启动节点后'), -1)
	assert.equal(hubLogEmptyText(''), 'Hub 启动后，这里会自动出现最新日志。')
	assert.equal(hubLogEmptyText('日志文件是空的。'), '日志文件是空的。')
	assert.equal(hubLogEmptyText('读取日志失败：permission denied'), '读取日志失败：permission denied')
})

test('overviewHasProblem surfaces running-but-unreadable node stats', () => {
	assert.equal(overviewHasProblem({ running: false }), false)
	assert.equal(overviewHasProblem({ running: true, tokenConfigured: true, detail: 'Hub 正在监听 http://127.0.0.1:18790，共 2 个节点。' }), false)
	assert.equal(overviewHasProblem({ running: true, tokenConfigured: false, detail: 'Hub 正在运行，但 config.toml 里没有 node_token。' }), true)
	assert.equal(overviewHasProblem({ running: true, tokenConfigured: true, detail: 'Hub 正在运行，但读取 /nodes 失败：unauthorized' }), true)
	assert.equal(overviewHasProblem({ running: true, tokenConfigured: true, detail: '无法连接 http://127.0.0.1:18790：refused' }), true)
	assert.equal(overviewHasProblem(null), false)
})

test('nodeListProblem separates a failed node read from an empty hub', () => {
	assert.equal(nodeListProblem(null), '')
	assert.equal(nodeListProblem({ running: false, nodes: [], message: 'Hub 未运行' }), '')
	assert.equal(nodeListProblem({ running: true, nodes: [{ id: 'n_1' }], message: '' }), '')
	assert.equal(nodeListProblem({ running: true, nodes: [], message: '' }), '')
	assert.equal(
		nodeListProblem({ running: true, nodes: [], message: 'Hub 上还没有节点。启动 `talon node` 后会自动登记。' }),
		''
	)
	assert.equal(
		nodeListProblem({ running: true, nodes: [], message: 'config.toml 里没有 node_token，无法读取节点列表。' }),
		'config.toml 里没有 node_token，无法读取节点列表。'
	)
	assert.equal(
		nodeListProblem({ running: true, nodes: [], message: '读取节点失败：unauthorized' }),
		'读取节点失败：unauthorized'
	)
})
