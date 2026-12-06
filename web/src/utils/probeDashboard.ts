// v0.31 我的服务器 as a probe dashboard: one row model per server shared by the summary tiles,
// the filter chips, the cards and the table; number formatting; the 「从家里到这台服务器」 strip.
// Pure: no Vue, no API calls (unit-tested in tests/probeDashboard.test.ts).

import type { QuotaLevel, Relay, ServerInfo, ServerLiveStatus, ServerPing, ServerPingRound, UsageServerRow } from '../api/types.ts'
import type { BarLevel, ProbeBadge, ProbeState } from './serverStatus.ts'
import type { Currency, ParsedPrice, RemainingResult } from './serverPrice.ts'
import { daysLeft } from './serverInfo.ts'
import { CURRENCY_ORDER, parsePrice, remainingValue } from './serverPrice.ts'
import { isExitServer } from './servers.ts'
import { percentText, probeBadge, probeState } from './serverStatus.ts'
import { modeSuffix, quotaLevelFor, warnPercentsOf } from './traffic.ts'

// ---------------------------------------------------------------------------
// numbers
// ---------------------------------------------------------------------------

const UNITS = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']

/** bytes → { value: '54.7', unit: 'GB' } (1 decimal, 1024 base, at most 3 digits before the point; 0 / bad → '0', 'B') */
export function tileBytes(n: number | null | undefined): { value: string, unit: string } {
  if (typeof n !== 'number' || !Number.isFinite(n) || n <= 0)
    return { value: '0', unit: 'B' }
  let i = 0
  let v = n
  // at most three digits before the point (「1000.5 GB」 is 「0.98 TB」): the next unit from 1000 on
  while (v >= 1000 && i < UNITS.length - 1) {
    v /= 1024
    i++
  }
  // 999.96 GB would print as 「1000.0 GB」: move up one unit
  if ((i === 0 ? Math.round(v) : Number(v.toFixed(1))) >= 1000 && i < UNITS.length - 1) {
    v /= 1024
    i++
  }
  if (i === 0)
    return { value: String(Math.round(v)), unit: 'B' }
  // below 1 (just moved up): two decimals, so 1000 GB and 1023 GB do not both read 「1.0 TB」
  return { value: v < 0.995 ? v.toFixed(2) : v.toFixed(1), unit: UNITS[i]! }
}

/**
 * a quota as the user typed it in GB: 「500 GB」, from 1000 on in TB the way plans are sold
 * (1000 → 「1 TB」, 1500 → 「1.5 TB」, 10000 → 「10 TB」): three digits at most, and the used
 * amount next to it (「1.5 TB / 1.5 TB」) is not in a different unit
 */
export function quotaGbText(gb: number): string {
  if (gb < 1000)
    return `${gb} GB`
  return `${Number((gb / 1000).toFixed(gb >= 100000 ? 0 : 1))} TB`
}

/** bytes → 「405.7 GB」 */
export function shortBytes(n: number | null | undefined): string {
  const t = tileBytes(n)
  return `${t.value} ${t.unit}`
}

/** bytes/s → { value: '12.6', unit: 'MB/s' } */
export function tileRate(bps: number | null | undefined): { value: string, unit: string } {
  const t = tileBytes(bps)
  return { value: t.value, unit: `${t.unit}/s` }
}

/** bytes/s → 「57.0 KB/s」 */
export function shortRate(bps: number | null | undefined): string {
  const t = tileRate(bps)
  return `${t.value} ${t.unit}`
}

/** the 「在线 N 天」 chip: ≥ 1 day in days, ≥ 1 hour in hours, else minutes (at least 1) */
export function uptimeText(sec: number | null | undefined): string {
  const s = typeof sec === 'number' && Number.isFinite(sec) && sec > 0 ? sec : 0
  if (s >= 86400)
    return `在线 ${Math.floor(s / 86400)} 天`
  if (s >= 3600)
    return `在线 ${Math.floor(s / 3600)} 小时`
  return `在线 ${Math.max(1, Math.floor(s / 60))} 分钟`
}

