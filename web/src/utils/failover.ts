// v0.16 备用节点 (ordered failover): pure helpers shared by the editors, the status tags and
// the route helpers. No Vue / API imports (tests/failover.test.ts).

import type { FailoverGroupStatus, OutboundRef } from '../api/types.ts'
import { formatTime } from './format.ts'

/** at most this many 备用节点 per exit (same as the server's model.MaxBackups) */
export const MAX_BACKUPS = 8

/** the one-line explanation shown with the 备用节点 editor */
export const BACKUPS_HINT = '主节点不可用时按顺序切换，恢复后自动切回；不添加则只走主节点'

const EXIT_RE = /^(?:node|relay):[1-9]\d*$/

/** node:<id> or relay:<id>: the only refs that can have (or be) 备用节点 */
export function isExitRef(ref: string | null | undefined): ref is `node:${number}` | `relay:${number}` {
  return !!ref && EXIT_RE.test(ref)
}

/** GET /api/failover group key for an exit: "[primary, ...backups].join(',')"; "" without backups */
export function failoverKey(primary: OutboundRef | null | undefined, backups: readonly OutboundRef[] | null | undefined, fastest = false): string {
  if (!primary || !backups?.length)
    return ''
  return (fastest ? 'fast:' : '') + [primary, ...backups].join(',')
}

/**
 * The server's silent sanitize: only node/relay entries, never the primary, no duplicates,
 * at most MAX_BACKUPS; [] when the primary itself is not a node/relay. Order is kept.
 */
export function sanitizeBackups(primary: OutboundRef | null | undefined, backups: readonly (OutboundRef | string)[] | null | undefined): OutboundRef[] {
  if (!isExitRef(primary) || !backups?.length)
    return []
  const seen = new Set<string>([primary])
  const out: OutboundRef[] = []
  for (const raw of backups) {
    const b = typeof raw === 'string' ? raw.trim() : raw
    if (!isExitRef(b) || seen.has(b))
      continue
    seen.add(b)
    out.push(b as OutboundRef)
    if (out.length >= MAX_BACKUPS)
      break
  }
  return out
}

/** same list, same order */
export function sameBackups(a: readonly OutboundRef[] | null | undefined, b: readonly OutboundRef[] | null | undefined): boolean {
  const x = a ?? []
  const y = b ?? []
  return x.length === y.length && x.every((v, i) => v === y[i])
}

/** the rule with `backups` set, or with the key removed when empty (keeps old rule JSON unchanged) */
export function withBackups<T extends { backups?: OutboundRef[] }>(rule: T, backups: readonly OutboundRef[] | null | undefined): T {
  const { backups: _, ...rest } = rule
  return (backups?.length ? { ...rest, backups: [...backups] } : rest) as T
}

/** "主节点" / "备用1" / "备用2" … */
export function memberName(index: number): string {
  return index <= 0 ? '主节点' : `备用${index}`
}

/** "+2 备用" (compact list hint); "" without backups */
export function backupsBadge(backups: readonly OutboundRef[] | null | undefined): string {
  return backups?.length ? `+${backups.length} 备用` : ''
}

/** "主：A → 备用1：B → 备用2：C" */
export function backupChain(primary: OutboundRef, backups: readonly OutboundRef[] | null | undefined, labelOf: (ref: OutboundRef) => string): string {
  return [primary, ...(backups ?? [])].map((r, i) => `${i === 0 ? '主' : memberName(i)}：${labelOf(r)}`).join(' → ')
}

/** "当前使用：备用1 · 香港02" / "全部不可用（仍走主节点）" / "" (on the primary, or unknown) */
export function activeLabel(status: Pick<FailoverGroupStatus, 'active' | 'activeIndex' | 'allDown'> | null | undefined, labelOf: (ref: OutboundRef) => string): string {
  if (!status)
    return ''
  if (status.allDown)
    return '全部不可用（仍走主节点）'
  if (!status.active || status.activeIndex <= 0)
    return ''
  return `当前使用：${memberName(status.activeIndex)} · ${labelOf(status.active)}`
}

export interface FailoverBadge {
  text: string
  tone: 'warn' | 'bad'
  title: string
}

/** the tag shown next to an exit that has failed over (orange) or whose members are all down (red) */
export function failoverBadge(status: FailoverGroupStatus | null | undefined, labelOf: (ref: OutboundRef) => string): FailoverBadge | null {
  if (status?.fastest) {
    return status.allDown
      ? { text: '全部不可用', tone: 'bad', title: '这些节点都连不上，流量会失败（不会改走直连），有一个恢复就自动切过去' }
      : null
  }
  const text = activeLabel(status, labelOf)
  if (!status || !text)
    return null
  if (status.allDown)
    return { text, tone: 'bad', title: '主节点和备用节点都连不上，流量仍走主节点（不会改走直连），有一个恢复就自动切过去' }
  const since = status.since ? `从 ${formatTime(status.since)} 起` : ''
  return { text, tone: 'warn', title: `主节点暂时不可用，${since}改走${memberName(status.activeIndex)}；主节点恢复后会自动切回` }
}

/** move entry i by delta (-1 up, +1 down); the same list when it cannot move */
export function moveBackup(list: readonly OutboundRef[], i: number, delta: number): OutboundRef[] {
  const j = i + delta
  if (i < 0 || i >= list.length || j < 0 || j >= list.length)
    return [...list]
  const out = [...list]
  ;[out[i], out[j]] = [out[j]!, out[i]!]
  return out
}

/** refs entry i of the editor must not offer: the primary and the other picked entries */
export function backupExclude(primary: OutboundRef | null | undefined, list: readonly (OutboundRef | undefined)[], i: number): OutboundRef[] {
  const out: OutboundRef[] = primary ? [primary] : []
  list.forEach((r, k) => {
    if (k !== i && r)
      out.push(r)
  })
  return out
}
