// v0.16 流量统计 / 流量额度: quota display math, counting-mode wording, the live rate ring buffer.
// Pure, no Vue / API imports: unit-tested with node:test (tests/traffic.test.ts).

import type { InjectionKey, Ref } from 'vue'
import type { NodeLiveStat, QuotaLevel, QuotaStatus, TrafficMode } from '../api/types.ts'
import type { Tone } from './status.ts'
import { formatBytes } from './format.ts'

export { periodLabel } from './format.ts'

export const GIB = 1024 ** 3
export const DEFAULT_WARN_PERCENTS: readonly number[] = [80, 95]
export const MAX_WARN_PERCENTS = 4
export const DEFAULT_TRAFFIC_MODE: TrafficMode = 'both'

// ---------------------------------------------------------------------------
// counting mode (计费方式)
// ---------------------------------------------------------------------------

export const TRAFFIC_MODE_OPTIONS: readonly { label: string, value: TrafficMode }[] = [
  { label: '入站+出站合计', value: 'both' },
  { label: '仅出站', value: 'out' },
  { label: '仅入站', value: 'in' },
]

export function normalizeMode(m: unknown): TrafficMode {
  return m === 'out' || m === 'in' ? m : 'both'
}

/** chip next to a quota bar: '' for both */
export function modeChip(m: TrafficMode | undefined | null): string {
  const mode = normalizeMode(m)
  return mode === 'out' ? '只计出站' : mode === 'in' ? '只计入站' : ''
}

/** 「（只计出站）」 suffix, '' for both (same wording as the server's alert messages) */
export function modeSuffix(m: TrafficMode | undefined | null): string {
  const c = modeChip(m)
  return c ? `（${c}）` : ''
}

/** bytes that count toward the quota: in = rx (into the machine), out = tx */
export function usedByMode(m: TrafficMode | undefined | null, rx: number, tx: number): number {
  const r = nonNeg(rx)
  const t = nonNeg(tx)
  const mode = normalizeMode(m)
  return mode === 'out' ? t : mode === 'in' ? r : r + t
}

// ---------------------------------------------------------------------------
// warn thresholds (提醒阈值)
// ---------------------------------------------------------------------------

export const WARN_PERCENTS_ERROR = '提醒阈值只能是 1-99 的整数，最多 4 个'

/** validate + sort thresholds the same way the server does; empty is allowed */
export function normalizeWarnPercents(list: readonly unknown[] | null | undefined): { ok: true, value: number[] } | { ok: false, error: string } {
  const src = list ?? []
  const out: number[] = []
  for (const v of src) {
    if (typeof v !== 'number' || !Number.isInteger(v) || v < 1 || v > 99)
      return { ok: false, error: WARN_PERCENTS_ERROR }
    if (out.includes(v))
      return { ok: false, error: WARN_PERCENTS_ERROR }
    out.push(v)
  }
  if (out.length > MAX_WARN_PERCENTS)
    return { ok: false, error: WARN_PERCENTS_ERROR }
  return { ok: true, value: out.sort((a, b) => a - b) }
}

/** thresholds from a server value (absent on older servers → defaults) */
export function warnPercentsOf(v: readonly number[] | null | undefined): number[] {
  if (!v)
    return [...DEFAULT_WARN_PERCENTS]
  const n = normalizeWarnPercents(v)
  return n.ok ? n.value : [...DEFAULT_WARN_PERCENTS]
}

/**
 * Level for a percentage, mirroring the server: ≥ 100 or ≥ the last threshold = crit, ≥ a lower
 * threshold = warn; a projection over the quota is a warn too.
 */
export function quotaLevelFor(pct: number, thresholds: readonly number[], projectedOver = false): QuotaLevel {
  if (!(pct > 0) && !projectedOver)
    return 'ok'
  const t = [...thresholds].sort((a, b) => a - b)
  if (pct >= 100)
    return 'crit'
  if (t.length && pct >= t[t.length - 1]!)
    return 'crit'
  if (t.some(x => pct >= x))
    return 'warn'
  return projectedOver ? 'warn' : 'ok'
}

