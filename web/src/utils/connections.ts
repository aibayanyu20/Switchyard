// v0.32 连接 page (like Clash Verge's Connections / Logs): who is using the network, where to and
// over which 线路. Display text, sorting, filtering and the client-side lists of 已结束 / 请求日志.
// Pure: no Vue, no API calls (unit-tested in tests/connections.test.ts).

import type { ConnDayQuery } from '../api/connections.ts'
import type { ConnDayFacet, ConnDayFacets, ConnDevice, ConnFacet, ConnHistory, ConnRoute, ConnRow, ConnSortKey, ConnTop, RequestLogResult, RequestLogRow } from '../api/types.ts'
import { formatTime, hostPort } from './format.ts'
import { shortBytes, shortRate } from './probeDashboard.ts'

// ---------------------------------------------------------------------------
// the known limits (page help + README say the same)
// ---------------------------------------------------------------------------

export const CONN_LIMITS: readonly string[] = [
  '只看得到经过这台机器的流量（代理端口和旁路由）；直接用订阅节点的手机连的是服务器，这里看不到。',
  '只分得清设备，分不清是哪个 App / 进程。',
  '两次读取之间开了又关的连接不会出现在「已结束」里（「请求日志」里有，但没有流量）。',
  '速度是两次读取之间的平均值；连接结束前最后一次读取之后的流量不计入这条连接。',
  '没打开这个页面时每 10 秒才读一次，「已结束」的结束时间是估算的，可能差几秒。',
  '「请求日志」可能漏掉少量请求：sing-box 来不及送出的日志会被丢掉，sing-box 重启后重新连接的那几秒也记不到。',
  '「失败」只包括这台机器自己连不上的（域名解析失败、直连连不上、连不上节点）；节点或服务器那头连不上网站时，这里只显示走了哪个节点。',
  '页面上实时显示的「已结束」最多 2000 条、最近 1 小时，「请求日志」最多 5000 条；打开「长期保存」后还会按天存到硬盘（默认保留 7 天、最多 512 MB），在上方的日期里能翻看以前的记录。',
]

/** client-side caps (the server keeps the same) */
export const CLOSED_CAP = 2000
export const CLOSED_MAX_AGE_MS = 3_600_000
export const LOG_CAP = 5000

// ---------------------------------------------------------------------------
// text
// ---------------------------------------------------------------------------

type Target = Pick<ConnRow, 'host' | 'ip' | 'port'>

/** 「a.example.com:443」, 「1.2.3.4:80」, 「[2001:db8::1]:443」; no port when it is unknown */
export function connTarget(r: Target): string {
  const base = r.host || r.ip
  if (!base)
    return r.port > 0 ? `未知地址:${r.port}` : '未知地址'
  return r.port > 0 ? hostPort(base, r.port) : base
}

/** 'tcp' → 'TCP'; '' stays '' */
export function netLabel(n: string | null | undefined): string {
  return (n ?? '').toUpperCase()
}

/** the target's tooltip: the whole target, the destination IP behind a host name, the protocol */
export function connTargetTip(r: Target & { network: string }): string {
  const parts = [connTarget(r)]
  if (r.host)
    parts.push(r.ip ? `IP ${r.ip}` : 'IP 还不知道（交给线路去解析）')
  if (r.network)
    parts.push(netLabel(r.network))
  return parts.join(' · ')
}

/** bytes/s; null (a connection seen for the first time) → 「—」 */
export function rateText(bps: number | null | undefined): string {
  return typeof bps === 'number' && Number.isFinite(bps) ? shortRate(Math.max(0, bps)) : '—'
}

/** bytes → 「1.2 MB」 */
export function bytesText(n: number | null | undefined): string {
  return shortBytes(n)
}

/** 「8 秒」, 「3 分 05 秒」, 「1 小时 02 分」, 「2 天 3 小时」 */
export function durationText(sec: number | null | undefined): string {
  const s = typeof sec === 'number' && Number.isFinite(sec) && sec > 0 ? Math.floor(sec) : 0
  const p = (x: number) => String(x).padStart(2, '0')
  if (s < 60)
    return `${s} 秒`
  if (s < 3600)
    return `${Math.floor(s / 60)} 分 ${p(s % 60)} 秒`
  if (s < 86400)
    return `${Math.floor(s / 3600)} 小时 ${p(Math.floor(s / 60) % 60)} 分`
  return `${Math.floor(s / 86400)} 天 ${Math.floor(s / 3600) % 24} 小时`
}