const load = (v: number | undefined) => (typeof v === 'number' && Number.isFinite(v) ? v : 0).toFixed(2)

/** 「0.01 · 0.04 · 0.00」 (1 / 5 / 15 min); only load1 on older backends */
export function loadText(st: Pick<ServerLiveStatus, 'load1' | 'load5' | 'load15'>): string {
  if (typeof st.load5 !== 'number' || typeof st.load15 !== 'number')
    return load(st.load1)
  return [st.load1, st.load5, st.load15].map(load).join(' · ')
}

/** load1 and the rest (「 · 0.04 · 0.00」, '' on older backends): a narrow meter shows load1 only */
export function loadParts(st: Pick<ServerLiveStatus, 'load1' | 'load5' | 'load15'>): { first: string, rest: string } {
  const all = loadText(st)
  const first = load(st.load1)
  return { first, rest: all.slice(first.length) }
}

// ---------------------------------------------------------------------------
// 从家里到这台服务器 (ping strip)
// ---------------------------------------------------------------------------

export type PingTone = 'ok' | 'warn' | 'bad' | 'none'

/** ok < 150 ms, warn < 300 ms, bad from 300 ms or any lost attempt; none = no round or a skipped one */
export function pingTone(r: ServerPingRound | null | undefined): PingTone {
  if (!r || pingSkipped(r))
    return 'none'
  if (r.lost > 0 || r.ms === null)
    return 'bad'
  if (r.ms >= 300)
    return 'bad'
  return r.ms >= 150 ? 'warn' : 'ok'
}

/** the last n rounds, right-aligned (newest at the right), missing slots null */
export function pingSlots(p: ServerPing | null | undefined, n = 30): (ServerPingRound | null)[] {
  const rounds = (p?.rounds ?? []).slice(-n)
  return [...Array.from<null>({ length: n - rounds.length }).fill(null), ...rounds]
}

/** the round was not measured (sent 0, kind via: no connection to the relay, forwarding not allowed) */
export function pingSkipped(r: ServerPingRound | null | undefined): boolean {
  return !!r && r.sent === 0
}

/** every attempt of the round lost */
export function pingAllLost(r: ServerPingRound | null | undefined): boolean {
  return !!r && r.sent > 0 && (r.ms === null || r.lost >= r.sent)
}

/**
 * tick height in px: an answered round is a real bar (5/9 of the strip, 10 of 18 px) that grows to
 * full height at 300 ms (secondary to colour); all lost is full height (hatched); no round is a stub
 */
export function pingTickHeight(r: ServerPingRound | null | undefined, max = 18): number {
  if (!r || pingSkipped(r))
    return 3
  if (pingAllLost(r))
    return max
  const lo = (max * 5) / 9
  return lo + (max - lo) * Math.min(1, Math.max(0, (r.ms ?? 0) / 300))
}

function hms(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime()))
    return ''
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}

/**
 * tooltip of one tick: 「10:00:00 · 58 ms · 丢包 0/3」; through a relay (kind via) also
 * 「家里到中转 160 ms · 中转到出口 211 ms」 (the second is the total minus the first); a skipped
 * round 「10:00:00 · 没测 · <why>」
 */
export function pingTickText(r: ServerPingRound | null | undefined): string {
  if (!r)
    return '没有数据'
  const parts = [hms(r.at)]
  if (pingSkipped(r)) {
    parts.push('没测', r.error ?? '')
    return parts.filter(Boolean).join(' · ')
  }
  const leg = typeof r.relayMs === 'number' ? r.relayMs : null
  if (r.ms === null) {
    parts.push('无应答', `丢包 ${r.lost}/${r.sent}`)
    if (leg !== null)
      parts.push(`家里到中转 ${leg} ms`)
    if (r.error)
      parts.push(r.error)
  }
  else {
    parts.push(`${r.ms} ms`)
    // two medians of different measurements: the leg can come out at or above the total
    if (leg !== null) {
      const rest = r.ms - leg
      parts.push(`家里到中转 ${Math.min(leg, r.ms)} ms`, rest >= 1 ? `中转到出口 ${rest} ms` : '中转到出口 <1 ms')
    }
    if (r.error)
      parts.push(r.error)
    else parts.push(`丢包 ${r.lost}/${r.sent}`)
  }
  return parts.filter(Boolean).join(' · ')
}

