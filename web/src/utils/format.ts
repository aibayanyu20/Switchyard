export type LatencyLevel = 'good' | 'fair' | 'bad' | 'timeout' | 'none'

export function latencyLevel(ms: number | null | undefined): LatencyLevel {
  if (ms === null || ms === undefined)
    return 'none'
  if (ms < 0)
    return 'timeout'
  if (ms < 100)
    return 'good'
  if (ms < 250)
    return 'fair'
  return 'bad'
}

export function latencyText(ms: number | null | undefined): string {
  if (ms === null || ms === undefined)
    return '—'
  if (ms < 0)
    return '超时'
  return `${ms} ms`
}

const dtf = new Intl.DateTimeFormat('zh-CN', {
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hour12: false,
})

export function formatTime(iso: string | null | undefined): string {
  if (!iso)
    return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime()) || d.getFullYear() < 2000)
    return '—'
  return dtf.format(d)
}

export function hostPort(host: string, port: number): string {
  return host.includes(':') && !host.startsWith('[') ? `[${host}]:${port}` : `${host}:${port}`
}

// ---------------------------------------------------------------------------
// v0.16 traffic formatters (the older ones in gateway.ts / topology.ts / speed.ts stay as they are)
// ---------------------------------------------------------------------------

const BYTE_UNITS = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']

/** bytes → 「12 KB」 / 「1.2 GB」 (1024-based); 0, negative and non-finite → 「0 B」 */
export function formatBytes(n: number | null | undefined): string {
  if (typeof n !== 'number' || !Number.isFinite(n) || n <= 0)
    return '0 B'
  let i = 0
  let v = n
  while (v >= 1024 && i < BYTE_UNITS.length - 1) {
    v /= 1024
    i++
  }
  return `${i === 0 ? Math.round(v) : v.toFixed(v < 10 ? 1 : 0)} ${BYTE_UNITS[i]}`
}

/** bytes/s → 「3.2 MB/s」 */
export function formatRate(bps: number | null | undefined): string {
  return `${formatBytes(bps)}/s`
}

/** 0.314 share or 31.4 percent → 「31%」 (values ≥ 0; `isShare` when the input is 0..1) */
export function formatPercent(v: number | null | undefined, isShare = false): string {
  if (typeof v !== 'number' || !Number.isFinite(v) || v <= 0)
    return '0%'
  const pct = isShare ? v * 100 : v
  return pct < 1 ? '<1%' : `${Math.round(pct)}%`
}

const GB_BYTES = 1024 ** 3

/** GB (may be fractional) → bytes; empty / ≤ 0 = 0 (unlimited) */
export function gbToBytes(gb: number | null | undefined): number {
  if (!gb || !Number.isFinite(gb) || gb <= 0)
    return 0
  return Math.round(gb * GB_BYTES)
}

/** bytes → GB rounded to 2 decimals (0 stays 0) */
export function bytesToGb(b: number | null | undefined): number {
  if (!b || b <= 0)
    return 0
  return Math.round((b / GB_BYTES) * 100) / 100
}

/** 「11/5–12/4」 for a billing period [start, end): the last day shown is the day before end (UTC) */
export function periodLabel(start: string | Date | null | undefined, end: string | Date | null | undefined): string {
  const s = toUtcDate(start)
  const e = toUtcDate(end)
  if (!s || !e || e.getTime() <= s.getTime())
    return ''
  const last = new Date(e.getTime() - 86_400_000)
  const f = (d: Date) => `${d.getUTCMonth() + 1}/${d.getUTCDate()}`
  return `${f(s)}–${f(last)}`
}

function toUtcDate(v: string | Date | null | undefined): Date | null {
  if (!v)
    return null
  const d = v instanceof Date ? v : new Date(v)
  return Number.isNaN(d.getTime()) || d.getUTCFullYear() < 2000 ? null : d
}
