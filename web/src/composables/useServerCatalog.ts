import type { CatalogEntry, ServerCatalog } from '@/api/types'
import { computed, shallowRef } from 'vue'
import { serversApi } from '@/api'

/** GET /api/servers/catalog, loaded once per page load and shared by every caller. */
const catalog = shallowRef<ServerCatalog | null>(null)
const error = shallowRef('')
let pending: Promise<void> | null = null

export function useServerCatalog() {
  function load(): Promise<void> {
    if (catalog.value)
      return Promise.resolve()
    if (!pending) {
      pending = serversApi.catalog()
        .then((c) => {
          catalog.value = c
          error.value = ''
        })
        .catch((e) => {
          error.value = e instanceof Error ? e.message : String(e)
        })
        .finally(() => { pending = null })
    }
    return pending
  }
  const entries = computed<CatalogEntry[]>(() => catalog.value?.entries ?? [])
  const byId = (id: string | undefined) => entries.value.find(e => e.id === id)
  return { catalog, entries, error, load, byId }
}