/** 「刚刚」, 「12 秒前」, 「3 分钟前」, 「2 小时前」, then the date; '' for a bad time */
export function agoText(iso: string | null | undefined, nowMs: number): string {
  if (!iso)
    return ''
  const t = Date.parse(iso)
  if (Number.isNaN(t))
    return ''
  const s = Math.max(0, Math.floor((nowMs - t) / 1000))
  if (s < 5)
    return '刚刚'
  if (s < 60)
    return `${s} 秒前`
  if (s < 3600)
    return `${Math.floor(s / 60)} 分钟前`
  if (s < 86400)
    return `${Math.floor(s / 3600)} 小时前`
  return formatTime(iso)
}

/** the exact time for a tooltip (「2026/12/06 18:00:41」) */
export function exactTime(iso: string | null | undefined): string {
  return formatTime(iso)
}

// ---------------------------------------------------------------------------
// device, rule, 线路
// ---------------------------------------------------------------------------

export const NO_DEVICE = 'none'

/** the device filter's value of a row: the id, or 'none' */
export function deviceKey(d: ConnDevice | null | undefined): string {
  return d ? String(d.id) : NO_DEVICE
}

export interface DeviceView {
  /** the device page, or null (no device) */
  id: number | null
  name: string
  tip: string
}

/** a row's device: its name, or the client address when it is no device; a saved row's deleted device is not linked */
export function deviceView(r: { device: ConnDevice | null, sourceIp: string, path?: string }): DeviceView {
  if (r.device?.missing)
    return { id: null, name: r.device.name, tip: `这台设备已经删除（当时叫 ${r.device.name}）${r.sourceIp ? ` · ${r.sourceIp}` : ''}` }
  if (r.device)
    return { id: r.device.id, name: r.device.name, tip: r.sourceIp ? `${r.device.name} · ${r.sourceIp}` : r.device.name }
  const where = r.path === 'gateway' ? '经旁路由上网的' : ''
  return { id: null, name: r.sourceIp || '未知设备', tip: `${where}这台设备还没有添加到「设备」里${r.sourceIp ? `（${r.sourceIp}）` : ''}` }
}

/** the rule column: the friendly label (raw rule in the tooltip) */
export function ruleView(r: { ruleLabel: string, rule: string }): { text: string, tip: string } {
  const raw = r.rule.trim()
  return { text: r.ruleLabel || raw || '—', tip: raw || '没有匹配到规则' }
}

export type RouteChipTone = 'accent' | 'plain' | 'bad'

export interface RouteView {
  kind: ConnRoute['kind']
  /** node / server name ('' for 直连 / 拦截: the chip says it) */
  name: string
  /** 'node' → the 节点 page, 'relay' → the server page */
  nodeId: number | null
  relayId: number | null
  /** 「经 X」 (accent) / 「直连」 (outlined) / 「拦截」 (red): the same chips as the 节点 page */
  chip: { text: string, tone: RouteChipTone } | null
  tip: string
}

/** the 线路 cell: a node / server name with its 「经 X」 chip, or a 直连 / 拦截 chip */
export function routeView(route: ConnRoute): RouteView {
  const extra = [route.tag ? `出口 ${route.tag}` : '', route.chains?.length ? `链路 ${route.chains.join(' → ')}` : ''].filter(Boolean).join(' · ')
  const tail = extra ? `（${extra}）` : ''
  const base = { kind: route.kind, nodeId: route.nodeId, relayId: route.relayId }
  const via = route.viaName ? { text: `经 ${route.viaName}`, tone: 'accent' as const } : null
  switch (route.kind) {
    case 'direct':
      return { ...base, name: '', chip: { text: '直连', tone: 'plain' }, tip: `直连：不经过节点，从这台机器直接连出去${tail}` }
    case 'block':
      return { ...base, name: '', chip: { text: '拦截', tone: 'bad' }, tip: `被规则拦截，没有连出去${tail}` }
    case 'node':
      return { ...base, name: route.name, chip: via, tip: `${route.viaName ? `走节点「${route.name}」，先连 ${route.viaName} 再转过去` : `走节点「${route.name}」`}${tail}` }
    case 'relay':
      return { ...base, name: route.name, chip: via, tip: `走服务器「${route.name}」${tail}` }
    default:
      return { ...base, name: route.name || '其他', chip: null, tip: `${route.name || '其他'}${tail}` }
  }
}

