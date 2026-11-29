import type { MaybeRef } from 'vue'
import type { TopologyResponse } from '@/api/types'
import { onBeforeUnmount, onMounted, ref, shallowRef, unref, watch } from 'vue'
import { topologyApi } from '@/api'

/**
 * Polls GET /api/topology every `intervalMs` while the page is visible (same pattern as
 * useDeviceActivity): pauses on visibilitychange → hidden, stops on unmount, errors are
 * silent and keep the last data. Re-fetches when `deviceId` changes.
 */
export function useTopology(deviceId?: MaybeRef<number | undefined>, intervalMs = 10_000) {
  const data = shallowRef<TopologyResponse | null>(null)
  /** true only until the first response (or error) */
  const loading = ref(true)
  const error = ref<string | null>(null)
  let timer: ReturnType<typeof setInterval> | undefined
  let alive = true
  let seq = 0

  async function load() {
    const my = ++seq
    try {
      const res = await topologyApi.get(unref(deviceId))
      if (alive && my === seq) {
        data.value = res
        error.value = null
      }
    }
    catch (e) {
      if (alive && my === seq)
        error.value = e instanceof Error ? e.message : String(e)
    }
    finally {
      if (alive && my === seq)
        loading.value = false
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
  watch(() => unref(deviceId), (a, b) => {
    if (a !== b) {
      data.value = null
      loading.value = true
      void load()
    }
  })

  return { data, loading, error, refresh: load }
}
