import type { MaybeRefOrGetter } from 'vue'
import { onBeforeUnmount, onMounted, toValue, watch } from 'vue'

/**
 * v0.32: call `fn` every `ms` while the browser tab is visible (document.visibilityState) and
 * `active` is true (the page's tab is shown, 暂停刷新 is off). Hidden, inactive or unmounted: no
 * calls at all, so a server-side lease (the 连接 page's 1 s cadence) runs out by itself.
 * Calls never overlap: the next one is planned when the last one has finished. Becoming visible or
 * active calls at once. `refresh()` calls now (still only while visible and active).
 */
export function useVisiblePoll(fn: () => unknown, ms: MaybeRefOrGetter<number>, active: MaybeRefOrGetter<boolean> = true) {
  let timer: ReturnType<typeof setTimeout> | undefined
  let busy = false
  let again = false
  let stopped = false

  const may = () => !stopped && document.visibilityState === 'visible' && toValue(active)

  function plan() {
    clearTimeout(timer)
    timer = undefined
    if (may())
      timer = setTimeout(() => void run(), Math.max(250, toValue(ms)))
  }

  async function run() {
    if (!may())
      return
    if (busy) {
      // asked again while a call is out: one more right after it
      again = true
      return
    }
    busy = true
    clearTimeout(timer)
    try {
      await fn()
    }
    catch {}
    finally {
      busy = false
    }
    if (again) {
      again = false
      void run()
      return
    }
    plan()
  }

  function onVisibility() {
    if (document.visibilityState === 'visible')
      void run()
    else {
      clearTimeout(timer)
      timer = undefined
    }
  }

  watch(() => toValue(active), (on) => {
    if (on)
      void run()
    else {
      clearTimeout(timer)
      timer = undefined
    }
  })

  onMounted(() => {
    document.addEventListener('visibilitychange', onVisibility)
    void run()
  })
  onBeforeUnmount(() => {
    stopped = true
    clearTimeout(timer)
    document.removeEventListener('visibilitychange', onVisibility)
  })

  return { refresh: () => run() }
}