export interface LogResultView {
  /** 走节点 / 直连 / 拦截 / 失败: the label of the result filter */
  label: string
  /** failed only: 「失败：连接超时」, sing-box's own text in the tooltip */
  failed: { text: string, tip: string } | null
}

export const LOG_RESULTS: readonly { value: RequestLogResult, label: string }[] = [
  { value: 'proxy', label: '走节点' },
  { value: 'direct', label: '直连' },
  { value: 'block', label: '拦截' },
  { value: 'failed', label: '失败' },
]

/** a request log row's result; the 线路 itself is rendered with routeView */
export function logResultView(r: Pick<RequestLogRow, 'result' | 'error' | 'errorDetail'>): LogResultView {
  const label = LOG_RESULTS.find(x => x.value === r.result)?.label ?? r.result
  if (r.result !== 'failed')
    return { label, failed: null }
  const why = r.error || '连接失败'
  return { label, failed: { text: `失败：${why}`, tip: r.errorDetail ? `${why}（${r.errorDetail}）` : why } }
}

// ---------------------------------------------------------------------------
// filter + search
// ---------------------------------------------------------------------------

export interface ConnFilter {
  /** 'all', a device id, or 'none' */
  device?: string
  /** 'all' or a route ref */
  route?: string
  /** live / 已结束: 'all' | 'tcp' | 'udp' */
  network?: string
  /** 请求日志: 'all' | a result */
  result?: string
  q?: string
}

type Filterable = { device: ConnDevice | null, sourceIp: string, host: string, ip: string, port: number, network: string, route: ConnRoute, result?: string }

/** host / IP (with or without the port) / device name / client address, case-insensitive */
export function searchMatch(r: Filterable, q: string | undefined): boolean {
  const kw = (q ?? '').trim().toLowerCase()
  if (!kw)
    return true
  return [connTarget(r), r.host, r.ip, r.sourceIp, r.device?.name ?? '']
    .some(s => s.toLowerCase().includes(kw))
}

export function matchConn(r: Filterable, f: ConnFilter): boolean {
  if (f.device && f.device !== 'all' && deviceKey(r.device) !== f.device)
    return false
  if (f.route && f.route !== 'all' && r.route.ref !== f.route)
    return false
  if (f.network && f.network !== 'all' && r.network !== f.network)
    return false
  if (f.result && f.result !== 'all' && r.result !== f.result)
    return false
  return searchMatch(r, f.q)
}

/** true when anything narrows the list */
export function isNarrowed(f: ConnFilter): boolean {
  return [f.device, f.route, f.network, f.result].some(v => !!v && v !== 'all') || !!f.q?.trim()
}

export interface FilterOption {
  value: string
  label: string
  count: number
}

function sortDeviceOptions(o: FilterOption[]): FilterOption[] {
  return o.sort((a, b) => (a.value === NO_DEVICE ? 1 : 0) - (b.value === NO_DEVICE ? 1 : 0) || b.count - a.count || a.label.localeCompare(b.label, 'zh-CN'))
}

const routeRank = (k: string) => (k === 'node' || k === 'relay' ? 0 : k === 'direct' ? 1 : k === 'block' ? 2 : 3)

function sortRouteOptions(o: Array<FilterOption & { kind: string }>): FilterOption[] {
  return o
    .sort((a, b) => routeRank(a.kind) - routeRank(b.kind) || b.count - a.count || a.label.localeCompare(b.label, 'zh-CN'))
    .map(({ kind: _k, ...x }) => x)
}

/**
 * The device filter's options from the rows: busiest first (then by name); rows with no device are
 * 「未添加的设备」. A picked value missing from the rows stays (with its remembered label), so the
 * select never shows a bare id.
 */
