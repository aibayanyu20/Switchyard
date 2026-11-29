import assert from 'node:assert/strict'
import { test } from 'node:test'
import { countChanges } from '../src/composables/useDraft.ts'

test('countChanges: lists are diffed by content, not by position', () => {
  const a = { id: 1, note: 'a' }
  const b = { id: 2, note: 'b' }
  const c = { id: 3, note: 'c' }
  assert.equal(countChanges([a, b], [a, b]), 0)
  // insert at the top: 1, not every shifted rule
  assert.equal(countChanges([{ id: 0, note: 'new' }, a, b], [a, b]), 1)
  // delete one of 3
  assert.equal(countChanges([a, c], [a, b, c]), 1)
  // edit one
  assert.equal(countChanges([a, { ...b, note: 'B' }], [a, b]), 1)
  // reorder only
  assert.equal(countChanges([b, a], [a, b]), 1)
  // objects / scalars unchanged behaviour
  assert.equal(countChanges({ x: 1, y: 2 }, { x: 1, y: 3 }), 1)
  assert.equal(countChanges(1, 2), 1)
})