export function levelTone(l: QuotaLevel | undefined | null): Tone {
  return l === 'crit' ? 'bad' : l === 'warn' ? 'warn' : 'ok'
}

// ---------------------------------------------------------------------------
// billing period (UTC, like the server's periodStartFor)
// ---------------------------------------------------------------------------

/** clamp a reset day to 1..28 */
export function clampResetDay(d: unknown): number {
  const n = typeof d === 'number' && Number.isFinite(d) ? Math.round(d) : 1
  return Math.min(28, Math.max(1, n))
}

/** the period containing `now` for a reset day: [start, end) in UTC */
export function periodFor(resetDay: number, now: number = Date.now()): { start: Date, end: Date } {
  const d = clampResetDay(resetDay)
  const n = new Date(now)
  let start = Date.UTC(n.getUTCFullYear(), n.getUTCMonth(), d)
  if (start > now)
    start = Date.UTC(n.getUTCFullYear(), n.getUTCMonth() - 1, d)
  const s = new Date(start)
  const end = new Date(Date.UTC(s.getUTCFullYear(), s.getUTCMonth() + 1, d))
  return { start: s, end }
}

/** whole days from now until `end` (ceil, never negative) */
export function daysUntil(end: string | Date | null | undefined, now: number = Date.now()): number {
  const e = toDate(end)
  if (!e)
    return 0
  return Math.max(0, Math.ceil((e.getTime() - now) / 86_400_000))
}

// ---------------------------------------------------------------------------
// quota display
// ---------------------------------------------------------------------------

export interface QuotaInput {
  used: number
  /** bytes; 0 = no quota */
  quota: number
  /** 0 = not known yet */
  projected?: number
  mode?: TrafficMode | null
  thresholds?: readonly number[] | null
  /** the server's verdict wins when present */
  level?: QuotaLevel | null
}

export interface QuotaView {
  has: boolean
  /** 0..100, for the bar width */
  pct: number
  /** unrounded share, may exceed 100 */
  rawPct: number
  level: QuotaLevel
  tone: Tone
  usedText: string
  quotaText: string
  /** 「已用 312 GB / 额度 1000 GB」 */
  label: string
  /** 「按目前速度本期约 920 GB」 or '' */
  projectionText: string
  projectedOver: boolean
  /** projected share 0..100 for the marker (0 = none) */
  projectedPct: number
  chip: string
}

export function quotaView(i: QuotaInput): QuotaView {
  const used = nonNeg(i.used)
  const quota = nonNeg(i.quota)
  const projected = nonNeg(i.projected ?? 0)
  const has = quota > 0
  const rawPct = has ? (used / quota) * 100 : 0
  const pct = Math.min(100, Math.max(0, Math.round(rawPct)))
  const projectedOver = has && projected > quota
  const thresholds = i.thresholds ?? DEFAULT_WARN_PERCENTS
  const level = i.level ?? (has ? quotaLevelFor(rawPct, thresholds, projectedOver) : 'ok')
  const usedText = formatBytes(used)
  const quotaText = has ? formatGb(quota) : '不限'
  return {
    has,
    pct,
    rawPct,
    level,
    tone: has ? levelTone(level) : 'ok',
    usedText,
    quotaText,
    label: has ? `已用 ${usedText} / 额度 ${quotaText}` : `已用 ${usedText}`,
    projectionText: projected > 0 ? `按目前速度本期约 ${formatBytes(projected)}` : '',
    projectedOver,
    projectedPct: has && projected > 0 ? Math.min(100, (projected / quota) * 100) : 0,
    chip: modeChip(i.mode),
  }
}