export function deviceOptions(rows: readonly Pick<Filterable, 'device'>[], keep?: { value: string, label: string }): FilterOption[] {
  const m = new Map<string, FilterOption>()
  for (const r of rows) {
    const k = deviceKey(r.device)
    const o = m.get(k)
    if (o)
      o.count++
    else m.set(k, { value: k, label: r.device ? r.device.name : '未添加的设备', count: 1 })
  }
  if (keep && keep.value !== 'all' && !m.has(keep.value))
    m.set(keep.value, { value: keep.value, label: keep.label, count: 0 })
  return sortDeviceOptions([...m.values()])
}

/** the 线路 filter's options: nodes / servers by use, then 直连, 拦截 and the rest */
export function routeOptions(rows: readonly Pick<Filterable, 'route'>[], keep?: { value: string, label: string }): FilterOption[] {
  const m = new Map<string, FilterOption & { kind: string }>()
  for (const r of rows) {
    const o = m.get(r.route.ref)
    if (o)
      o.count++
    else m.set(r.route.ref, { value: r.route.ref, label: r.route.text || r.route.name || r.route.ref, count: 1, kind: r.route.kind })
  }
  if (keep && keep.value !== 'all' && !m.has(keep.value))
    m.set(keep.value, { value: keep.value, label: keep.label, count: 0, kind: 'node' })
  return sortRouteOptions([...m.values()])
}

/**
 * The same options from the server's facets (正在连接: over every live connection, also the ones
 * past the rows that were sent), in the same order; a picked value missing from them stays.
 */
export function facetOptions(facets: readonly ConnFacet[], what: 'device' | 'route', keep?: { value: string, label: string }): FilterOption[] {
  const o = facets.map(f => ({ value: f.value, label: f.label || f.value, count: f.count, kind: f.kind ?? 'other' }))
  if (keep && keep.value !== 'all' && !o.some(x => x.value === keep.value))
    o.push({ value: keep.value, label: keep.label, count: 0, kind: 'node' })
  return what === 'device' ? sortDeviceOptions(o.map(({ kind: _k, ...x }) => x)) : sortRouteOptions(o)
}

/** the 正在连接 filters as the server's query (the server filters every live connection) */
export function liveQuery(f: ConnFilter): { device?: number | 'none', route?: string, network?: 'tcp' | 'udp', q?: string } {
  const out: { device?: number | 'none', route?: string, network?: 'tcp' | 'udp', q?: string } = {}
  if (f.device && f.device !== 'all')
    out.device = f.device === NO_DEVICE ? 'none' : Number(f.device)
  if (f.route && f.route !== 'all')
    out.route = f.route
  if (f.network === 'tcp' || f.network === 'udp')
    out.network = f.network
  const q = capBytes(f.q?.trim() ?? '', 200)
  if (q)
    out.q = q
  return out
}

/** at most `max` UTF-8 bytes (the server's limit is in bytes: 中文 is 3 each), never half a character */
export function capBytes(s: string, max: number): string {
  const enc = new TextEncoder()
  if (enc.encode(s).length <= max)
    return s
  let out = ''
  let n = 0
  for (const ch of s) {
    const b = enc.encode(ch).length
    if (n + b > max)
      break
    out += ch
    n += b
  }
  return out
}

// ---------------------------------------------------------------------------
// sorting (stable: ties keep the order of their start time, so rows do not jump every second)
// ---------------------------------------------------------------------------

export type SortOrder = 'ascend' | 'descend'

function sortValue(r: ConnRow, key: ConnSortKey): number | null {
  switch (key) {
    case 'downRate':
      return r.downRate
    case 'upRate':
      return r.upRate
    case 'down':
      return r.down
    case 'up':
      return r.up
    case 'duration':
      return r.durationSec
    case 'start': {
      const t = Date.parse(r.start)
      return Number.isNaN(t) ? null : t
    }
  }
}

function startOf(r: ConnRow): number {
  const t = Date.parse(r.start)
  return Number.isNaN(t) ? 0 : t
}

/**
 * Compare two rows for `key` in `order`: values without data (a rate of null) always last; equal
 * values by start time (older first), then by id — the same order on every poll.
 */
export function compareConns(a: ConnRow, b: ConnRow, key: ConnSortKey, order: SortOrder): number {
  const x = sortValue(a, key)
  const y = sortValue(b, key)
  if (x !== y) {
    if (x === null)
      return 1
    if (y === null)
      return -1
    return order === 'ascend' ? x - y : y - x
  }
  return startOf(a) - startOf(b) || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0)
}

