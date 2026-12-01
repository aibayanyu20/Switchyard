import type { ActivityResponse, DeviceActivity } from '@/api/types'
import { computed } from 'vue'
import { useLiveTopic } from '@/composables/useLive'

/**
 * Live device activity (GET /api/devices/activity shape).
 * v0.16: pushed over the shared /api/live socket (`devices` topic) — no per-page polling.
 * If WebSocket is unavailable the live store polls the HTTP endpoint every `intervalMs`
 * instead (`fast` asks for the server's 2 s cadence, ?fast=1). Hidden tabs stop either way.
 */
export function useDeviceActivity(intervalMs = 10_000, opts: { fast?: boolean } = {}) {
  const { data, stale, refresh } = useLiveTopic<ActivityResponse>('devices', { fallbackMs: intervalMs, fast: !!opts.fast })

  const available = computed(() => !!data.value?.available)
  const of = (username: string): DeviceActivity | undefined => data.value?.devices?.[username]

  return { data, available, stale, of, refresh }
}