/** 「12.5%」 / 「0%」 */
export function lossText(loss: number | null | undefined): string {
  if (typeof loss !== 'number' || !Number.isFinite(loss))
    return '—'
  return loss === 0 ? '0%' : `${Math.round(loss * 10) / 10}%`
}

/** the strip's current tone: the last round (none without rounds) */
export function pingNowTone(p: ServerPing | null | undefined): PingTone {
  return pingTone(p?.rounds.at(-1))
}

/** what the strip measures: 「TCP 443」 / 「SSH 端口 22」 / '' */
export function pingPortLabel(p: Pick<ServerPing, 'kind' | 'port'>): string {
  if (!p.port)
    return ''
  return p.kind === 'ssh' ? `SSH 端口 ${p.port}` : `TCP ${p.port}`
}

/** tooltip parts longer than this may wrap inside themselves (PingStrip) */
export const PING_TIP_NOWRAP_MAX = 14

/** kind via: the round's error when the relay itself did not answer (the exit may be fine) */
export const PING_ERR_VIA_RELAY = '中转机没有应答（家里到中转这一段不通）'

/** the relay's name for kind via (「中转」 when the backend sent none) */
export function pingViaName(p: Pick<ServerPing, 'viaRelayName'>): string {
  return p.viaRelayName?.trim() || '中转'
}

/** the strip's header: 「经 搬瓦工美国加州 · TCP 26727」 for kind via, else pingPortLabel */
export function pingPathLabel(p: Pick<ServerPing, 'kind' | 'port' | 'viaRelayName'>): string {
  const port = pingPortLabel(p)
  if (p.kind !== 'via')
    return port
  return [`经 ${pingViaName(p)}`, port].filter(Boolean).join(' · ')
}

/** screen-reader summary of the strip */
export function pingAria(p: ServerPing): string {
  const what = p.kind === 'via' ? `从家里经 ${pingViaName(p)} 到这台服务器` : '从家里到这台服务器'
  if (p.kind === 'none')
    return `${what}：${p.error || '没有可以测的端口'}`
  if (!p.rounds.length)
    return `${what}：测量中`
  if (pingSkipped(p.rounds.at(-1)))
    return `${what}：最近一轮没测${p.error ? `（${p.error}）` : ''}`
  const now = p.ms === null ? '无应答' : `${p.ms} 毫秒`
  return `${what}：现在 ${now}，最近 15 分钟丢包 ${lossText(p.loss)}`
}

// ---------------------------------------------------------------------------
// one row per server
// ---------------------------------------------------------------------------

export interface ServerRowModel {
  server: Relay
  live?: ServerLiveStatus
  probe: ProbeState
  badge: ProbeBadge
  usage?: UsageServerRow
  ping?: ServerPing
  price: ParsedPrice | null
  remaining: RemainingResult | null
  daysLeft: number | null
  fav: boolean
}

export interface RowInput {
  live?: ServerLiveStatus
  /** ms since the live answer arrived */
  age: number
  usage?: UsageServerRow
  ping?: ServerPing
  fav: boolean
  today?: Date
}

export function buildRow(server: Relay, i: RowInput): ServerRowModel {
  const probe = probeState(i.live, server, i.age)
  return {
    server,
    live: i.live,
    probe,
    badge: probeBadge(probe),
    usage: i.usage,
    ping: i.ping,
    price: parsePrice(server.info?.price),
    remaining: remainingValue(server.info, i.today),
    daysLeft: daysLeft(server.info?.expiresAt, i.today),
    fav: i.fav,
  }
}

/** the server answers live and the answer is fresh */
export function isOnline(r: Pick<ServerRowModel, 'probe'>): boolean {
  return r.probe.kind === 'data' && r.probe.online
}

