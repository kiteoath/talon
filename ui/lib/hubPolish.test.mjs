// Node-only tests for batch 4 hub polish helpers in ui/lib/hubModel.ts.
// Run with:
//   node ui/lib/hubPolish.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'

import {
	LOCAL_NODE_HINT,
	formatLastSaved,
	nodeActions,
	removeConfirmText
} from './hubModel.ts'

test('formatLastSaved reads last_saved_at and shows 从未保存 when absent', () => {
	assert.equal(formatLastSaved(''), '从未保存')
	assert.equal(formatLastSaved('   '), '从未保存')
	assert.equal(formatLastSaved(null), '从未保存')
	assert.equal(formatLastSaved(undefined), '从未保存')
	assert.equal(formatLastSaved('2026-02-03 04:05:06'), '2026-02-03 04:05:06')
	assert.equal(formatLastSaved(' 2026-02-03 04:05:06 '), '2026-02-03 04:05:06')
})

test('pending rows only allow approve/reject, never remove', () => {
	for (const status of ['pending', 'Pending', ' pending ']) {
		const actions = nodeActions(status, false)
		assert.equal(actions.canApprove, true)
		assert.equal(actions.canReject, true)
		assert.equal(actions.canRemove, false)
	}
})

test('removeConfirmText spells out the disconnect/reject/reconnect consequence', () => {
	const text = removeConfirmText('box-1')
	assert.ok(text.indexOf('box-1') >= 0)
	assert.ok(
		text.indexOf('移除后该节点会断开连接、审批记录被删除；节点若还在运行会以待批准状态重新连回来。') >= 0
	)
	assert.ok(text.indexOf('再次点击「确认移除」才会执行') >= 0)
	assert.ok(removeConfirmText('').indexOf('该节点') >= 0)
	assert.ok(removeConfirmText(null).indexOf('该节点') >= 0)
})

test('local node hint explains it is the built-in local node', () => {
	assert.equal(LOCAL_NODE_HINT, '内置本机节点，不可操作')
})
