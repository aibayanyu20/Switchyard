import type { Alert } from '@/api/types'
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { alertsApi } from '@/api'

/** v0.10 open alerts (用量 nav badge, 首页 card, 用量 page). Polled by AppLayout. */
export const useAlertsStore = defineStore('alerts', () => {
  const alerts = ref<Alert[]>([])
  const loaded = ref(false)
  let timer: ReturnType<typeof setInterval> | undefined
  let users = 0

  async function load() {
    try {
      alerts.value = (await alertsApi.list()) ?? []
      loaded.value = true
    }
    catch {
      // older servers / transient
    }
  }

  async function resolve(id: number) {
    await alertsApi.resolve(id)
    alerts.value = alerts.value.filter(a => a.id !== id)
  }

  /** ref-counted polling; call the returned function to stop */
  function poll(intervalMs = 60_000): () => void {
    users++
    if (!timer) {
      void load()
      timer = setInterval(load, intervalMs)
    }
    return () => {
      users--
      if (users <= 0 && timer) {
        clearInterval(timer)
        timer = undefined
        users = 0
      }
    }
  }

  const open = computed(() => alerts.value.filter(a => !a.resolvedAt))
  const count = computed(() => open.value.length)
  return { alerts, open, count, loaded, load, resolve, poll }
})
