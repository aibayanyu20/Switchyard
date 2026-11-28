import type { Node, OutboundRef } from '@/api/types'
import { latencyText } from './format'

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
}

export interface OutboundOptionGroup {
  label: string
  options: OutboundOption[]
}

export const SPECIAL_OUTBOUNDS: OutboundOption[] = [
  { label: '直连', value: 'direct' },
  { label: '拦截', value: 'block' },
]

/** Options for outbound selects: 直连, 拦截, then nodes grouped by source (with latency). */
export function buildOutboundOptions(nodes: Node[]): OutboundOptionGroup[] {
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
    })
    groups.set(src, list)
  }
  return [
    { label: '内置', options: SPECIAL_OUTBOUNDS },
    ...[...groups.entries()]
      .sort(([a], [b]) => a.localeCompare(b, 'zh-CN'))
      .map(([label, options]) => ({ label, options })),
  ]
}

export function outboundLabel(ref: string, nodes: Node[]): string {
  if (ref === 'direct')
    return '直连'
  if (ref === 'block')
    return '拦截'
  const id = refNodeId(ref)
  if (id === null)
    return ref || '—'
  const n = nodes.find(x => x.id === id)
  return n ? n.name : `节点 #${id}（已删除）`
}
