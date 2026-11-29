import type { GatewayClientsResponse } from '@/api/types'
import { computed, onBeforeUnmount, onMounted, shallowRef } from 'vue'
import { gatewayApi } from '@/api'

/**
 * Polls GET /api/gateway/clients (LAN clients seen on captured traffic that belong to no device)
 * every `intervalMs` while the page is visible; stops on unmount. Silent on errors (older servers 404).
 */
export function useGatewayClients(intervalMs = 10_000) {
  const data = shallowRef<GatewayClientsResponse | null>(null)
  let timer: ReturnType<typeof setInterval> | undefined
  let alive = true

  async function load() {
    try {
      const res = await gatewayApi.clients()
      if (alive)
        data.value = res
    }
    catch {}
  }

  function start() {
    if (timer || !alive)
      return
    void load()
    timer = setInterval(load, intervalMs)
  }
  function stop() {
    if (timer) {
      clearInterval(timer)
      timer = undefined
    }
  }
  function onVisibility() {
    if (document.visibilityState === 'visible')
      start()
    else stop()
  }

  onMounted(() => {
    document.addEventListener('visibilitychange', onVisibility)
    if (document.visibilityState !== 'hidden')
      start()
  })
  onBeforeUnmount(() => {
    alive = false
    stop()
    document.removeEventListener('visibilitychange', onVisibility)
  })

  async function dismiss(ip: string) {
    try {
      await gatewayApi.dismissClient(ip)
    }
    catch {}
    if (data.value)
      data.value = { ...data.value, clients: data.value.clients.filter(c => c.ip !== ip) }
  }

  const active = computed(() => !!data.value?.active)
  const clients = computed(() => data.value?.clients ?? [])
  return { data, active, clients, refresh: load, dismiss }
}
