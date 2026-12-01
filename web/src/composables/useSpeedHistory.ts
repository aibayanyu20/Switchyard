import type { SpeedSample } from '@/utils/speed'
import { shallowRef, watch } from 'vue'

/**
 * v0.16: the device page's recent speed samples for the sparkline (client-side only).
 * A sample is pushed when the server's `polledAt` changes (not on every client poll);
 * `key` (the device id) changing resets the history.
 */
export function useSpeedHistory(
  source: () => { up: number, down: number, at: string | null } | null,
  key: () => unknown,
  max = 60,
) {
  const samples = shallowRef<SpeedSample[]>([])
  watch(key, () => {
    samples.value = []
  })
  watch(source, (s) => {
    if (!s || !s.at)
      return
    const list = samples.value
    if (list.length && list[list.length - 1]!.at === s.at)
      return
    const next = [...list, { up: s.up, down: s.down, at: s.at }]
    samples.value = next.length > max ? next.slice(next.length - max) : next
  }, { immediate: true })
  return samples
}
