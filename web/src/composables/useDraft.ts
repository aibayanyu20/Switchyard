import type { ComputedRef, Ref } from 'vue'
import { computed, ref, watch } from 'vue'

function clone<T>(v: T): T {
  return v === undefined ? v : JSON.parse(JSON.stringify(v)) as T
}

function same(a: unknown, b: unknown): boolean {
  return JSON.stringify(a) === JSON.stringify(b)
}

/**
 * Changed list items: items are matched by content (not by position), so inserting or
 * deleting one item counts as 1, not as every item after it. An edited item counts once
 * (one unmatched on each side); a reorder of otherwise unchanged items adds 1.
 */
function countListChanges(a: readonly unknown[], b: readonly unknown[]): number {
  const free = new Map<string, number[]>()
  b.forEach((v, j) => {
    const k = JSON.stringify(v)
    const l = free.get(k)
    if (l)
      l.push(j)
    else free.set(k, [j])
  })
  let unmatchedA = 0
  const order: number[] = []
  for (const v of a) {
    const j = free.get(JSON.stringify(v))?.shift()
    if (j === undefined)
      unmatchedA++
    else order.push(j)
  }
  const unmatchedB = b.length - order.length
  const reordered = order.some((j, i) => i > 0 && j < order[i - 1]!)
  return Math.max(unmatchedA, unmatchedB) + (reordered ? 1 : 0)
}

/** number of changed list items (arrays) or top-level keys (objects); 1 for a changed scalar */
export function countChanges(a: unknown, b: unknown): number {
  if (Array.isArray(a) && Array.isArray(b))
    return countListChanges(a, b)
  if (a && b && typeof a === 'object' && typeof b === 'object') {
    const keys = new Set([...Object.keys(a), ...Object.keys(b)])
    let n = 0
    for (const k of keys) {
      if (!same((a as Record<string, unknown>)[k], (b as Record<string, unknown>)[k]))
        n++
    }
    return n
  }
  return same(a, b) ? 0 : 1
}

export interface Draft<T> {
  /** editable copy; bind forms to it */
  draft: Ref<T>
  dirty: ComputedRef<boolean>
  /** changed top-level keys / list items (UnsavedBar count) */
  count: ComputedRef<number>
  saving: Ref<boolean>
  /** throw away the edits */
  reset: () => void
  /** save(draft); on success the draft becomes the new baseline */
  commit: () => Promise<void>
}

/**
 * Edit-then-save model (pairs with UnsavedBar + useLeaveGuard). While the draft is clean it
 * follows `saved` (e.g. after a reload); once edited, outside changes don't clobber it.
 */
export function useDraft<T>(saved: Ref<T>, save: (v: T) => Promise<void>): Draft<T> {
  const baseline = ref(clone(saved.value)) as Ref<T>
  const draft = ref(clone(saved.value)) as Ref<T>
  const saving = ref(false)

  const dirty = computed(() => !same(draft.value, baseline.value))
  const count = computed(() => countChanges(draft.value, baseline.value))

  watch(saved, (v) => {
    const wasClean = !dirty.value
    baseline.value = clone(v)
    if (wasClean)
      draft.value = clone(v)
  }, { deep: true })

  function reset() {
    draft.value = clone(baseline.value)
  }

  async function commit() {
    if (saving.value)
      return
    saving.value = true
    try {
      const v = clone(draft.value)
      await save(v)
      baseline.value = v
    }
    finally {
      saving.value = false
    }
  }

  return { draft, dirty, count, saving, reset, commit }
}
