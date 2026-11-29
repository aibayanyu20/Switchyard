import type { Relay } from '@/api/types'
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { relaysApi } from '@/api'

/** Shared 中转机 list: relays page, node relay selectors and every outbound picker. */
export const useRelaysStore = defineStore('relays', () => {
  const relays = ref<Relay[]>([])
  const loaded = ref(false)
  const loading = ref(false)

  async function load() {
    loading.value = true
    try {
      const res = await relaysApi.list()
      relays.value = res.relays ?? []
      loaded.value = true
    }
    finally {
      loading.value = false
    }
  }

  /** load once (pickers call this on mount); errors are swallowed (older servers have no relays) */
  async function ensure() {
    if (loaded.value || loading.value)
      return
    try {
      await load()
    }
    catch {
      loaded.value = true
    }
  }

  const map = computed(() => new Map(relays.value.map(r => [r.id, r])))
  const byId = (id: number | null | undefined): Relay | undefined => (id ? map.value.get(id) : undefined)

  function upsert(r: Relay) {
    const i = relays.value.findIndex(x => x.id === r.id)
    if (i >= 0)
      relays.value.splice(i, 1, r)
    else relays.value.push(r)
  }

  async function refresh(id: number): Promise<Relay | undefined> {
    try {
      const res = await relaysApi.get(id)
      upsert(res.relay)
      return res.relay
    }
    catch {
      return undefined
    }
  }

  function remove(id: number) {
    relays.value = relays.value.filter(r => r.id !== id)
  }

  /** options for "经由中转机" selects */
  const options = computed(() => relays.value.map(r => ({ label: r.name, value: r.id, relay: r })))

  return { relays, loaded, loading, load, ensure, byId, refresh, upsert, remove, options }
})
