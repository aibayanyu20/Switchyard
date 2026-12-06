// Pure helpers for the nodes page / import drawer (unit-tested with node:test).

import type { Node, NodeLiveStat, OutboundRef, SubscriptionInfo } from '../../api/types.ts'
import type { Tone } from '../../utils/status.ts'
import { formatBytes as fmtBytes, formatRate } from '../../utils/format.ts'
import { latencyTone } from '../../utils/status.ts'
import { todayTotal } from '../../utils/traffic.ts'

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

// ---------------------------------------------------------------------------
// r17 节点 page look: names inside a group, the group summary, the tile's chips, latency and
// meta line, the status filter counts. Pure; the SFCs only render what these return.
// ---------------------------------------------------------------------------

/**
 * The name shown on a tile inside its group: 「搬瓦工美国加州 · Trojan」 under the
 * 「搬瓦工美国加州」 header reads 「Trojan」. Only a real 「<label> · 」 prefix is cut, and only
 * when something is left; any other name (renamed, external, manual) stays whole.
 */
export function shortNodeName(name: string, groupLabel?: string | null): string {
  const label = groupLabel?.trim()
  if (!label)
    return name
  const prefix = `${label} · `
  if (!name.startsWith(prefix))
    return name
  const rest = name.slice(prefix.length).trim()
  return rest || name
}

/** where a node comes from (the group header icon, the table's 来源 cell) */
export type NodeSourceKind = 'server' | 'external' | 'manual' | 'import'

export function nodeSourceKind(n: Partial<Pick<Node, 'serverId' | 'extSubId' | 'source'>>): NodeSourceKind {
  if (n.serverId)
    return 'server'
  if (n.extSubId)
    return 'external'
  return n.source?.trim() ? 'import' : 'manual'
}

export const SOURCE_KIND_TIP: Record<NodeSourceKind, string> = {
  server: '由「我的服务器」生成',
  external: '外部订阅：跟着订阅自动更新',
  manual: '手动添加的节点',
  import: '粘贴导入的订阅或分享链接',
}

export interface NodeGroupStats {
  total: number
  enabled: number
  /** enabled and tested ok (= the 「可用」 filter) */
  ok: number
  /** enabled and timed out (= the 「超时」 filter) */
  timeout: number
  /** enabled, never tested */
  untested: number
  disabled: number
  fastestMs: number | null
}

export function groupStats(nodes: readonly Pick<Node, 'enabled' | 'latencyMs'>[]): NodeGroupStats {
  const s: NodeGroupStats = { total: nodes.length, enabled: 0, ok: 0, timeout: 0, untested: 0, disabled: 0, fastestMs: null }
  for (const n of nodes) {
    if (!n.enabled) {
      s.disabled++
      continue
    }
    s.enabled++
    if (n.latencyMs === null || n.latencyMs === undefined) {
      s.untested++
    }
    else if (n.latencyMs < 0) {
      s.timeout++
    }
    else {
      s.ok++
      if (s.fastestMs === null || n.latencyMs < s.fastestMs)
        s.fastestMs = n.latencyMs
    }
  }
  return s
}

export interface SummaryPart {
  key: string
  /** plain text before the value (「最快」) */
  label?: string
  value: string
  /** colours the value only; none = the header's muted text */
  tone?: Tone | 'faint'
  /** left out on a narrow header (a phone): it says nothing the other parts do not */
  quiet?: boolean
}

/**
 * The group header's summary, never empty: 「4 个 · 可用 4/4 · 最快 309 ms」, 「2 个 · 全部超时」,
 * 「2 个 · 未测速」, with 「· 1 个已停用」 when some are off. Only the meaningful part is toned.
 */
export function groupSummary(nodes: readonly Pick<Node, 'enabled' | 'latencyMs'>[]): SummaryPart[] {
  const s = groupStats(nodes)
  const count: SummaryPart = { key: 'count', value: `${s.total} 个` }
  const out: SummaryPart[] = [count]
  if (!s.enabled) {
    if (s.total)
      out.push({ key: 'state', value: '全部已停用', tone: 'faint' })
    return out
  }
  if (!s.ok && s.timeout === s.enabled) {
    out.push({ key: 'state', value: '全部超时', tone: 'bad' })
  }
  else if (!s.ok && !s.timeout) {
    out.push({ key: 'state', value: '未测速', tone: 'faint' })
  }
  else {
    // none usable but some timed out (the rest untested): as bad as 全部超时
    out.push({ key: 'state', label: '可用', value: `${s.ok}/${s.enabled}`, tone: s.timeout ? (s.ok ? 'warn' : 'bad') : undefined, quiet: !s.timeout })
    // a phone shows 「可用 3/4」 when something is amiss: its 「/4」 says the size, 「5 个」 can go
    if (s.timeout)
      count.quiet = true
  }
  if (s.fastestMs !== null)
    out.push({ key: 'fast', label: '最快', value: `${s.fastestMs} ms`, tone: latencyTone(s.fastestMs) })
  if (s.disabled)
    out.push({ key: 'off', value: `${s.disabled} 个已停用`, tone: 'faint', quiet: true })
  return out
}