/** QuotaView from the server's QuotaStatus (host and servers share it) */
export function quotaViewOf(q: QuotaStatus | null | undefined, thresholds?: readonly number[] | null): QuotaView {
  return quotaView({
    used: q?.used ?? 0,
    quota: q?.quotaBytes ?? 0,
    projected: q?.projected ?? 0,
    mode: q?.mode,
    thresholds,
    level: q?.level ?? null,
  })
}

/** quota bytes as 「1000 GB」 (whole GB when exact, else 1024-based bytes) */
export function formatGb(bytes: number): string {
  const b = nonNeg(bytes)
  if (b > 0 && b % GIB === 0)
    return `${b / GIB} GB`
  return formatBytes(b)
}

// ---------------------------------------------------------------------------
// live rate history (client-side ring buffer keyed on polledAt)
// ---------------------------------------------------------------------------

export interface RateSample {
  at: string
  up: number
  down: number
}

/**
 * Append a sample unless it repeats the last `at` (the same poll pushed twice, or a fallback
 * fetch that returned the same snapshot). Returns a NEW array capped at `max` (oldest dropped),
 * or the same array when nothing changed.
 */
export function pushSample(buf: readonly RateSample[], s: RateSample, max = 60): readonly RateSample[] {
  if (!s.at)
    return buf
  const last = buf[buf.length - 1]
  if (last && last.at === s.at)
    return buf
  const next = buf.length >= max ? buf.slice(buf.length - max + 1) : buf.slice()
  next.push({ at: s.at, up: nonNeg(s.up), down: nonNeg(s.down) })
  return next
}

/** y-scale for a rate chart: at least 1 KB/s so idle draws a flat line */
export function rateMax(buf: readonly RateSample[]): number {
  let m = 1024
  for (const s of buf)
    m = Math.max(m, s.up, s.down)
  return m
}

/**
 * Polyline points for one series over a fixed number of slots (`slots` samples fill the width;
 * fewer samples are right-aligned so the line grows in from the right like a live chart).
 */
export function ratePoints(buf: readonly RateSample[], key: 'up' | 'down', w: number, h: number, slots = 60, max = rateMax(buf)): string {
  if (buf.length < 2)
    return ''
  const n = Math.max(slots, buf.length)
  const step = w / (n - 1)
  const offset = n - buf.length
  const pad = 1
  return buf.map((s, i) => {
    const x = r1((offset + i) * step)
    const y = r1(pad + (h - 2 * pad) * (1 - s[key] / max))
    return `${x},${y}`
  }).join(' ')
}

/** closed area path under a polyline (for the ↓ fill) */
export function areaPath(points: string, h: number): string {
  if (!points)
    return ''
  const pts = points.split(' ')
  const first = pts[0]!.split(',')[0]
  const last = pts[pts.length - 1]!.split(',')[0]
  return `M${first},${h} L${pts.join(' L')} L${last},${h} Z`
}

// ---------------------------------------------------------------------------
// node refs
// ---------------------------------------------------------------------------

/** "node:12" → { kind: 'node', id: 12 }; direct / unattributed have id 0; null for junk */
export function parseTrafficRef(ref: string): { kind: 'node' | 'relay' | 'direct' | 'unattributed', id: number } | null {
  if (ref === 'direct' || ref === 'unattributed')
    return { kind: ref, id: 0 }
  const m = /^(node|relay):(\d+)$/.exec(ref)
  if (!m)
    return null
  return { kind: m[1] as 'node' | 'relay', id: Number(m[2]) }
}

export function nodeRef(id: number): string {
  return `node:${id}`
}

/** sort key for 「按流量」: today down + up */
export function todayTotal(s: { today?: { up: number, down: number } } | null | undefined): number {
  return nonNeg(s?.today?.up ?? 0) + nonNeg(s?.today?.down ?? 0)
}

