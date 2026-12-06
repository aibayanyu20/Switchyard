// Pure helpers for the nodes page / import drawer (unit-tested with node:test).

import type { Node, OutboundRef, SubscriptionInfo } from '../../api/types.ts'

/** Fastest enabled node with a successful latency test, if any. */
export function fastestNode(nodes: readonly Node[]): Node | undefined {
  let best: Node | undefined
  for (const n of nodes) {
    if (!n.enabled || n.latencyMs === null || n.latencyMs < 0)
      continue
    if (!best || n.latencyMs < best.latencyMs!)
      best = n
  }
  return best
}

/**
 * The node a "走代理" choice should default to: the given preferred ref when it
 * is an existing enabled node, else the fastest tested node, else the first
 * enabled node. null when there is no usable node at all.
 */
export function preferredNodeRef(nodes: readonly Node[], preferred?: string | null): OutboundRef | null {
  const m = preferred ? /^node:(\d+)$/.exec(preferred) : null
  if (m) {
    const id = Number(m[1])
    if (nodes.some(n => n.id === id && n.enabled))
      return `node:${id}`
  }
  const f = fastestNode(nodes) ?? nodes.find(n => n.enabled)
  return f ? `node:${f.id}` : null
}

/** [{ protocol: 'vless', count: 3 }, …] sorted by count desc. */
export function protocolCounts(nodes: readonly Pick<Node, 'protocol'>[]): Array<{ protocol: string, count: number }> {
  const m = new Map<string, number>()
  for (const n of nodes) {
    const p = n.protocol || '未知'
    m.set(p, (m.get(p) ?? 0) + 1)
  }
  return [...m.entries()]
    .map(([protocol, count]) => ({ protocol, count }))
    .sort((a, b) => b.count - a.count || a.protocol.localeCompare(b.protocol))
}

