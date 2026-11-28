import type { ActivityResponse, DeviceActivity } from '@/api/types'
import { computed, onBeforeUnmount, onMounted, shallowRef } from 'vue'
import { devicesApi } from '@/api'

/**
 * Polls GET /api/devices/activity every `intervalMs` while the page is visible;
 * pauses on document.visibilitychange → hidden, stops on unmount.
 */
export function useDeviceActivity(intervalMs = 10_000) {
  const data = shallowRef<ActivityResponse | null>(null)
  let timer: ReturnType<typeof setInterval> | undefined
  let alive = true

  async function load() {
    try {
      const res = await devicesApi.activity()
      if (alive)
        data.value = res
    }
    catch {
      // silent; keep the last known state
    }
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

  const available = computed(() => !!data.value?.available)
  const of = (username: string): DeviceActivity | undefined => data.value?.devices?.[username]

  return { data, available, of, refresh: load }
}
