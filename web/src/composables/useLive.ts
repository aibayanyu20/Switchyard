import type { ComputedRef, Ref, ShallowRef } from 'vue'
import type { LiveTopic } from '@/api/types'
import type { AcquireOptions, LiveMode } from '@/stores/live'
import { storeToRefs } from 'pinia'
import { onBeforeUnmount, onMounted } from 'vue'
import { useLiveStore } from '@/stores/live'

/**
 * v0.16: live data of one topic for this component. Acquires on mount, releases on unmount;
 * `data` is null until the first push (render 「—」, never block the page on the socket).
 * `stale` is true while the shown value is old (reconnecting, or the fallback's requests fail):
 * dim the numbers and show <LiveStale> so a frozen rate never passes for a current one.
 */
export function useLiveTopic<T>(topic: LiveTopic, opts: AcquireOptions = {}): {
  data: Readonly<ShallowRef<T | null>>
  mode: Ref<LiveMode>
  stale: ComputedRef<boolean>
  refresh: () => void
} {
  const live = useLiveStore()
  const { mode } = storeToRefs(live)
  let release: (() => void) | undefined
  onMounted(() => {
    release = live.acquire(topic, opts)
  })
  onBeforeUnmount(() => {
    release?.()
    release = undefined
  })
  return { data: live.topic<T>(topic), mode, stale: live.stale(topic), refresh: () => live.refresh(topic) }
}