export function formatBytes(n: number): string {
  if (!Number.isFinite(n) || n <= 0)
    return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']
  let i = 0
  let v = n
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v >= 100 || i === 0 ? Math.round(v) : v.toFixed(v >= 10 ? 1 : 2)} ${units[i]}`
}

export interface UsageSummary {
  /** false when the provider sent no traffic info */
  hasTraffic: boolean
  used: number
  total: number
  /** 0-100, rounded to one decimal */
  percent: number
  usedText: string
  totalText: string
  /** '' when no expiry */
  expireText: string
  /** days left (floored); null when no expiry */
  daysLeft: number | null
  expired: boolean
}

function ymd(d: Date): string {
  const p = (x: number) => String(x).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

export function usageSummary(s: Pick<SubscriptionInfo, 'upload' | 'download' | 'total' | 'expire'>, nowMs = Date.now()): UsageSummary {
  const used = Math.max(0, s.upload) + Math.max(0, s.download)
  const total = Math.max(0, s.total)
  const percent = total > 0 ? Math.min(100, Math.round((used / total) * 1000) / 10) : 0
  let expireText = ''
  let daysLeft: number | null = null
  let expired = false
  if (s.expire > 0) {
    const ms = s.expire * 1000
    expireText = ymd(new Date(ms))
    daysLeft = Math.floor((ms - nowMs) / 86_400_000)
    expired = ms <= nowMs
  }
  return {
    hasTraffic: total > 0 || used > 0,
    used,
    total,
    percent,
    usedText: formatBytes(used),
    totalText: total > 0 ? formatBytes(total) : '不限',
    expireText,
    daysLeft,
    expired,
  }
}

/** Host of an http(s) URL, '' when it is not one. */
export function urlHost(s: string): string {
  try {
    const u = new URL(s.trim())
    return u.protocol === 'http:' || u.protocol === 'https:' ? u.hostname : ''
  }
  catch {
    return ''
  }
}

/**
 * An http(s) URL that is a single HTTP proxy share link (http://user:pass@host:port#name)
 * rather than a subscription address: it carries credentials, or a #name with
 * no path/query (subscriptions always have a path or query to download).
 */
export function isHttpProxyLink(s: string): boolean {
  try {
    const u = new URL(s.trim())
    if (u.protocol !== 'http:' && u.protocol !== 'https:')
      return false
    if (u.username)
      return true
    return !!u.hash && (u.pathname === '/' || u.pathname === '') && !u.search
  }
  catch {
    return false
  }
}

const SHARE_LINK_RE = /^(?:vless|vmess|ss|ssr|trojan|hysteria2?|hy2|tuic|socks5?|anytls|wireguard):\/\//i

/** What the user pasted, so the drawer can point them to the right tab. */
export function detectImportInput(s: string): 'empty' | 'url' | 'links' | 'other' {
  const t = s.trim()
  if (!t)
    return 'empty'
  const lines = t.split(/\s+/).filter(Boolean)
  if (lines.length === 1 && urlHost(lines[0]!))
    return isHttpProxyLink(lines[0]!) ? 'links' : 'url'
  if (lines.some(l => SHARE_LINK_RE.test(l) || isHttpProxyLink(l)))
    return 'links'
  return 'other'
}

/** Group name shown for a node's source ('' = added by hand). */
export function sourceLabel(source: string | null | undefined): string {
  return source?.trim() || '手动添加'
}

/** Prefilled 组名 for a paste import: the subscription host, else 「粘贴导入」. */
export function defaultImportSource(text: string): string {
  const t = text.trim()
  if (detectImportInput(t) === 'url')
    return urlHost(t) || '粘贴导入'
  return '粘贴导入'
}

/** Number of share links in pasted text. */
export function countShareLinks(text: string): number {
  return text.trim().split(/\s+/).filter(l => SHARE_LINK_RE.test(l) || isHttpProxyLink(l)).length
}

/** The 「识别为：…」 chip for the paste box ('' when empty). */
export function importKindLabel(text: string): string {
  const t = text.trim()
  switch (detectImportInput(t)) {
    case 'empty':
      return ''
    case 'url':
      return '识别为：订阅链接'
    case 'links':
      return `识别为：${countShareLinks(t)} 条分享链接`
    default:
      return /^[\w+/=\s-]+$/.test(t) ? '识别为：Base64 订阅内容' : '识别为：配置内容'
  }
}

export type ImportErrorKind = 'empty' | 'network' | 'none' | 'other'

/**
 * What went wrong with a paste import, from the API error (status + message) or an empty
 * preview: 'empty' = the subscription answered with nothing / 4xx (try another UA),
 * 'network' = the server could not download it, 'none' = no node links found.
 */
export function importErrorKind(err: { status: number, message: string } | null, nodesFound = 0): ImportErrorKind {
  if (!err)
    return nodesFound > 0 ? 'other' : 'none'
  const m = err.message
  if (err.status === 403 || /订阅内容为空|HTTP 4\d\d/.test(m))
    return 'empty'
  if (err.status === 502 || err.status === 504 || /订阅下载失败/.test(m))
    return 'network'
  return 'other'
}

export interface NodeGroup<T> {
  source: string
  label: string
  nodes: T[]
  /** fastest successful latency in the group (null = none) */
  fastestMs: number | null
}

/** Nodes grouped by source (manual nodes last), keeping the given order inside a group. */
export function groupNodesBySource<T extends Pick<Node, 'source' | 'latencyMs' | 'enabled'>>(nodes: readonly T[]): NodeGroup<T>[] {
  const m = new Map<string, T[]>()
  for (const n of nodes) {
    const k = n.source?.trim() ?? ''
    m.set(k, [...(m.get(k) ?? []), n])
  }
  return [...m.entries()]
    .sort(([a], [b]) => (a === '' ? 1 : b === '' ? -1 : a.localeCompare(b, 'zh-CN')))
    .map(([source, list]) => {
      let fastestMs: number | null = null
      for (const n of list) {
        if (n.enabled && n.latencyMs !== null && n.latencyMs >= 0 && (fastestMs === null || n.latencyMs < fastestMs))
          fastestMs = n.latencyMs
      }
      return { source, label: sourceLabel(source), nodes: list, fastestMs }
    })
}

type TwinKey = Pick<Node, 'id' | 'serverId' | 'serverInbound' | 'directTwin'> & Partial<Pick<Node, 'viaTwin'>>

const twinKey = (n: TwinKey) => `${n.serverId}/${n.serverInbound ?? ''}`

/** v0.30 直连 twin or v0.31 额外中转 node: generated next to a node, chosen by hand only. */
export const isTwin = (n: Partial<Pick<Node, 'directTwin' | 'viaTwin'>>): boolean => !!(n.directTwin || n.viaTwin)

/**
 * The node behind the primary relay and its twins in this order: the node, its 「· 经 X」 nodes
 * (v0.31 额外中转, by id), its 「· 直连」 node (v0.30); the rest in the given order. Twins whose
 * node is not in the list stay where they are.
 */
export function orderTwins<T extends TwinKey>(nodes: readonly T[]): T[] {
  const sources = new Set(nodes.filter(n => n.serverId && !isTwin(n)).map(twinKey))
  const follows = (n: T) => !!n.serverId && isTwin(n) && sources.has(twinKey(n))
  const vias = new Map<string, T[]>()
  const directs = new Map<string, T[]>()
  for (const n of nodes) {
    if (!follows(n))
      continue
    const m = n.viaTwin ? vias : directs
    m.set(twinKey(n), [...(m.get(twinKey(n)) ?? []), n])
  }
  const out: T[] = []
  const placed = new Set<string>()
  for (const n of nodes) {
    if (follows(n))
      continue
    out.push(n)
    if (!n.serverId || isTwin(n) || placed.has(twinKey(n)))
      continue
    // once per key, even when two source rows share it
    placed.add(twinKey(n))
    out.push(...[...(vias.get(twinKey(n)) ?? [])].sort((a, b) => a.id - b.id), ...(directs.get(twinKey(n)) ?? []))
  }
  return out
}

export interface RouteChip {
  kind: 'via' | 'direct'
  /** 「经 X」 / 「直连」 */
  text: string
  title: string
}

/**
 * v0.30: the route chip of a node of 我的服务器: 「经 X」 behind a relay, 「直连」 for a 直连
 * twin, none for the other nodes (a server without a relay needs no extra chip).
 */
export function nodeRouteChip(n: Pick<Node, 'relayId' | 'directTwin' | 'serverId'> & Partial<Pick<Node, 'viaTwin'>>, relayName?: string): RouteChip | null {
  if (n.directTwin)
    return { kind: 'direct', text: '直连', title: '直连：从这里直接连这台服务器，不经过中转' }
  if (!n.relayId)
    return null
  const x = relayName || `#${n.relayId}`
  if (n.viaTwin && n.serverId)
    return { kind: 'via', text: `经 ${x}`, title: `经 ${x}（额外中转）：先连 ${x}，再由它转到这台服务器；只在手动选择时使用` }
  return {
    kind: 'via',
    text: `经 ${x}`,
    title: n.serverId ? `经 ${x}：先连 ${x}，再由它转到这台服务器` : `经 ${x}：先连 ${x}，再由它连到这个节点`,
  }
}
