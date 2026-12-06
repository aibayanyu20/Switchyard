// Pure helpers for the card views of the nodes / devices pages (unit-tested with node:test).

import type { BatchResponse, Device, DeviceActivity, DeviceCheck, DeviceCheckResult, Node, Rule } from '../api/types.ts'

/** Card status: drives the left stripe and the pill color. */
export type CardStatus = 'ok' | 'warn' | 'bad' | 'off'

export interface CardState {
  status: CardStatus
  pill: string
}

/** Latency chip tone: <150 green, otherwise amber; red only for timeout/failure; none = never tested. */
export type LatencyTone = 'ok' | 'warn' | 'bad' | 'none'

export function latencyTone(ms: number | null | undefined): LatencyTone {
  if (ms === null || ms === undefined)
    return 'none'
  if (ms < 0)
    return 'bad'
  if (ms < 150)
    return 'ok'
  // slow but reachable stays amber; only a timeout / failure is red
  return 'warn'
}

/** 已停用 / 未测速 / 超时 / 可用 (<300 ms) / 慢 */
export function nodeCardState(n: Pick<Node, 'enabled' | 'latencyMs'>): CardState {
  if (!n.enabled)
    return { status: 'off', pill: '已停用' }
  if (n.latencyMs === null || n.latencyMs === undefined)
    return { status: 'off', pill: '未测速' }
  if (n.latencyMs < 0)
    return { status: 'bad', pill: '超时' }
  if (n.latencyMs < 300)
    return { status: 'ok', pill: '可用' }
  return { status: 'warn', pill: '慢' }
}

export type NodeFilter = 'all' | 'ok' | 'timeout' | 'disabled'

export function matchNodeFilter(n: Pick<Node, 'enabled' | 'latencyMs'>, f: NodeFilter): boolean {
  switch (f) {
    case 'ok':
      return n.enabled && n.latencyMs !== null && n.latencyMs >= 0
    case 'timeout':
      return n.enabled && n.latencyMs !== null && n.latencyMs < 0
    case 'disabled':
      return !n.enabled
    default:
      return true
  }
}

/** r17 how many nodes each status filter shows (counted on the list the other filters left) */
export function nodeFilterCounts(nodes: readonly Pick<Node, 'enabled' | 'latencyMs'>[]): Record<NodeFilter, number> {
  const c: Record<NodeFilter, number> = { all: nodes.length, ok: 0, timeout: 0, disabled: 0 }
  for (const n of nodes) {
    for (const f of ['ok', 'timeout', 'disabled'] as const) {
      if (matchNodeFilter(n, f))
        c[f]++
    }
  }
  return c
}

function refId(ref: string): number | null {
  const m = /^node:(\d+)$/.exec(ref)
  return m ? Number(m[1]) : null
}

/** Pseudo "user" shown for the node set as Settings.ruleSetDetour (the server refuses to delete it too). */
export const RULE_SET_DETOUR_USER = '规则集下载出口'

/**
 * node id → names of the devices that use it (as default outbound or in any rule, v0.16 also as 备用节点),
 * each device listed once, in device order; plus RULE_SET_DETOUR_USER for the node set
 * as the rule-set download detour (matches the server's 409 "in use" check).
 */
export function nodeUsage(devices: readonly Pick<Device, 'name' | 'defaultOutbound' | 'backupOutbounds' | 'rules'>[], ruleSetDetour?: string | null): Map<number, string[]> {
  const out = new Map<number, string[]>()
  for (const d of devices) {
    const ids = new Set<number>()
    // v0.16: 备用节点 are uses too (the server refuses to delete them as well)
    for (const ref of [d.defaultOutbound, ...(d.backupOutbounds ?? []), ...(d.rules ?? []).flatMap(r => [r.outbound, ...(r.backups ?? [])])]) {
      const id = refId(ref)
      if (id !== null)
        ids.add(id)
    }
    for (const id of ids) {
      const list = out.get(id) ?? []
      list.push(d.name)
      out.set(id, list)
    }
  }
  const detour = ruleSetDetour ? refId(ruleSetDetour) : null
  if (detour !== null)
    out.set(detour, [...(out.get(detour) ?? []), RULE_SET_DETOUR_USER])
  return out
}

