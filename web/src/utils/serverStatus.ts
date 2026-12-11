// 服务器实时状态 (the probe block on a 服务器 card): formatting and the card's view model.
import type { ServerLiveStatus, ServerReportState, ServerStatusSource } from '../api/types.ts'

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
  /** status is hidden for a disabled server */
  | { kind: 'none', text: string }
  /** no report yet */
  | { kind: 'waiting', error: string }
  | {
    kind: 'data'
    online: boolean
    /** reconnecting to the panel while showing a cached report */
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

/** Availability of a manual SSH login check. */
export function canCheckServerSSH(s: { enabled: boolean, hasCredentials: boolean, hostKeyFingerprint: string, activeJobId?: string | null }): boolean {
  return s.enabled && s.hasCredentials && !!s.hostKeyFingerprint && !s.activeJobId
}

/** shown while the polls fail (the answer we have is too old to trust) */
export const LIVE_STALE_ERROR = '无法获取实时状态（面板没有响应）'

/**
 * The card's probe block from this server's entry (undefined = absent from the map).
 * An enabled server without a report shows 「离线」.
 * age: ms since the answer arrived; over LIVE_STALE_MS it is not trusted (offline, no speeds).
 */
export function probeState(st: ServerLiveStatus | undefined, server: { enabled: boolean }, age = 0): ProbeState {
  if (!server.enabled)
    return { kind: 'none', text: '服务器已停用，不显示实时状态' }
  if (!st || st.source === 'ssh')
    return { kind: 'waiting', error: '' }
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

export type ProbeBadge = 'online' | 'offline' | 'connecting' | null

/** the chip next to the server name: none without live data, 连接中 while connecting (not 离线) */
export function probeBadge(p: ProbeState): ProbeBadge {
  if (p.kind === 'none')
    return null
  if (p.kind === 'waiting')
    return 'offline'
  if (p.online)
    return 'online'
  return p.connecting ? 'connecting' : 'offline'
}

// ---- 状态来源 ----

/** seconds-precise 「3 秒前」 under a minute (a report comes every 3 s), then 「5 分钟前」 / 「2 小时前」 / 「3 天前」; '' = no time */
export function agoText(iso: string | null | undefined, now: number): string {
  if (!iso)
    return ''
  const t = new Date(iso).getTime()
  if (Number.isNaN(t))
    return ''
  // the browser's clock may be a little ahead of or behind the panel's: never 「-2 秒前」
  const sec = Math.max(0, Math.floor((now - t) / 1000))
  if (sec < 1)
    return '刚刚'
  if (sec < 60)
    return `${sec} 秒前`
  const min = Math.floor(sec / 60)
  if (min < 60)
    return `${min} 分钟前`
  const h = Math.floor(min / 60)
  return h < 24 ? `${h} 小时前` : `${Math.floor(h / 24)} 天前`
}

/** Guidance for enabling or restoring status reports. */
export const REPORT_NONE_TEXT = '重新部署一次即可启用服务器主动上报'
export const REPORT_WAITING_TITLE = '最近没有收到服务器的状态上报'
/** v0.33 report 'off': a redeploy alone would not turn it on (the backend's reportWhy says more) */
export const REPORT_OFF_TITLE = '先填好订阅地址，才能改成服务器主动上报'
export const REPORT_OFF_TEXT = '服务器上的上报程序要经「系统设置」里的订阅公网地址（https）把状态发给面板。填好以后重新部署一次即可启用状态上报。'
export const REPORT_WAITING_TEXT = '服务器上的上报程序要经「设置」里的订阅公网地址（https）把状态发给面板，请检查订阅公网地址填得对不对、在外面能不能打开；前面有反向代理时，它要把 /sub/ 开头的地址转给订阅端口。上报程序会自己重试；改过订阅公网地址的话，要重新部署一次。'

export interface StatusSourceHint {
  source: ServerStatusSource
  /** the card and the detail page: 「服务器上报 · 3 秒前」 */
  text: string
  /** the table's narrow column: 「上报 · 3 秒前」 */
  short: string
  /** what it means (the tooltip) */
  title: string
}

/**
 * Where a server's 实时状态 comes from (v0.33), or null while there is none to say (no entry, no
 * data yet, an older backend). Plain words, never 「agent」: the program on the server is the
 * 上报程序.
 */
export function statusSourceHint(st: ServerLiveStatus | undefined, now: number): StatusSourceHint | null {
  if (st?.source !== 'agent' || !st.at)
    return null
  const ago = agoText(st.at, now)
  const ver = st.agent ? `（版本 ${st.agent}）` : ''
  return {
    source: 'agent',
    text: ago ? `服务器上报 · ${ago}` : '服务器上报',
    short: ago ? `上报 · ${ago}` : '上报',
    title: `这台服务器上的上报程序${ver}主动把 CPU、内存、硬盘、流量这些数字发给面板。有人打开页面时每 3 秒一次，没人看时 30 秒一次。`,
  }
}

export interface ReportTip {
  key: 'report-none' | 'report-waiting' | 'report-off'
  level: 'info' | 'warning'
  title: string
  text: string
}

/**
 * The 状态上报 message of one server (v0.33): `waiting` = deployed with reporting but nothing
 * arrives (a warning: the address or the reverse proxy needs a look); `none` on a deployed,
 * enabled server = a redeploy turns it on (info); `off` on one = the subscription address must be
 * set (https) first, a redeploy alone would not help (info; `why` = the backend's reportWhy).
 * Older backends (no `report`): none.
 */
export function reportTip(report: ServerReportState | undefined, server: { enabled: boolean, deployedAt?: string | null }, why?: string): ReportTip | null {
  if (report === 'waiting')
    return { key: 'report-waiting', level: 'warning', title: REPORT_WAITING_TITLE, text: REPORT_WAITING_TEXT }
  if (!server.enabled || !server.deployedAt)
    return null
  if (report === 'none')
    return { key: 'report-none', level: 'info', title: '可以改成服务器主动上报', text: REPORT_NONE_TEXT }
  if (report === 'off') {
    const w = (why ?? '').trim()
    return { key: 'report-off', level: 'info', title: REPORT_OFF_TITLE, text: w ? `${w}。${REPORT_OFF_TEXT}` : REPORT_OFF_TEXT }
  }
  return null
}