export function sortConns(rows: readonly ConnRow[], key: ConnSortKey, order: SortOrder): ConnRow[] {
  return [...rows].sort((a, b) => compareConns(a, b, key, order))
}

export const SORT_OPTIONS: readonly { value: ConnSortKey, label: string }[] = [
  { value: 'downRate', label: '下载速度' },
  { value: 'upRate', label: '上传速度' },
  { value: 'down', label: '已下载' },
  { value: 'up', label: '已上传' },
  { value: 'duration', label: '连接时长' },
  { value: 'start', label: '最新' },
]

// ---------------------------------------------------------------------------
// summary
// ---------------------------------------------------------------------------

export interface TopDevice {
  key: string
  name: string
  id: number | null
  downRate: number
  upRate: number
  count: number
}

/** the device moving the most bytes right now (down + up rate); null when nobody is */
export function topDevice(rows: readonly ConnRow[]): TopDevice | null {
  const m = new Map<string, TopDevice>()
  for (const r of rows) {
    const k = deviceKey(r.device) === NO_DEVICE ? `ip:${r.sourceIp}` : deviceKey(r.device)
    let d = m.get(k)
    if (!d) {
      const v = deviceView(r)
      d = { key: k, name: v.name, id: v.id, downRate: 0, upRate: 0, count: 0 }
      m.set(k, d)
    }
    d.downRate += Math.max(0, r.downRate ?? 0)
    d.upRate += Math.max(0, r.upRate ?? 0)
    d.count++
  }
  let best: TopDevice | null = null
  for (const d of m.values()) {
    if (d.downRate + d.upRate > 0 && (!best || d.downRate + d.upRate > best.downRate + best.upRate))
      best = d
  }
  return best
}

/** the server's top device (over every live connection) for the summary tile */
export function topView(t: ConnTop | null | undefined): TopDevice | null {
  if (!t || t.downRate + t.upRate <= 0)
    return null
  const v = deviceView({ device: t.device, sourceIp: t.sourceIp })
  return { key: t.device ? String(t.device.id) : `ip:${t.sourceIp}`, name: v.name, id: v.id, downRate: t.downRate, upRate: t.upRate, count: t.count }
}

/** 「TCP 12 · UDP 3」 from counts */
export function networkText(tcp: number, udp: number): string {
  return `TCP ${tcp} · UDP ${udp}`
}

/** 「TCP 12 · UDP 3」 */
export function networkSummary(rows: readonly Pick<ConnRow, 'network'>[]): string {
  let tcp = 0
  let udp = 0
  for (const r of rows) {
    if (r.network === 'udp')
      udp++
    else if (r.network === 'tcp')
      tcp++
  }
  return `TCP ${tcp} · UDP ${udp}`
}

// ---------------------------------------------------------------------------
// the incremental lists (已结束 / 请求日志): newest first, cursor = seq
// ---------------------------------------------------------------------------

/**
 * Put a `?since=` answer (newest first) on top of the list: on `reset` (the server restarted) the
 * answer replaces the list; rows the list already has are skipped; at most `cap` rows are kept.
 * Nothing new → the same array (no re-render).
 */
export function mergeNewestFirst<T extends { seq?: number }>(prev: readonly T[], incoming: readonly T[], reset: boolean, cap: number): T[] {
  if (reset)
    return incoming.slice(0, cap)
  const top = prev[0]?.seq ?? 0
  const fresh = incoming.filter(r => (r.seq ?? 0) > top)
  if (!fresh.length)
    return prev as T[]
  return [...fresh, ...prev].slice(0, cap)
}

/** drop 已结束 rows that ended more than `maxAgeMs` ago (the server forgets them too); same array when none */
export function pruneClosed<T extends { end?: string }>(rows: readonly T[], nowMs: number, maxAgeMs = CLOSED_MAX_AGE_MS): T[] {
  const cut = nowMs - maxAgeMs
  const kept = rows.filter((r) => {
    const t = r.end ? Date.parse(r.end) : Number.NaN
    return Number.isNaN(t) || t >= cut
  })
  return kept.length === rows.length ? rows as T[] : kept
}

