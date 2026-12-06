import type { Ref } from 'vue'
import { ref } from 'vue'
import { parseFavIds } from '@/utils/probeDashboard'

/**
 * v0.31 收藏 (this browser only): `localStorage['sy-fav:<name>']` = JSON array of ids.
 * One shared set per name, so every component on the page sees the same stars.
 */
const stores = new Map<string, Ref<Set<number>>>()

export function useFavorites(name: string) {
  const KEY = `sy-fav:${name}`
  let ids = stores.get(name)
  if (!ids) {
    let raw: string | null = null
    try {
      raw = localStorage.getItem(KEY)
    }
    catch {}
    ids = ref(new Set(parseFavIds(raw)))
    stores.set(name, ids)
  }
  const set = ids

  function save(next: Set<number>) {
    set.value = next
    try {
      localStorage.setItem(KEY, JSON.stringify([...next]))
    }
    catch {}
  }

  function has(id: number): boolean {
    return set.value.has(id)
  }

  function toggle(id: number) {
    const next = new Set(set.value)
    if (!next.delete(id))
      next.add(id)
    save(next)
  }

  /** drop ids of servers that no longer exist (call once the list has loaded) */
  function prune(existing: readonly number[]) {
    const keep = new Set(existing)
    if ([...set.value].some(id => !keep.has(id)))
      save(new Set([...set.value].filter(id => keep.has(id))))
  }

  return { ids: set, has, toggle, prune }
}