/** one string of the summary (aria / title) */
export function groupSummaryText(parts: readonly SummaryPart[]): string {
  return parts.map(p => (p.label ? `${p.label} ${p.value}` : p.value)).join(' · ')
}

/** 「TLS」 / 「Reality」: one casing on the tile, the table and the import preview */
export function securityLabel(security: string | null | undefined): string {
  const s = (security ?? '').trim()
  return s.toLowerCase() === 'reality' ? 'Reality' : s.toUpperCase()
}

/**
 * Chip tones: colour only where it means something. neutral = facts (protocol, transport,
 * security, 已停用); plain = the 直连 twin (outlined, no hue); accent = the relay route and the
 * rules link; warn / bad = a problem (the icon carries the hue, the text stays readable).
 */
export type NodeChipTone = 'neutral' | 'plain' | 'accent' | 'warn' | 'bad'

export interface NodeChip {
  key: string
  text: string
  tone: NodeChipTone
  title?: string
  /** a button chip (the rules link) */
  act?: 'rules'
}

/** protocol · transport · security, all neutral (no per-protocol hue) */
export function protocolChips(n: Pick<Node, 'protocol' | 'transport' | 'security'>): NodeChip[] {
  const out: NodeChip[] = [{ key: 'protocol', text: n.protocol || '?', tone: 'neutral' }]
  if (n.transport)
    out.push({ key: 'transport', text: n.transport, tone: 'neutral' })
  const sec = securityLabel(n.security)
  if (sec)
    out.push({ key: 'security', text: sec, tone: 'neutral' })
  return out
}

/** what a tile / row needs to know of the node's relay */
export interface RouteRelay {
  name: string
  enabled: boolean
  /** ready / deploying / unreachable / failed / new */
  status: string
}

/**
 * The route chip with the relay's health: 「经 X」 accent while the relay is ready, warn when it is
 * not, bad when it is gone, neutral when it is disabled; 「直连」 outlined. null = no chip.
 * `statusLabel` is the relay status in words (relayStatusMeta(...).label).
 */
export function routeChip(
  n: Pick<Node, 'relayId' | 'directTwin' | 'serverId'> & Partial<Pick<Node, 'viaTwin'>>,
  relay: RouteRelay | undefined,
  relaysLoaded: boolean,
  statusLabel = '',
): NodeChip | null {
  const chip = nodeRouteChip(n, relay?.name)
  if (!chip)
    return null
  if (chip.kind === 'direct')
    return { key: 'route', text: chip.text, tone: 'plain', title: chip.title }
  if (!relay) {
    return relaysLoaded
      ? { key: 'route', text: chip.text, tone: 'bad', title: `中转机 #${n.relayId} 已不存在：经由它的连接会失败，不会改走直连` }
      : { key: 'route', text: chip.text, tone: 'accent', title: chip.title }
  }
  if (!relay.enabled)
    return { key: 'route', text: chip.text, tone: 'neutral', title: `中转机「${relay.name}」已停用：经由它的连接会失败，不会改走直连` }
  if (relay.status !== 'ready')
    return { key: 'route', text: chip.text, tone: 'warn', title: `中转机${statusLabel}：经由它的连接会失败，不会改走直连` }
  return { key: 'route', text: chip.text, tone: 'accent', title: chip.title }
}

export const REMOVED_TIP = '订阅里已经没有这个节点，但还有设备或规则在用，所以先停用保留。改掉引用后可以在外部订阅里刷新或删除。'

/**
 * A node's state chips in priority order: 已从订阅移除 (warn) or 已停用 (neutral, `disabled`
 * only: the table has its own switch), then the route chip.
 */
export function stateChips(
  n: Pick<Node, 'enabled'> & Partial<Pick<Node, 'extRemoved'>>,
  route: NodeChip | null,
  opts: { disabled?: boolean } = {},
): NodeChip[] {
  const out: NodeChip[] = []
  if (n.extRemoved)
    out.push({ key: 'removed', text: '已从订阅移除', tone: 'warn', title: REMOVED_TIP })
  else if (!n.enabled && opts.disabled !== false)
    out.push({ key: 'off', text: '已停用', tone: 'neutral', title: '节点已停用：设备和规则不会用它' })
  if (route)
    out.push(route)
  return out
}

