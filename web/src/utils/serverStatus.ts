// 服务器实时状态 (the probe block on a 服务器 card): formatting and the card's view model.
import type { ServerLiveStatus } from '../api/types.ts'

const UNITS = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']

/** bytes → 「7.40 GB」 (1024-based, 2 decimals above bytes); 0, negative, non-finite → 「0 B」 */
export function probeBytes(n: number | null | undefined): string {
  if (typeof n !== 'number' || !Number.isFinite(n) || n <= 0)
    return '0 B'
  let i = 0
  let v = n
  while (v >= 1024 && i < UNITS.length - 1) {
    v /= 1024
    i++
  }
  // 1023.999 KB would print as 「1024.00 KB」: move up one unit
  if (i > 0 && Number(v.toFixed(2)) >= 1024 && i < UNITS.length - 1) {
    v /= 1024
    i++
  }
  return i === 0 ? `${Math.round(v)} B` : `${v.toFixed(2)} ${UNITS[i]}`
}

/** bytes/s → 「47.56 KB/s」 */
export function probeRate(bps: number | null | undefined): string {
  return `${probeBytes(bps)}/s`
}

/** seconds → 「6 天 2 时 2 分 51 秒」; leading zero units are left out (「3 分 5 秒」, 「0 秒」) */
export function formatUptime(sec: number | null | undefined): string {
  const s = typeof sec === 'number' && Number.isFinite(sec) && sec > 0 ? Math.floor(sec) : 0
  const parts: [number, string][] = [
    [Math.floor(s / 86400), '天'],
    [Math.floor((s % 86400) / 3600), '时'],
    [Math.floor((s % 3600) / 60), '分'],
    [s % 60, '秒'],
  ]
  const first = parts.findIndex(([v]) => v > 0)
  return parts.slice(first < 0 ? 3 : first).map(([v, u]) => `${v} ${u}`).join(' ')
}

/** used / total as a percent clamped to 0..100 (0 when total is unknown) */
export function usedPercent(used: number | null | undefined, total: number | null | undefined): number {
  if (!total || !Number.isFinite(total) || total <= 0 || !used || !Number.isFinite(used) || used <= 0)
    return 0
  return Math.min(100, (used / total) * 100)
}

export type BarLevel = 'ok' | 'warn' | 'bad'

/** bar colour: green below 70 %, amber 70–90 %, red from 90 % */
export function barLevel(pct: number): BarLevel {
  if (pct >= 90)
    return 'bad'
  if (pct >= 70)
    return 'warn'
  return 'ok'
}

/** 12.34 → 「12.3%」, below 10 one decimal, from 10 whole numbers; bad input → 「0%」 */
export function percentText(pct: number | null | undefined): string {
  if (typeof pct !== 'number' || !Number.isFinite(pct) || pct <= 0)
    return '0%'
  const v = Math.min(100, pct)
  return v < 10 ? `${(Math.round(v * 10) / 10).toFixed(1)}%` : `${Math.round(v)}%`
}

export type OsKind = 'ubuntu' | 'debian' | 'centos' | 'alpine' | 'other'

/** os_id from /etc/os-release (「ubuntu」, 「rhel」, 「rocky」 …) → icon family */
export function osKind(os: string | null | undefined): OsKind {
  const v = (os ?? '').trim().toLowerCase()
  if (v.startsWith('ubuntu'))
    return 'ubuntu'
  if (v.startsWith('debian') || v === 'raspbian')
    return 'debian'
  if (['centos', 'rhel', 'rocky', 'almalinux', 'fedora', 'ol', 'amzn'].some(x => v.startsWith(x)))
    return 'centos'
  if (v.startsWith('alpine'))
    return 'alpine'
  return 'other'
}

const OS_NAMES: Record<string, string> = {
  ubuntu: 'Ubuntu',
  debian: 'Debian',
  centos: 'CentOS',
  rhel: 'RHEL',
  rocky: 'Rocky Linux',
  almalinux: 'AlmaLinux',
  fedora: 'Fedora',
  alpine: 'Alpine',
  amzn: 'Amazon Linux',
  ol: 'Oracle Linux',
  arch: 'Arch Linux',
  opensuse: 'openSUSE',
  raspbian: 'Raspbian',
}

/** 「Ubuntu / amd64」; unknown os → 「Linux」, missing arch left out */
export function osLabel(os: string | null | undefined, arch: string | null | undefined): string {
  const id = (os ?? '').trim()
  const name = OS_NAMES[id.toLowerCase()] ?? (id ? id[0]!.toUpperCase() + id.slice(1) : 'Linux')
  return arch ? `${name} / ${arch}` : name
}

