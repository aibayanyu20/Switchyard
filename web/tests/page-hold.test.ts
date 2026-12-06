// v0.32 usePageHold: the rows of a page past the first hold still while the list changes underneath.
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { nextTick, ref } from 'vue'
import { usePageHold } from '../src/composables/usePageHold.ts'

test('page 1 is live; page 2+ holds the rows; back to 1 or another filter: live again', async () => {
  const rows = ref([3, 2, 1])
  const key = ref('a')
  const h = usePageHold(() => rows.value, () => key.value)
  assert.deepEqual(h.shown.value, [3, 2, 1])
  rows.value = [4, 3, 2, 1]
  assert.deepEqual(h.shown.value, [4, 3, 2, 1])
  h.setPage(2)
  assert.equal(h.holding.value, true)
  rows.value = [6, 5, 4, 3, 2, 1]
  assert.deepEqual(h.shown.value, [4, 3, 2, 1])
  h.setPage(3) // still the same snapshot: the pages stay consistent
  assert.deepEqual(h.shown.value, [4, 3, 2, 1])
  h.setPage(1)
  assert.equal(h.holding.value, false)
  assert.deepEqual(h.shown.value, [6, 5, 4, 3, 2, 1])
  h.setPage(2)
  key.value = 'b'
  await nextTick()
  assert.equal(h.page.value, 1)
  assert.equal(h.holding.value, false)
})
