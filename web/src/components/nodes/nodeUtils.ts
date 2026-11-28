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