// ---------------------------------------------------------------------------
// filters
// ---------------------------------------------------------------------------

export type RoleFilter = 'all' | 'exit' | 'relay'

export function roleMatch(s: Pick<Relay, 'inbounds' | 'roleRelay'>, role: string): boolean {
  if (role === 'exit')
    return isExitServer(s)
  if (role === 'relay')
    return !isExitServer(s) || s.roleRelay !== false
  return true
}

/** case-insensitive search on name, host, address, provider, note and protocol names */
export function searchMatch(s: Pick<Relay, 'name' | 'host' | 'serverAddress' | 'inbounds'> & { info?: ServerInfo }, q: string | null | undefined): boolean {
  const t = (q ?? '').trim().toLowerCase()
  if (!t)
    return true
  const hay = [s.name, s.host, s.serverAddress, s.info?.provider, s.info?.note, ...(s.inbounds ?? []).map(ib => ib.label)]
  return hay.some(v => !!v && v.toLowerCase().includes(t))
}

/** online and CPU ≥ 80 % or memory ≥ 90 % or disk ≥ 90 % */
export function highLoad(p: ProbeState): boolean {
  return p.kind === 'data' && p.online && (p.cpu.pct >= 80 || p.mem.pct >= 90 || p.disk.pct >= 90)
}

function usedOf(u: UsageServerRow): number {
  return u.periodUsed ?? u.periodTraffic ?? 0
}

/** a quota is set and ≥ 80 % used (or the server already warns) */
export function quotaNearlyFull(u: UsageServerRow | null | undefined): boolean {
  if (!u || !(u.trafficQuotaGb > 0))
    return false
  return usedOf(u) / (u.trafficQuotaGb * 1024 ** 3) >= 0.8 || (!!u.level && u.level !== 'ok')
}

export type ChipKey = 'fav' | 'offline' | 'load' | 'expiring' | 'quota' | 'problem' | 'new'
export const CHIP_KEYS: readonly ChipKey[] = ['fav', 'offline', 'load', 'expiring', 'quota', 'problem', 'new']

/**
 * 离线: the live status says so, or (no live data at all) the last ping round got no answer; not when
 * only the relay in front of it did not answer (kind via: the relay is the one that is down)
 */
export function rowOffline(r: Pick<ServerRowModel, 'badge' | 'probe' | 'ping'>): boolean {
  if (r.badge === 'offline')
    return true
  const last = r.ping?.rounds.at(-1)
  if (r.ping?.kind === 'via' && last?.error === PING_ERR_VIA_RELAY)
    return false
  return r.probe.kind === 'none' && !!last && last.sent > 0 && last.lost === last.sent
}

export function chipMatch(key: ChipKey, r: ServerRowModel, favs: ReadonlySet<number>): boolean {
  switch (key) {
    case 'fav':
      return favs.has(r.server.id)
    case 'offline':
      return rowOffline(r)
    case 'load':
      return highLoad(r.probe)
    case 'expiring':
      return r.daysLeft !== null && r.daysLeft <= 30
    case 'quota':
      return quotaNearlyFull(r.usage)
    case 'problem':
      return r.server.status === 'failed' || r.server.status === 'unreachable'
    case 'new':
      return r.server.status === 'new' || !!r.server.pendingDeploy
  }
}

export function chipCounts(rows: readonly ServerRowModel[], favs: ReadonlySet<number>): Record<ChipKey, number> {
  const out = Object.fromEntries(CHIP_KEYS.map(k => [k, 0])) as Record<ChipKey, number>
  for (const r of rows) {
    for (const k of CHIP_KEYS) {
      if (chipMatch(k, r, favs))
        out[k]++
    }
  }
  return out
}

/** favourites first, then the given order (stable) */
export function favFirst<T extends { fav: boolean }>(rows: readonly T[]): T[] {
  return [...rows.filter(r => r.fav), ...rows.filter(r => !r.fav)]
}