/** at most 500 ids per 断开筛选出的全部 (the server's limit) */
export const CLOSE_MANY_MAX = 500

// ---------------------------------------------------------------------------
// 长期保存: the saved days of 已结束 / 请求日志 (files in the data dir)
// ---------------------------------------------------------------------------

export const HISTORY_DAYS = { min: 1, max: 30, def: 7 } as const
export const HISTORY_MB = { min: 64, max: 4096, def: 512, step: 64 } as const
/** the day select's value of today's live view (the URL leaves it out) */
export const LIVE_DAY = 'live'

const DAY_MS = 86_400_000
const WEEKDAYS = ['周日', '周一', '周二', '周三', '周四', '周五', '周六']

/** a real YYYY-MM-DD → its UTC midnight in ms; anything else → null */
function dayMs(date: string | null | undefined): number | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(date ?? '')
  if (!m)
    return null
  const t = Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]))
  return new Date(t).toISOString().slice(0, 10) === date ? t : null
}

/** true for a real YYYY-MM-DD (the day select's value of a saved day) */
export function isDate(s: unknown): s is string {
  return typeof s === 'string' && dayMs(s) !== null
}

/** YYYY-MM-DD plus `n` days */
export function addDays(date: string, n: number): string {
  const t = dayMs(date)
  return t === null ? date : new Date(t + n * DAY_MS).toISOString().slice(0, 10)
}

/** 「12月4日」 (with the year when it is not `today`'s) */
export function mdText(date: string, today?: string): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(date)
  if (!m)
    return date
  const year = today && today.slice(0, 4) !== m[1] ? `${m[1]}年` : ''
  return `${year}${Number(m[2])}月${Number(m[3])}日`
}

/** 「今天」, 「昨天」, 「12月4日 周五」 (date and today are the server's YYYY-MM-DD) */
export function dayLabel(date: string, today: string): string {
  const t = dayMs(date)
  const n = dayMs(today)
  if (t === null)
    return date
  if (t === n)
    return '今天'
  if (n !== null && n - t === DAY_MS)
    return '昨天'
  return `${mdText(date, today)} ${WEEKDAYS[new Date(t).getUTCDay()]}`
}

export interface DayOption {
  value: string
  label: string
}

/**
 * The 日期 select of 已结束 / 请求日志: 今天（实时） first, 今天（已保存的全部 · 3.2 MB） when today
 * has saved bytes of this kind, then each earlier day with saved bytes of this kind (newest first).
 */
export function dayOptions(h: ConnHistory | null, kind: 'closed' | 'log'): DayOption[] {
  const out: DayOption[] = [{ value: LIVE_DAY, label: '今天（实时）' }]
  for (const d of h?.days ?? []) {
    const bytes = kind === 'closed' ? d.closedBytes : d.requestsBytes
    if (!(bytes > 0))
      continue
    const size = shortBytes(bytes)
    const name = dayLabel(d.date, h!.today)
    if (d.today || d.date === h!.today)
      out.push({ value: d.date, label: `今天（已保存的全部 · ${size}）` })
    else out.push({ value: d.date, label: name === '昨天' ? `昨天（${mdText(d.date, h!.today)}）· ${size}` : `${name} · ${size}` })
  }
  return out
}

/** the server query of one page of a saved day: the filters as in liveQuery, the result on 请求日志 */
export function dayQuery(f: ConnFilter, date: string, cursor: string, kind: 'closed' | 'log', limit?: number): ConnDayQuery & { result?: RequestLogResult } {
  const out: ConnDayQuery & { result?: RequestLogResult } = { date, ...liveQuery(kind === 'log' ? { ...f, network: undefined } : f) }
  if (kind === 'log' && LOG_RESULTS.some(x => x.value === f.result))
    out.result = f.result as RequestLogResult
  if (cursor)
    out.cursor = cursor
  if (limit)
    out.limit = limit
  return out
}

function sortDayFacets(f: ConnDayFacets): ConnDayFacets {
  const byLabel = (a: ConnDayFacet, b: ConnDayFacet) => a.label.localeCompare(b.label, 'zh-CN') || (a.value < b.value ? -1 : a.value > b.value ? 1 : 0)
  return {
    devices: [...f.devices].sort((a, b) => (a.value === NO_DEVICE ? 1 : 0) - (b.value === NO_DEVICE ? 1 : 0) || byLabel(a, b)),
    routes: [...f.routes].sort((a, b) => routeRank(a.kind ?? 'other') - routeRank(b.kind ?? 'other') || byLabel(a, b)),
  }
}

