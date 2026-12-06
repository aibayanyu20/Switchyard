import type { MaybeRefOrGetter } from 'vue'
import { computed, ref, shallowRef, toValue, watch } from 'vue'

/**
 * v0.32 a table of rows that change every second (连接 page): on page 1 the rows are live; from
 * page 2 on they are held as they were when the user left page 1, so the page does not shift under
 * them while they read it. Back on page 1 (or when `resetKey` changes: another filter or sort) the
 * rows are live again. `enabled` false (a saved day: rows only grow by 加载更多): never holds.
 */
export function usePageHold<T>(rows: MaybeRefOrGetter<readonly T[]>, resetKey: MaybeRefOrGetter<unknown> = '', enabled: MaybeRefOrGetter<boolean> = true) {
  const page = ref(1)
  const held = shallowRef<readonly T[] | null>(null)
  const shown = computed<T[]>(() => (held.value ?? toValue(rows)) as T[])
  function setPage(p: number) {
    page.value = Math.max(1, p)
    held.value = page.value > 1 && toValue(enabled) ? (held.value ?? toValue(rows)) : null
  }
  watch(() => toValue(resetKey), () => setPage(1))
  return { page, shown, holding: computed(() => held.value !== null), setPage }
}