/** localStorage['sy-fav:servers'] → unique ids (bad JSON → none) */
export function parseFavIds(raw: string | null | undefined): number[] {
  if (!raw)
    return []
  try {
    const v: unknown = JSON.parse(raw)
    if (!Array.isArray(v))
      return []
    return [...new Set(v.filter((x): x is number => typeof x === 'number' && Number.isInteger(x) && x > 0))]
  }
  catch {
    return []
  }
}

// ---------------------------------------------------------------------------
// card cells
// ---------------------------------------------------------------------------

export interface QuotaMeter {
  /** quota: bar; unlimited: empty track; off: statistics switched off */
  kind: 'quota' | 'unlimited' | 'off'
  pct: number
  text: string
  level: BarLevel
  caption: string
  /** the last collection failed (caption suffix 「· 采集失败」) */
  error: boolean
}

function levelOf(l: QuotaLevel): BarLevel {
  return l === 'crit' ? 'bad' : l === 'warn' ? 'warn' : 'ok'
}

/** 本期流量 cell from the usage row; null = no row (relay-only, or usage not loaded) */
export function quotaMeter(u: UsageServerRow | null | undefined): QuotaMeter | null {
  if (!u)
    return null
  if (!u.statsEnabled)
    return { kind: 'off', pct: 0, text: '—', level: 'ok', caption: '用量统计已关闭', error: false }
  const used = usedOf(u)
  const error = !!u.lastError
  if (!(u.trafficQuotaGb > 0))
    return { kind: 'unlimited', pct: 0, text: '不限', level: 'ok', caption: `${shortBytes(used)} / 不限额`, error }
  const quota = u.trafficQuotaGb * 1024 ** 3
  const pct = (used / quota) * 100
  const level = u.level ?? quotaLevelFor(pct, warnPercentsOf(u.warnPercents), u.projected > quota)
  return {
    kind: 'quota',
    pct: Math.min(100, Math.max(0, pct)),
    text: pct > 100 ? '超出' : percentText(pct),
    level: levelOf(level),
    caption: `${shortBytes(used)} / ${quotaGbText(u.trafficQuotaGb)}${modeSuffix(u.trafficMode)}`,
    error,
  }
}

export interface ExpiryBox {
  /** short, fits a narrow box: 剩 N 天 / 今天到期 / 过期 N 天 / 未填到期日 */
  text: string
  /** the same in full words (tooltip, screen readers): 剩余 N 天 / 已过期 N 天 */
  long: string
  tone: 'bad' | 'warn' | 'plain' | 'none'
}

/** the 到期 box: bad when expired (or due today without auto-renew), warn within 7 days without auto-renew */
export function expiryBox(left: number | null, autoRenew: boolean): ExpiryBox {
  if (left === null)
    return { text: '未填到期日', long: '未填到期日', tone: 'none' }
  if (left < 0)
    return { text: `过期 ${-left} 天`, long: `已过期 ${-left} 天`, tone: 'bad' }
  if (left === 0)
    return { text: '今天到期', long: '今天到期', tone: autoRenew ? 'plain' : 'bad' }
  return { text: `剩 ${left} 天`, long: `剩余 ${left} 天`, tone: left <= 7 && !autoRenew ? 'warn' : 'plain' }
}

export const REMAINING_WHY: Record<'price' | 'once' | 'noExpiry' | 'noPrice', string> = {
  price: '价格看不懂，算不出剩余价值',
  once: '一次性付款需要填购买日期才能算剩余价值',
  noExpiry: '填了到期日才能算剩余价值',
  noPrice: '没填价格',
}

// ---------------------------------------------------------------------------
// summary tiles
// ---------------------------------------------------------------------------

export interface SummaryTiles {
  /** online servers (fresh answer) */
  online: number
  memUsed: number
  memTotal: number
  diskUsed: number
  diskTotal: number
  txRate: number
  rxRate: number
  /** Σ 本期流量 of exits with statistics on; null when there is none */
  period: number | null
  periodCount: number
  /** since boot, servers with data (online or last known) */
  txTotal: number
  rxTotal: number
  dataCount: number
}

