import type { FailoverGroupStatus, FailoverStatusResponse, OutboundRef } from '@/api/types'
import { useLiveTopic } from '@/composables/useLive'
import { failoverKey } from '@/utils/failover'

/**
 * v0.16 备用节点: which member each failover group uses right now.
 * v0.16: pushed over /api/live (`failover` topic, sent when it changes); the live store falls
 * back to polling GET /api/failover every 15 s. Every caller shares the one topic, so many
 * rows still make one subscription.
 */
const FALLBACK_MS = 15_000

function lookupIn(data: FailoverStatusResponse | null, primary: OutboundRef | null | undefined, backups: readonly OutboundRef[] | null | undefined): FailoverGroupStatus | undefined {
  const key = failoverKey(primary, backups)
  if (!key)
    return undefined
  return data?.groups?.find(g => g.key === key)
}

export function useFailoverStatus() {
  const { data, refresh } = useLiveTopic<FailoverStatusResponse>('failover', { fallbackMs: FALLBACK_MS })
  const lookup = (primary: OutboundRef | null | undefined, backups: readonly OutboundRef[] | null | undefined) => lookupIn(data.value, primary, backups)
  return { data, lookup, refresh }
}

