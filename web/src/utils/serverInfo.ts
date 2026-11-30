// v0.11 我的服务器 bookkeeping: expiry badges and form defaults.
// Pure: no Vue, no API calls (unit-tested in tests/serverInfo.test.ts).

import type { ServerInfo } from '../api/types.ts'

export const WARN_DAYS = 7

export function emptyServerInfo(): ServerInfo {
  return { note: '', provider: '', price: '', purchasedAt: '', expiresAt: '', renewUrl: '', autoRenew: false }
}

/** local YYYY-MM-DD of d */
export function localDate(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

/** whole days from today to the expiry date (0 = today, < 0 = expired); null when unset / invalid */
export function daysLeft(expiresAt: string | undefined, today: Date = new Date()): number | null {
  if (!expiresAt || !/^\d{4}-\d{2}-\d{2}$/.test(expiresAt))
    return null
  const [y, m, d] = expiresAt.split('-').map(Number) as [number, number, number]
  const exp = new Date(y, m - 1, d)
  if (exp.getMonth() !== m - 1)
    return null
  const t = new Date(today.getFullYear(), today.getMonth(), today.getDate())
  return Math.round((exp.getTime() - t.getTime()) / 86_400_000)
}

export interface ExpiryBadge {
  text: string
  tone: 'bad' | 'warn' | 'plain'
}

/** card chip: 已过期 / 今天到期 / N 天后到期 (≤ 30 days shown), null when nothing to say */
export function expiryBadge(info: ServerInfo | undefined, today: Date = new Date()): ExpiryBadge | null {
  const left = daysLeft(info?.expiresAt, today)
  if (left === null)
    return null
  const auto = info?.autoRenew ? ' · 自动续费' : ''
  if (left < 0)
    return { text: `已过期 ${-left} 天${auto}`, tone: 'bad' }
  if (left === 0)
    return { text: `今天到期${auto}`, tone: info?.autoRenew ? 'plain' : 'bad' }
  if (left <= WARN_DAYS)
    return { text: `${left} 天后到期${auto}`, tone: info?.autoRenew ? 'plain' : 'warn' }
  if (left <= 30)
    return { text: `${left} 天后到期${auto}`, tone: 'plain' }
  return null
}

/** true when the user filled in anything */
export function hasServerInfo(info: ServerInfo | undefined): boolean {
  return !!info && !!(info.note || info.provider || info.price || info.purchasedAt || info.expiresAt || info.renewUrl || info.autoRenew)
}