export function summarize(rows: readonly ServerRowModel[]): SummaryTiles {
  const t: SummaryTiles = { online: 0, memUsed: 0, memTotal: 0, diskUsed: 0, diskTotal: 0, txRate: 0, rxRate: 0, period: null, periodCount: 0, txTotal: 0, rxTotal: 0, dataCount: 0 }
  const n = (v: number | undefined) => (typeof v === 'number' && Number.isFinite(v) && v > 0 ? v : 0)
  for (const r of rows) {
    const st = r.live
    if (st && r.probe.kind === 'data') {
      t.dataCount++
      t.txTotal += n(st.txTotal)
      t.rxTotal += n(st.rxTotal)
      if (r.probe.online) {
        t.online++
        t.memUsed += n(st.memUsed)
        t.memTotal += n(st.memTotal)
        t.diskUsed += n(st.diskUsed)
        t.diskTotal += n(st.diskTotal)
        t.txRate += n(st.txRate)
        t.rxRate += n(st.rxRate)
      }
    }
    if (r.usage?.statsEnabled) {
      t.periodCount++
      t.period = (t.period ?? 0) + n(usedOf(r.usage))
    }
  }
  return t
}

// ---------------------------------------------------------------------------
// table sorting
// ---------------------------------------------------------------------------

export type SortKey = 'name' | 'state' | 'cpu' | 'mem' | 'disk' | 'quota' | 'rate' | 'ping' | 'days' | 'value'

const STATE_ORDER: Record<string, number> = { online: 0, connecting: 1, offline: 2 }

function currencyRank(c: Currency): number {
  const i = CURRENCY_ORDER.indexOf(c)
  return i < 0 ? 99 : i
}

/** the value a column sorts by; null = no data (always last) */
export function sortValue(r: ServerRowModel, key: SortKey): number | string | null {
  const data = r.probe.kind === 'data' ? r.probe : null
  switch (key) {
    case 'name':
      return r.server.name
    case 'state':
      return r.badge ? STATE_ORDER[r.badge]! : null
    case 'cpu':
      return data ? data.cpu.pct : null
    case 'mem':
      return data ? data.mem.pct : null
    case 'disk':
      return data ? data.disk.pct : null
    case 'quota': {
      const u = r.usage
      if (!u?.statsEnabled)
        return null
      // with a quota by percent; unlimited ones after them, by bytes used
      return u.trafficQuotaGb > 0 ? (usedOf(u) / (u.trafficQuotaGb * 1024 ** 3)) * 100 : 1e7 + usedOf(u) / 1024 ** 3
    }
    case 'rate':
      return data?.online && r.live ? (r.live.rxRate || 0) + (r.live.txRate || 0) : null
    case 'ping': {
      // every attempt lost = worst (+∞); a server with no measurement at all, or whose last round
      // was not measured (kind via, sent 0), goes last
      const p = r.ping
      if (!p || (p.ms === null && p.loss === null) || pingSkipped(p.rounds.at(-1)))
        return null
      return p.ms ?? Number.POSITIVE_INFINITY
    }
    case 'days':
      return r.daysLeft
    case 'value': {
      const v = r.remaining
      if (!v || 'skip' in v)
        return null
      // by currency, then amount
      return `${String(currencyRank(v.currency)).padStart(2, '0')}:${v.amount.toFixed(2).padStart(16, '0')}`
    }
  }
}

const collator = new Intl.Collator('zh-CN')

/**
 * Compare for an a-table sorter (the table negates the result for 'descend'): rows without a
 * value go last in both directions.
 */
export function compareRows(a: ServerRowModel, b: ServerRowModel, key: SortKey, order?: 'ascend' | 'descend' | null): number {
  const x = sortValue(a, key)
  const y = sortValue(b, key)
  const last = order === 'descend' ? -1 : 1
  if (x === null || y === null)
    return x === y ? 0 : x === null ? last : -last
  if (typeof x === 'string' && typeof y === 'string')
    return key === 'name' ? collator.compare(x, y) : x < y ? -1 : x > y ? 1 : 0
  // two +∞ (all lost) would give NaN
  return x === y ? 0 : Number(x) - Number(y)
}
