// v0.10 用量工作台: data shaping for the hand-written SVG stacked bar chart.
// Pure (unit-tested with node:test).

export interface ChartPointIn {
  at: string
  up: number
  down: number
}

export interface ChartSeriesIn {
  key: number | string
  name: string
  points: readonly ChartPointIn[]
}

export interface ChartSeries {
  /** string form of the key ("other" for the merged rest) */
  id: string
  name: string
  total: number
  /** palette slot 0..n */
  color: number
}

export interface ChartBucket {
  /** bucket start, ms */
  at: number
  /** bytes per series id (only visible series) */
  values: Record<string, number>
  total: number
}

export interface ChartModel {
  series: ChartSeries[]
  buckets: ChartBucket[]
  /** y axis max (a "nice" number ≥ the tallest bar) */
  max: number
  ticks: number[]
}

export const OTHER_ID = 'other'
/** series shown separately; the rest are merged into 「其他」 */
export const MAX_SERIES = 8

/** Smallest "nice" number (1 / 2 / 2.5 / 5 × 10^n, or a power of 1024 multiple for bytes) ≥ v. */
export function niceCeil(v: number): number {
  if (!Number.isFinite(v) || v <= 0)
    return 0
  const exp = Math.floor(Math.log10(v))
  const base = 10 ** exp
  for (const m of [1, 2, 2.5, 5, 10]) {
    if (m * base >= v - 1e-9 * base)
      return m * base
  }
  return 10 * base
}

/**
 * y axis: max rounded up to a nice value and `count` evenly spaced ticks (0 … max). Byte values:
 * nice in the 1024-based unit of the max (ticks read 1 GB, 2 GB … rather than 954 MB).
 */
export function yAxis(maxValue: number, count = 4): { max: number, ticks: number[] } {
  if (!(maxValue > 0))
    return { max: 0, ticks: [0] }
  const unit = 1024 ** Math.max(0, Math.floor(Math.log(maxValue) / Math.log(1024)))
  const step = niceCeil(maxValue / count / unit) * unit
  const max = step * Math.ceil(maxValue / step - 1e-9)
  const ticks: number[] = []
  for (let v = 0; v <= max + step / 2; v += step)
    ticks.push(v)
  return { max, ticks }
}

/** bucket starts from `from` (inclusive) to `to` (exclusive), `stepSec` apart; capped at 400 */
export function bucketStarts(from: string, to: string, stepSec: number): number[] {
  const a = Date.parse(from)
  const b = Date.parse(to)
  const step = stepSec * 1000
  if (Number.isNaN(a) || Number.isNaN(b) || step <= 0 || b <= a)
    return []
  const out: number[] = []
  for (let t = a; t < b && out.length < 400; t += step)
    out.push(t)
  return out
}

/**
 * Stack the series into buckets. Series beyond MAX_SERIES are merged into 「其他」; `hidden`
 * series ids are left out of the bars (and of max) but stay in the legend.
 */
export function buildChart(
  input: readonly ChartSeriesIn[],
  from: string,
  to: string,
  stepSec: number,
  hidden: ReadonlySet<string> = new Set(),
): ChartModel {
  const starts = bucketStarts(from, to, stepSec)
  const step = stepSec * 1000
  const base = starts[0] ?? 0
  const totals = input.map(s => ({ s, total: s.points.reduce((n, p) => n + (p.up || 0) + (p.down || 0), 0) }))
    .sort((x, y) => y.total - x.total)
  const shown = totals.length > MAX_SERIES ? totals.slice(0, MAX_SERIES - 1) : totals
  const rest = totals.length > MAX_SERIES ? totals.slice(MAX_SERIES - 1) : []
  const series: ChartSeries[] = shown.map((x, i) => ({ id: String(x.s.key), name: x.s.name, total: x.total, color: i }))
  if (rest.length)
    series.push({ id: OTHER_ID, name: `其他 ${rest.length} 个`, total: rest.reduce((n, x) => n + x.total, 0), color: MAX_SERIES - 1 })

  const buckets: ChartBucket[] = starts.map(at => ({ at, values: {}, total: 0 }))
  const add = (id: string, pts: readonly ChartPointIn[]) => {
    if (hidden.has(id))
      return
    for (const p of pts) {
      const t = Date.parse(p.at)
      if (Number.isNaN(t) || !buckets.length)
        continue
      const i = Math.floor((t - base) / step)
      if (i < 0 || i >= buckets.length)
        continue
      const v = (p.up || 0) + (p.down || 0)
      const b = buckets[i]!
      b.values[id] = (b.values[id] ?? 0) + v
      b.total += v
    }
  }
  for (const x of shown)
    add(String(x.s.key), x.s.points)
  for (const x of rest)
    add(OTHER_ID, x.s.points)

  const { max, ticks } = yAxis(Math.max(0, ...buckets.map(b => b.total)))
  return { series, buckets, max, ticks }
}

export interface BarRect {
  id: string
  color: number
  x: number
  y: number
  w: number
  h: number
  value: number
}

/**
 * Rectangles of one stacked bar (bottom to top, in series order). Heights are in plot units
 * (0..plotH, y grows downwards); zero values produce no rect.
 */
export function stackRects(b: ChartBucket, series: readonly ChartSeries[], max: number, x: number, w: number, plotH: number): BarRect[] {
  if (max <= 0)
    return []
  const out: BarRect[] = []
  let y = plotH
  for (const s of series) {
    const v = b.values[s.id] ?? 0
    if (v <= 0)
      continue
    const h = Math.max(1, (v / max) * plotH)
    y -= h
    out.push({ id: s.id, color: s.color, x, y, w, h, value: v })
  }
  return out
}

const p2 = (x: number) => String(x).padStart(2, '0')

/** axis label of a bucket: "14:00" (hourly within a day), "11/28" (daily or multi-day hourly) */
export function bucketLabel(at: number, stepSec: number, multiDay: boolean): string {
  const d = new Date(at)
  if (stepSec >= 86400 || multiDay)
    return `${p2(d.getMonth() + 1)}/${p2(d.getDate())}${stepSec < 86400 ? ` ${p2(d.getHours())}:00` : ''}`
  return `${p2(d.getHours())}:00`
}

/** tooltip title: "11/28 14:00–15:00" or "11/28" */
export function bucketTitle(at: number, stepSec: number): string {
  const d = new Date(at)
  const day = `${p2(d.getMonth() + 1)}/${p2(d.getDate())}`
  if (stepSec >= 86400)
    return day
  const e = new Date(at + stepSec * 1000)
  return `${day} ${p2(d.getHours())}:00–${p2(e.getHours())}:00`
}

/** indices of buckets that get an x-axis label (about `want` of them, evenly spaced) */
export function labelIndices(n: number, want = 6): number[] {
  if (n <= 0)
    return []
  if (n <= want)
    return Array.from({ length: n }, (_, i) => i)
  const every = Math.ceil(n / want)
  const out: number[] = []
  for (let i = 0; i < n; i += every)
    out.push(i)
  return out
}