/**
 * "刚刚" / "3 分钟前" / "2 小时前" / "5 天前" / "11/28 19:10" (older than 30 days, or a
 * different year "2025/11/28"). '' for empty or invalid input.
 */
export function relativeTime(iso: string | null | undefined, nowMs = Date.now()): string {
  if (!iso)
    return ''
  const t = new Date(iso).getTime()
  if (Number.isNaN(t) || new Date(t).getFullYear() < 2000)
    return ''
  const diff = Math.max(0, nowMs - t)
  const min = Math.floor(diff / 60_000)
  if (diff < 45_000)
    return '刚刚'
  if (min < 60)
    return `${Math.max(1, min)} 分钟前`
  const h = Math.floor(min / 60)
  if (h < 24)
    return `${h} 小时前`
  const days = Math.floor(h / 24)
  if (days < 30)
    return `${days} 天前`
  const d = new Date(t)
  const p = (x: number) => String(x).padStart(2, '0')
  const md = `${p(d.getMonth() + 1)}/${p(d.getDate())}`
  return d.getFullYear() === new Date(nowMs).getFullYear() ? `${md} ${p(d.getHours())}:${p(d.getMinutes())}` : `${d.getFullYear()}/${md}`
}

/**
 * Device card state. Stripe: disabled → off, online → ok, last check failed → bad,
 * last check ok (when activity is unknown) → ok, else off.
 * Pill: 已停用, else 在线 / 离线 when activity is available, else 已启用.
 */
export function deviceCardState(
  d: Pick<Device, 'enabled'> & { lastCheck: Pick<DeviceCheck, 'ok'> | null },
  act: Pick<DeviceActivity, 'online'> | undefined,
  activityAvailable: boolean,
): CardState {
  if (!d.enabled)
    return { status: 'off', pill: '已停用' }
  const online = activityAvailable && !!act?.online
  let status: CardStatus = 'off'
  if (online)
    status = 'ok'
  else if (d.lastCheck && !d.lastCheck.ok)
    status = 'bad'
  else if (!activityAvailable && d.lastCheck?.ok)
    status = 'ok'
  const pill = activityAvailable ? (online ? '在线' : '离线') : '已启用'
  return { status, pill }
}

export type DeviceFilter = 'all' | 'online' | 'offline' | 'disabled'

export function matchDeviceFilter(d: Pick<Device, 'enabled'>, act: Pick<DeviceActivity, 'online'> | undefined, f: DeviceFilter): boolean {
  switch (f) {
    case 'online':
      return d.enabled && !!act?.online
    case 'offline':
      return d.enabled && !act?.online
    case 'disabled':
      return !d.enabled
    default:
      return true
  }
}

const MATCH_ORDER = ['geosite', 'domainSuffix', 'domain', 'domainKeyword', 'domainRegex', 'geoip', 'ipCidr', 'port', 'portRange'] as const

/** First matcher value of a rule ("geosite:openai", "openai.com", "端口 443"), '' when none. */
export function firstMatcher(r: Pick<Rule, 'match'>): string {
  for (const k of MATCH_ORDER) {
    const v = r.match[k]?.[0]
    if (v === undefined)
      continue
    if (k === 'geosite' || k === 'geoip')
      return `${k}:${v}`
    if (k === 'port' || k === 'portRange')
      return `端口 ${v}`
    return String(v)
  }
  return r.match.network ? r.match.network.toUpperCase() : '任意'
}

/** "3 条规则" / "3 条规则（1 条已停用）" */
export function ruleCountText(rules: readonly Pick<Rule, 'enabled'>[] | null | undefined): string {
  const all = rules?.length ?? 0
  const off = (rules ?? []).filter(r => !r.enabled).length
  return off ? `${all} 条规则（${off} 条已停用）` : `${all} 条规则`
}