/** an answer older than this (ms) no longer says anything about now (the backend's online window) */
export const LIVE_STALE_MS = 10_000

/** uptime now: while online it ticks on from the moment the response arrived (not on a stale answer) */
export function liveUptime(st: ServerLiveStatus, fetchedAt: number, now: number): number {
  if (!st.online || now - fetchedAt > LIVE_STALE_MS)
    return st.uptime
  return st.uptime + Math.max(0, Math.floor((now - fetchedAt) / 1000))
}

export interface ProbeBar {
  pct: number
  text: string
  level: BarLevel
  /** 「(7.40 GB / 30.83 GB)」, empty for CPU */
  caption: string
}

export type ProbeState =
  /** no live data can exist (disabled, no saved credentials, host key not trusted) */
  | { kind: 'none', text: string }
  /** no sample yet; error '' = connecting */
  | { kind: 'waiting', error: string }
  | {
    kind: 'data'
    online: boolean
    /** not online, but a session is (re)starting: 「正在连接」, not 离线 */
    connecting: boolean
    error: string
    cpu: ProbeBar
    mem: ProbeBar
    disk: ProbeBar
    total: { up: string, down: string }
    rate: { up: string, down: string }
  }

function bar(pct: number, caption = ''): ProbeBar {
  // the colour follows the number shown (69.6 reads 「70%」, so amber)
  return { pct, text: percentText(pct), level: barLevel(pct < 10 ? pct : Math.round(pct)), caption }
}

/** the parts of a server record that decide whether live data can exist (same test as the backend) */
export interface ProbeEligibility {
  enabled: boolean
  hasCredentials: boolean
  hostKeyFingerprint: string
}

/** why a server has no live status; '' = it can have one */
export function probeMissingReason(s: ProbeEligibility): string {
  if (!s.enabled)
    return '服务器已停用，不显示实时状态'
  if (!s.hasCredentials)
    return '保存 SSH 凭据后显示实时状态'
  if (!s.hostKeyFingerprint)
    return '在「⋯ → 编辑登录信息」里信任主机指纹后显示实时状态'
  return ''
}

/** shown while the polls fail (the answer we have is too old to trust) */
export const LIVE_STALE_ERROR = '无法获取实时状态（面板没有响应）'

/**
 * The card's probe block from this server's entry (undefined = absent from the map).
 * An eligible server without an entry shows 「正在连接」 (first poll not back yet, or just saved).
 * age: ms since the answer arrived; over LIVE_STALE_MS it is not trusted (offline, no speeds).
 */
export function probeState(st: ServerLiveStatus | undefined, server: ProbeEligibility, age = 0): ProbeState {
  if (!st) {
    const why = probeMissingReason(server)
    return why ? { kind: 'none', text: why } : { kind: 'waiting', error: '' }
  }
  const stale = age > LIVE_STALE_MS
  const online = st.online && !stale
  const connecting = !online && !stale && !!st.connecting
  const error = stale ? LIVE_STALE_ERROR : online || connecting ? '' : (st.error ?? '')
  if (!st.at)
    return { kind: 'waiting', error }
  const memPct = usedPercent(st.memUsed, st.memTotal)
  const diskPct = usedPercent(st.diskUsed, st.diskTotal)
  return {
    kind: 'data',
    online,
    connecting,
    error,
    cpu: bar(Math.max(0, Math.min(100, st.cpu || 0))),
    mem: bar(memPct, `(${probeBytes(st.memUsed)} / ${probeBytes(st.memTotal)})`),
    disk: bar(diskPct, `(${probeBytes(st.diskUsed)} / ${probeBytes(st.diskTotal)})`),
    total: { up: probeBytes(st.txTotal), down: probeBytes(st.rxTotal) },
    rate: { up: probeRate(online ? st.txRate : 0), down: probeRate(online ? st.rxRate : 0) },
  }
}

/**
 * The page comes back after the answer went stale (tab hidden, page left): keep the last data
 * but show it as 「正在连接」 until the next answer, not as 离线 or with old speeds.
 */
export function markReconnecting(m: Map<number, ServerLiveStatus>): Map<number, ServerLiveStatus> {
  return new Map([...m].map(([id, v]) => [id, { ...v, online: false, connecting: true, error: undefined, rxRate: 0, txRate: 0 }]))
}

export type ProbeBadge = 'online' | 'offline' | 'connecting' | null

/** the chip next to the server name: none without live data, 连接中 while connecting (not 离线) */
export function probeBadge(p: ProbeState): ProbeBadge {
  if (p.kind === 'none')
    return null
  if (p.kind === 'waiting')
    return p.error ? 'offline' : 'connecting'
  if (p.online)
    return 'online'
  return p.connecting ? 'connecting' : 'offline'
}