function nonNeg(n: number): number {
  return typeof n === 'number' && Number.isFinite(n) && n > 0 ? n : 0
}
function r1(n: number): number {
  return Math.round(n * 10) / 10
}
function toDate(v: string | Date | null | undefined): Date | null {
  if (!v)
    return null
  const d = v instanceof Date ? v : new Date(v)
  return Number.isNaN(d.getTime()) || d.getUTCFullYear() < 2000 ? null : d
}

/** display name of a traffic ref; deleted nodes / relays keep a readable label */
export function refLabel(ref: string, names: { node: (id: number) => string | undefined, relay: (id: number) => string | undefined }): string {
  const r = parseTrafficRef(ref)
  if (!r)
    return ref
  switch (r.kind) {
    case 'direct':
      return '直连'
    case 'unattributed':
      return '短连接 / 未归属'
    case 'node':
      return names.node(r.id) ?? `已删除的节点 #${r.id}`
    case 'relay':
      return names.relay(r.id) ?? `中转机 #${r.id}`
  }
}

export interface LiveNodeRow {
  ref: string
  upRate: number
  downRate: number
  connections: number
  today: { up: number, down: number }
}

/**
 * Top rows for the 控制台 node table: busiest right now first, then by today's bytes; refs with
 * nothing at all are dropped. `unattributed` is never ranked (shown separately).
 */
export function topLiveNodes(nodes: Record<string, { upRate: number, downRate: number, connections: number, today: { up: number, down: number } }> | null | undefined, limit = 5): LiveNodeRow[] {
  const rows: LiveNodeRow[] = []
  for (const [ref, s] of Object.entries(nodes ?? {})) {
    if (ref === 'unattributed' || !s)
      continue
    const row = { ref, upRate: nonNeg(s.upRate), downRate: nonNeg(s.downRate), connections: nonNeg(s.connections), today: { up: nonNeg(s.today?.up ?? 0), down: nonNeg(s.today?.down ?? 0) } }
    if (row.upRate + row.downRate + row.connections + row.today.up + row.today.down <= 0)
      continue
    rows.push(row)
  }
  rows.sort((a, b) => (b.downRate + b.upRate) - (a.downRate + a.upRate) || todayTotal(b) - todayTotal(a) || a.ref.localeCompare(b.ref))
  return rows.slice(0, Math.max(0, limit))
}

/** the shared 流量额度 form (servers and this host) */
export interface QuotaFormValue {
  /** 0 = 不限（不提醒） */
  quotaGb: number
  trafficMode: TrafficMode
  warnPercents: number[]
  /** 1-28 */
  resetDay: number
}

export function quotaFormOf(v: { quotaGb?: number | null, trafficQuotaGb?: number | null, trafficMode?: TrafficMode | null, warnPercents?: readonly number[] | null, resetDay?: number | null, trafficResetDay?: number | null } | null | undefined): QuotaFormValue {
  return {
    quotaGb: Math.max(0, Math.round(v?.quotaGb ?? v?.trafficQuotaGb ?? 0) || 0),
    trafficMode: normalizeMode(v?.trafficMode),
    warnPercents: warnPercentsOf(v?.warnPercents),
    resetDay: clampResetDay(v?.resetDay ?? v?.trafficResetDay ?? 1),
  }
}

/** '' when the form can be saved, else the message to show */
export function quotaFormProblem(v: QuotaFormValue): string {
  if (!Number.isInteger(v.quotaGb) || v.quotaGb < 0 || v.quotaGb > 1_000_000)
    return '每月额度要填 0 或正整数（GB）'
  if (v.resetDay < 1 || v.resetDay > 28 || !Number.isInteger(v.resetDay))
    return '重置日只能是 1-28'
  const w = normalizeWarnPercents(v.warnPercents)
  return w.ok ? '' : w.error
}

/**
 * NodesView provides the live per-node map once per push; NodeCard injects it (so the card grid
 * in between needs no new prop and the nodes array is never rebuilt for a speed change).
 */
export const NODE_LIVE_KEY: InjectionKey<Ref<Record<string, NodeLiveStat> | null>> = Symbol('sy-node-live')