/** The tile's one chip line, in priority order (the ones that do not fit go behind 「+N」). */
export function tileChips(
  n: Pick<Node, 'enabled' | 'protocol' | 'transport' | 'security'> & Partial<Pick<Node, 'extRemoved'>>,
  route: NodeChip | null,
  rules: number,
): NodeChip[] {
  return [
    ...stateChips(n, route),
    ...protocolChips(n),
    ...(rules > 0 ? [{ key: 'rules', text: `${rules} 条规则`, tone: 'accent' as const, title: '本节点专属规则', act: 'rules' as const }] : []),
  ]
}

/**
 * How many chips fit one line, decided from the chip widths (not from where they wrapped): all of
 * them when they fit the whole line, else as many as fit (line − room for 「+N」).
 */
export function fitChipCount(widths: readonly number[], line: number, gap: number, moreRoom: number): number {
  const all = widths.reduce((n, w, i) => n + w + (i ? gap : 0), 0)
  if (all <= line + 0.5)
    return widths.length
  const room = line - moreRoom
  let used = 0
  let fit = 0
  for (const w of widths) {
    const next = used + (fit ? gap : 0) + w
    if (next > room + 0.5)
      break
    used = next
    fit++
  }
  return fit
}

export interface LatencyView {
  state: 'testing' | 'off' | 'none' | 'bad' | 'ms'
  /** 「309」 / 「超时」 / 「未测速」 / 「—」 / '' while testing */
  value: string
  tone: Tone | 'faint'
}

/** The tile's latency: the number (「ms」 drawn apart), 超时, 未测速, 「—」 when disabled, a spinner. */
export function latencyView(ms: number | null | undefined, o: { testing?: boolean, enabled?: boolean } = {}): LatencyView {
  if (o.testing)
    return { state: 'testing', value: '', tone: 'busy' }
  if (o.enabled === false)
    return { state: 'off', value: '—', tone: 'faint' }
  if (ms === null || ms === undefined)
    return { state: 'none', value: '未测速', tone: 'faint' }
  if (ms < 0)
    return { state: 'bad', value: '超时', tone: 'bad' }
  return { state: 'ms', value: String(ms), tone: latencyTone(ms) }
}

export interface MetaPart {
  key: 'use' | 'today' | 'down' | 'up' | 'conn' | 'tested' | 'idle'
  text: string
}

/**
 * The tile's meta line (always reserved, one line): 「3 台在用 · 今日 3.6 GB · ↓2.1 MB/s ↑96 KB/s」.
 * Rates only when above 0 (an open but idle node says 「N 个连接」); with no use and no traffic
 * 「测于 12 分钟前」; 「还没有设备用它」 for an untested, unused node.
 */
export function nodeMetaParts(used: number, live: Pick<NodeLiveStat, 'downRate' | 'upRate' | 'connections' | 'today'> | null | undefined, testedAgo: string): MetaPart[] {
  const out: MetaPart[] = []
  if (used > 0)
    out.push({ key: 'use', text: `${used} 台在用` })
  const today = todayTotal(live)
  if (today > 0)
    out.push({ key: 'today', text: `今日 ${fmtBytes(today)}` })
  const down = live?.downRate ?? 0
  const up = live?.upRate ?? 0
  if (down > 0)
    out.push({ key: 'down', text: formatRate(down) })
  if (up > 0)
    out.push({ key: 'up', text: formatRate(up) })
  if (down <= 0 && up <= 0 && (live?.connections ?? 0) > 0)
    out.push({ key: 'conn', text: `${live!.connections} 个连接` })
  if (!out.length && testedAgo)
    out.push({ key: 'tested', text: `测于 ${testedAgo}` })
  // never an empty line: an untested, unused node says so (as the ⋯ menu does)
  if (!out.length)
    out.push({ key: 'idle', text: '还没有设备用它' })
  return out
}

/**
 * 按今日流量: busiest first; the ties (most nodes: no traffic today) keep the default grouped
 * order (`base`), enabled before disabled, so the list does not look shuffled.
 */
export function trafficOrder<T extends Pick<Node, 'id' | 'enabled'>>(base: readonly T[], today: (n: T) => number): T[] {
  const at = new Map(base.map((n, i) => [n.id, i]))
  const bytes = new Map(base.map(n => [n.id, today(n)]))
  return [...base].sort((a, b) =>
    (bytes.get(b.id)! - bytes.get(a.id)!)
    || (Number(b.enabled) - Number(a.enabled))
    || (at.get(a.id)! - at.get(b.id)!))
}