/** "AI 服务 → 美国-01" for each enabled rule (note, else first matcher). */
export function ruleSummaries(rules: readonly Rule[] | null | undefined, label: (ref: string) => string): string[] {
  return (rules ?? [])
    .filter(r => r.enabled)
    .map(r => `${r.note.trim() || firstMatcher(r)} → ${label(r.outbound)}`)
}

/** Persisted DeviceCheck from a check response. */
export function toDeviceCheck(r: DeviceCheckResult, nowIso = new Date().toISOString()): DeviceCheck {
  return {
    ok: r.ok,
    exitIp: r.exitIp,
    location: r.location,
    colo: r.colo,
    latencyMs: r.latencyMs,
    outbound: r.outbound,
    error: r.error,
    ...(r.layer ? { layer: r.layer } : {}),
    ...(r.mode ? { mode: r.mode } : {}),
    checkedAt: r.checkedAt || nowIso,
  }
}

/** "出口 1.2.3.4 · 美国 · 412 ms" / "旁路由 · 最近有流量" / the error text */
export function checkText(c: Pick<DeviceCheck, 'ok' | 'exitIp' | 'location' | 'latencyMs' | 'error'> & { mode?: DeviceCheck['mode'] }): string {
  if (!c.ok)
    return c.error || '检测失败'
  if (c.mode === 'gateway')
    return '旁路由 · 最近有流量'
  return [`出口 ${c.exitIp || '?'}`, c.location, c.latencyMs >= 0 ? `${c.latencyMs} ms` : ''].filter(Boolean).join(' · ')
}

/** Lines "名称：原因" for the failed items of a batch response. */
export function batchFailures(res: Pick<BatchResponse, 'failed'>, nameOf: (id: number) => string | undefined): string[] {
  return (res.failed ?? []).map(f => `${nameOf(f.id) ?? `#${f.id}`}：${f.error}`)
}

/** One summary for a batch check: counts of passed / failed checks, plus lines for failed items. */
export function batchCheckSummary(
  res: Pick<BatchResponse, 'failed' | 'results'>,
  nameOf: (id: number) => string | undefined,
): { passed: number, failed: number, lines: string[] } {
  const results = res.results ?? []
  const bad = results.filter(r => !r.check.ok)
  const lines = [
    ...bad.map(r => `${nameOf(r.id) ?? `#${r.id}`}：${r.check.error || '检测失败'}`),
    ...batchFailures(res, nameOf),
  ]
  return { passed: results.length - bad.length, failed: bad.length + (res.failed?.length ?? 0), lines }
}

/** select-all checkbox state for `selected` within `visible` ids */
export function selectAllState(visible: readonly number[], selected: readonly number[]): { checked: boolean, indeterminate: boolean } {
  const sel = new Set(selected)
  const n = visible.filter(id => sel.has(id)).length
  return { checked: visible.length > 0 && n === visible.length, indeterminate: n > 0 && n < visible.length }
}

/** selected with `ids` added (on) or removed (off); keeps the existing order, no duplicates */
export function toggleIds(selected: readonly number[], ids: readonly number[], on: boolean): number[] {
  if (!on) {
    const drop = new Set(ids)
    return selected.filter(id => !drop.has(id))
  }
  const have = new Set(selected)
  const out = [...selected]
  for (const id of ids) {
    if (!have.has(id)) {
      have.add(id)
      out.push(id)
    }
  }
  return out
}

export type ChipTone = 'accent' | 'ok' | 'warn' | 'bad' | 'signal' | 'plain'

/** Chip color per protocol, so a mixed list is easy to scan. */
export function protocolTone(protocol: string): ChipTone {
  const p = protocol.toLowerCase()
  if (p === 'vless' || p === 'vmess')
    return 'accent'
  if (p === 'trojan' || p === 'anytls')
    return 'signal'
  if (p === 'shadowsocks' || p === 'ss' || p === 'shadowsocksr')
    return 'ok'
  if (p.startsWith('hysteria') || p === 'tuic' || p === 'wireguard')
    return 'warn'
  return 'plain'
}