/** the filter choices seen so far in a saved day (each page adds the ones it read; the first label wins) */
export function mergeDayFacets(prev: ConnDayFacets | null, next: ConnDayFacets | null | undefined): ConnDayFacets {
  const union = (a: readonly ConnDayFacet[], b: readonly ConnDayFacet[] | undefined) => {
    const m = new Map(a.map(x => [x.value, x]))
    for (const x of b ?? []) {
      if (!m.has(x.value))
        m.set(x.value, x)
    }
    return [...m.values()]
  }
  return sortDayFacets({ devices: union(prev?.devices ?? [], next?.devices), routes: union(prev?.routes ?? [], next?.routes) })
}

/** a saved day's filter options (no counts); a picked value missing from them stays */
export function dayFacetOptions(facets: readonly ConnDayFacet[], keep?: { value: string, label: string }): DayOption[] {
  const o = facets.map(f => ({ value: f.value, label: f.label || f.value }))
  if (keep && keep.value !== 'all' && !o.some(x => x.value === keep.value))
    o.push({ value: keep.value, label: keep.label || keep.value })
  return o
}

/** a page of a saved day below the rows already shown; rows already there (same seq) are skipped */
export function appendDayRows<T extends { seq?: number }>(prev: readonly T[], next: readonly T[]): T[] {
  const seen = new Set(prev.map(r => r.seq))
  const fresh = next.filter((r) => {
    if (seen.has(r.seq))
      return false
    seen.add(r.seq)
    return true
  })
  return fresh.length ? [...prev, ...fresh] : prev as T[]
}

/** 「已用 46 MB / 最多 512 MB」 */
export function usageText(h: ConnHistory): string {
  return `已用 ${shortBytes(h.usage.bytes)} / 最多 ${h.maxMB} MB`
}

/** 「保存了 5 天，最早 12月2日」 | 「还没有保存的记录」 */
export function keptText(h: ConnHistory): string {
  if (!h.usage.days || !h.usage.oldest)
    return '还没有保存的记录'
  return `保存了 ${h.usage.days} 天，最早 ${mdText(h.usage.oldest, h.today)}`
}

/** 「硬盘剩余 20.3 GB（共 28.9 GB）」 | 「读不到硬盘剩余空间」 */
export function diskText(h: ConnHistory): string {
  return h.disk.known ? `硬盘剩余 ${shortBytes(h.disk.freeBytes)}（共 ${shortBytes(h.disk.totalBytes)}）` : '读不到硬盘剩余空间'
}

export type HistoryTone = 'ok' | 'off' | 'warn' | 'bad'

/** the 记录设置 status line and the page's banner while saving is paused */
export function historyState(h: ConnHistory | null): { tone: HistoryTone, title: string, detail: string } {
  if (!h)
    return { tone: 'off', title: '正在读取…', detail: '' }
  switch (h.state) {
    case 'writing':
      return { tone: 'ok', title: '正在保存到硬盘', detail: `保留 ${h.keepDays} 天，最多 ${h.maxMB} MB` }
    case 'off':
      return { tone: 'off', title: '长期保存已关闭', detail: h.usage.files > 0 ? '已保存的记录会留到过期或超出上限，可以清空' : '没有保存的记录' }
    case 'paused': {
      if (h.pausedReason === 'write_error')
        return { tone: 'bad', title: '写入硬盘出错，已暂停保存', detail: `${h.error || '写不进记录文件'}。稍后会自动重试；页面上的实时记录不受影响。` }
      const free = h.disk.known ? shortBytes(h.disk.freeBytes) : '很少的空间'
      const gib = 1073741824
      const min = h.disk.minFreeBytes > 0 && h.disk.minFreeBytes % gib === 0 ? `${h.disk.minFreeBytes / gib} GB` : shortBytes(h.disk.minFreeBytes)
      return { tone: 'warn', title: '硬盘空间不够，已暂停保存', detail: `硬盘只剩 ${free}（少于 ${min} 或不到 ${h.disk.minFreePct}% 时暂停），空出空间后会自动继续。页面上的实时记录不受影响。` }
    }
    case 'starting':
      return { tone: 'warn', title: '还没开始保存', detail: '正在读取记录设置或检查已保存的文件，好了就会开始保存。一直是这样时，在下面重新保存一次设置。' }
    default:
      return { tone: 'off', title: '不能长期保存', detail: '这台 Switchyard 没有数据目录（测试或内存模式）' }
  }
}

