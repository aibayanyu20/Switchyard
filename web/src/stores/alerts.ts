import type { Alert } from '@/api/types'
import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'
import { alertsApi } from '@/api'
import { useLiveStore } from '@/stores/live'

/**
 * v0.10 open alerts (流量与用量 nav badge, 首页 card, 用量 page).
 * v0.16: AppLayout's `poll()` subscribes to the live `alerts` topic (pushed when the open set
 * changes); the live store falls back to GET /api/alerts every `intervalMs` without WebSocket.
 */
export const useAlertsStore = defineStore('alerts', () => {
  const alerts = ref<Alert[]>([])
  const loaded = ref(false)
  const live = useLiveStore()
  const pushed = live.topic<{ alerts: Alert[] | null }>('alerts')

  // mirror every push / fallback fetch (open alerts only)
  watch(pushed, (v) => {
    if (!v)
      return
    alerts.value = v.alerts ?? []
    loaded.value = true
  })

  async function load() {
    try {
      alerts.value = (await alertsApi.list()) ?? []
      loaded.value = true
    }
    catch {
      // older servers / transient
    }
  }

  /** 标记已处理: the checks leave the same reminder alone for quietHours (default 24) */
  async function resolve(id: number, quietHours?: number) {
    await alertsApi.resolve(id, quietHours)
    alerts.value = alerts.value.filter(a => a.id !== id)
  }

  /** refcounted live subscription; call the returned function to stop */
  function poll(intervalMs = 60_000): () => void {
    if (!loaded.value)
      void load()
    return live.acquire('alerts', { fallbackMs: intervalMs })
  }

  const open = computed(() => alerts.value.filter(a => !a.resolvedAt))
  const count = computed(() => open.value.length)
  return { alerts, open, count, loaded, load, resolve, poll }
})
