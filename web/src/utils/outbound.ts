import type { Node, OutboundRef, Relay } from '../api/types.ts'
import { latencyText } from './format.ts'
import { refRelayId, relayRef, relayStatusMeta } from './relay.ts'

export function nodeRef(id: number): OutboundRef {
  return `node:${id}`
}

export function refNodeId(ref: string): number | null {
  const m = /^node:(\d+)$/.exec(ref)
  return m ? Number(m[1]) : null
}

export interface OutboundOption {
  label: string
  value: OutboundRef
  title?: string
  latencyMs?: number | null
  disabled?: boolean
  /** v0.8: the last latency test timed out (shown greyed as 「超时（可能用不了）」) */
  dead?: boolean
}

export interface OutboundOptionGroup {
  label: string
  options: OutboundOption[]
}

/** the node's last latency test timed out / failed */
export function isDead(n: Pick<Node, 'latencyMs'>): boolean {
  return n.latencyMs !== null && n.latencyMs !== undefined && n.latencyMs < 0
}

/** picker order: tested ok by latency, then untested, then timed out (stable otherwise) */
export function nodePickRank(n: Pick<Node, 'latencyMs'>): number {
  if (n.latencyMs === null || n.latencyMs === undefined)
    return 1e9
  if (n.latencyMs < 0)
    return 2e9
  return n.latencyMs
}

/**
 * The default exit for new devices: the fastest enabled node that passed its last test,
 * else the first enabled untested node, else the first enabled node (even if it timed out).
 * Never a timed-out node while a healthy or untested one exists.
 */
export function pickFastestHealthy<T extends Pick<Node, 'enabled' | 'latencyMs'>>(nodes: readonly T[]): T | undefined {
  const enabled = nodes.filter(n => n.enabled)
  let best: T | undefined
  for (const n of enabled) {
    if (nodePickRank(n) < (best ? nodePickRank(best) : Infinity))
      best = n
  }
  return best ?? enabled[0]
}

export const SPECIAL_OUTBOUNDS: OutboundOption[] = [
  { label: '直连', value: 'direct' },
  { label: '拦截', value: 'block' },
]

export const RELAY_GROUP_LABEL = '中转机（从中转机直接出网）'

/**
 * Options for outbound selects: 直连, 拦截, then nodes grouped by source (with latency),
 * then (v0.7) relays used as exits.
 */
export function buildOutboundOptions(nodes: Node[], relays: readonly Relay[] = []): OutboundOptionGroup[] {
  const groups = new Map<string, OutboundOption[]>()
  for (const n of nodes) {
    const src = n.source || '手动添加'
    const list = groups.get(src) ?? []
    list.push({
      label: n.name,
      value: nodeRef(n.id),
      title: `${n.name}（${latencyText(n.latencyMs)}）${n.enabled ? '' : '，已停用'}`,
      latencyMs: n.latencyMs,
      disabled: !n.enabled,
      dead: isDead(n),
    })
    groups.set(src, list)
  }
  const out: OutboundOptionGroup[] = [
    { label: '内置', options: SPECIAL_OUTBOUNDS },
    ...[...groups.entries()]
      .sort(([a], [b]) => a.localeCompare(b, 'zh-CN'))
      .map(([label, options]) => ({ label, options })),
  ]
  if (relays.length) {
    out.push({
      label: RELAY_GROUP_LABEL,
      options: relays.map(r => ({
        label: r.name,
        value: relayRef(r.id),
        title: `中转机 ${r.name}（${relayStatusMeta(r.status).label}${r.enabled ? '' : '，已停用'}）`,
        latencyMs: r.lastDelayMs,
        disabled: !r.enabled,
      })),
    })
  }
  return out
}

export function outboundLabel(ref: string, nodes: Node[], relays: readonly Pick<Relay, 'id' | 'name'>[] = []): string {
  if (ref === 'direct')
    return '直连'
  if (ref === 'block')
    return '拦截'
  const rid = refRelayId(ref)
  if (rid !== null) {
    const r = relays.find(x => x.id === rid)
    return r ? r.name : `中转机 #${rid}（已删除）`
  }
  const id = refNodeId(ref)
  if (id === null)
    return ref || '—'
  const n = nodes.find(x => x.id === id)
  return n ? n.name : `节点 #${id}（已删除）`
}
