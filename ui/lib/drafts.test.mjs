// Node-only tests for ui/lib/drafts.ts. Run with:
//   node ui/lib/drafts.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'

import {
	diffDraft,
	mergeDraft,
	setDraft,
	clearDraft,
	hasDraft,
	hasAnyDraft
} from './drafts.ts'

const FIELDS = ['hub', 'name', 'token', 'mode', 'pairCode']

test('diffDraft returns null when nothing changed', () => {
	const baseline = { hub: 'ws://h/hub', name: 'box', token: 'tln_x', mode: 'token', pairCode: '' }
	assert.equal(diffDraft(baseline, { ...baseline }, FIELDS), null)
	assert.equal(diffDraft(null, {}, FIELDS), null)
	assert.equal(diffDraft(baseline, null, FIELDS), null)
})

test('diffDraft returns only the changed fields', () => {
	const baseline = { hub: 'ws://h/hub', name: 'box', token: 'tln_x', mode: 'token', pairCode: '' }
	const draft = diffDraft(baseline, { ...baseline, hub: 'ws://new/hub' }, FIELDS)
	assert.deepEqual(draft, { hub: 'ws://new/hub' })
	assert.equal(Object.prototype.hasOwnProperty.call(draft, 'name'), false)
})

test('diffDraft trim-normalises values and ignores fields outside the allow-list', () => {
	const baseline = { hub: 'ws://h/hub', name: 'box' }
	assert.equal(diffDraft(baseline, { hub: '  ws://h/hub  ', name: ' box ' }, FIELDS), null)
	const draft = diffDraft(baseline, { hub: 'ws://h/hub', name: 'box', unrelated: 'x' }, FIELDS)
	assert.equal(draft, null)
})

test('diffDraft treats clearing a value as a real change', () => {
	const baseline = { hub: 'ws://h/hub', name: 'box' }
	assert.deepEqual(diffDraft(baseline, { hub: '', name: 'box' }, FIELDS), { hub: '' })
})

test('mergeDraft overlays only allow-listed draft fields and leaves loaded intact', () => {
	const loaded = { hub: 'ws://old/hub', name: 'old', configPath: '/tmp/config.toml' }
	const merged = mergeDraft(loaded, { hub: 'ws://draft/hub', ignored: 'x' }, FIELDS)
	assert.deepEqual(merged, { hub: 'ws://draft/hub', name: 'old', configPath: '/tmp/config.toml' })
	assert.equal(loaded.hub, 'ws://old/hub', 'loaded object must not be mutated')
})

test('mergeDraft returns a copy when the draft is empty', () => {
	const loaded = { hub: 'ws://old/hub' }
	const merged = mergeDraft(loaded, null, FIELDS)
	assert.deepEqual(merged, loaded)
	assert.notEqual(merged, loaded)
})

test('setDraft / clearDraft / hasDraft / hasAnyDraft manage the cache immutably', () => {
	const empty = {}
	const one = setDraft(empty, 'connection', { hub: 'ws://new/hub' })
	assert.deepEqual(empty, {}, 'original cache must not be mutated')
	assert.equal(hasDraft(one, 'connection'), true)
	assert.equal(hasAnyDraft(one), true)

	const next = setDraft(one, 'connection', { name: 'box' })
	assert.deepEqual(next.connection, { name: 'box' })

	const cleared = clearDraft(next, 'connection')
	assert.equal(hasDraft(cleared, 'connection'), false)
	assert.equal(hasAnyDraft(cleared), false)

	assert.equal(hasAnyDraft(null), false)
	assert.deepEqual(setDraft(null, 'connection', null), {})
})