/** rows that did not reach the disk since this start (the counters reset on restart) */
export function lossText(h: ConnHistory | null): string[] {
  const out: string[] = []
  if (h && h.dropped > 0)
    out.push(`有 ${h.dropped} 条记录因为来不及写入硬盘而跳过（从这次启动算起）`)
  if (h && h.notSaved > 0)
    out.push(`暂停期间有 ${h.notSaved} 条记录没有保存（从这次启动算起）`)
  return out
}

const intIn = (v: unknown, min: number, max: number) => typeof v === 'number' && Number.isInteger(v) && v >= min && v <= max

/** the PUT's own messages, checked before saving */
export function historyProblems(days: number | null | undefined, mb: number | null | undefined): string[] {
  const out: string[] = []
  if (!intIn(days, HISTORY_DAYS.min, HISTORY_DAYS.max))
    out.push(`保留天数要在 ${HISTORY_DAYS.min}-${HISTORY_DAYS.max} 天之间`)
  if (!intIn(mb, HISTORY_MB.min, HISTORY_MB.max))
    out.push(`最多占用要在 ${HISTORY_MB.min}-${HISTORY_MB.max} MB 之间`)
  return out
}

/** lowering the limits deletes at once: say what goes ('' when nothing would) */
export function shrinkWarning(h: ConnHistory, days: number | null | undefined, mb: number | null | undefined): string {
  const out: string[] = []
  if (typeof days === 'number' && days >= 1 && days < h.keepDays) {
    const firstKept = addDays(h.today, -(days - 1))
    const gone = h.days.filter(d => d.date < firstKept).map(d => d.date).sort()
    if (gone.length)
      out.push(`保存后会马上删掉 ${mdText(gone[gone.length - 1]!, h.today)} 和更早的记录`)
  }
  if (typeof mb === 'number' && mb > 0 && mb < h.maxMB && h.usage.bytes > mb * 1048576)
    out.push(`保存后会删掉最早的记录，直到不超过 ${mb} MB`)
  return out.join('；')
}

/** the line under a saved day's list: why it stopped, what was skipped, or that it is done */
export function dayPageNote(p: { stopped: string, scannedBytes: number, damaged: boolean, gone: boolean, nextCursor: string }): string {
  const out: string[] = []
  if (p.gone)
    out.push('翻看时有一部分记录被删除了（过期或超出上限），接着显示的是更早的记录')
  if (p.damaged)
    out.push('有一段记录文件损坏，已跳过')
  if (p.stopped)
    out.push(`停在这里：这一天的记录很多，这次查了 ${shortBytes(p.scannedBytes)} 还没找完，点「继续查找」接着往前找`)
  else if (!p.nextCursor)
    out.push('没有更早的记录了')
  return out.join('；')
}

/**
 * a saved row's time of day 「18:00:41」 (the date is the chosen day; the tooltip has it all). With
 * offsetMin (the server's UTC offset that day) it is the server's clock, the one that cut the day,
 * so every row of a saved day shows a time of that day; else the browser's.
 */
export function clockText(iso: string | null | undefined, offsetMin?: number | null): string {
  if (!iso)
    return ''
  const t = new Date(iso).getTime()
  if (Number.isNaN(t))
    return ''
  const p = (x: number) => String(x).padStart(2, '0')
  if (typeof offsetMin === 'number' && Number.isFinite(offsetMin)) {
    const d = new Date(t + offsetMin * 60000)
    return `${p(d.getUTCHours())}:${p(d.getUTCMinutes())}:${p(d.getUTCSeconds())}`
  }
  const d = new Date(t)
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}

/** a saved day lists at most this many rows (thousands of rows make the page slow) */
export const DAY_MAX_ROWS = 5000
