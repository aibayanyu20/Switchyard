// v0.10 订阅用户 / 规则方案 / 外部订阅 / 提醒: pure wording and conversion helpers.
// No Vue / API imports (unit-tested with node:test).

import type { Alert, ExtUserinfo, Rule, SubFormat, Subscriber, SubTarget, UsageSubscriberRow } from '../api/types.ts'
import type { Tone, ToneLabel } from './status.ts'

export const GB = 1024 ** 3

/** bytes → GB for a quota input (0 stays 0 = unlimited); rounded to 2 decimals */
export function bytesToGb(b: number | null | undefined): number {
  if (!b || b <= 0)
    return 0
  return Math.round((b / GB) * 100) / 100
}

/** GB (may be fractional) → bytes; empty / ≤ 0 = 0 (unlimited) */
export function gbToBytes(gb: number | null | undefined): number {
  if (!gb || !Number.isFinite(gb) || gb <= 0)
    return 0
  return Math.round(gb * GB)
}

// ---------------------------------------------------------------------------
// subscriber status
// ---------------------------------------------------------------------------

type StatusInput = Pick<Subscriber, 'enabled' | 'pausedReason'> & Partial<Pick<Subscriber, 'active' | 'expiresAt'>>

/** 正常 / 已暂停（流量用完 / 已到期）/ 已停用 */
export function subscriberStatus(s: StatusInput, now = Date.now()): ToneLabel {
  if (!s.enabled)
    return { tone: 'neutral', label: '已停用' }
  if (s.pausedReason === 'quota')
    return { tone: 'bad', label: '已暂停（流量用完）' }
  const expired = s.pausedReason === 'expired' || (!!s.expiresAt && Date.parse(s.expiresAt) <= now)
  if (expired)
    return { tone: 'bad', label: '已暂停（已到期）' }
  if (s.active === false)
    return { tone: 'warn', label: '已暂停' }
  return { tone: 'ok', label: '正常' }
}

/** 0..100 share of the quota used (0 when unlimited) */
export function quotaPercent(used: number, quota: number): number {
  if (!quota || quota <= 0)
    return 0
  return Math.min(100, Math.max(0, Math.round((used / quota) * 100)))
}

/** progress tone for a quota bar */
export function quotaTone(pct: number): Tone {
  if (pct >= 100)
    return 'bad'
  if (pct >= 80)
    return 'warn'
  return 'ok'
}

/** "到期：2026-12-31（还剩 32 天）" pieces: '' = never */
export function expiryText(iso: string | null | undefined, now = Date.now()): { date: string, left: string, tone: Tone } {
  if (!iso)
    return { date: '', left: '长期有效', tone: 'neutral' }
  const t = Date.parse(iso)
  if (Number.isNaN(t))
    return { date: '', left: '长期有效', tone: 'neutral' }
  const d = new Date(t)
  const p = (x: number) => String(x).padStart(2, '0')
  const date = `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
  const days = Math.ceil((t - now) / 86_400_000)
  if (t <= now)
    return { date, left: '已到期', tone: 'bad' }
  if (days <= 7)
    return { date, left: `还剩 ${days} 天`, tone: 'warn' }
  return { date, left: `还剩 ${days} 天`, tone: 'neutral' }
}

/** Short client name from a User-Agent ("Clash Verge Rev", "Shadowrocket", …); '' for none. */
export function clientName(ua: string | null | undefined): string {
  const u = (ua ?? '').trim()
  if (!u)
    return ''
  const l = u.toLowerCase()
  if (l.includes('clash-verge') || l.includes('clash verge'))
    return 'Clash Verge'
  if (l.includes('mihomo') || l.includes('clash.meta') || l.includes('clashmeta'))
    return 'Clash Meta'
  if (l.includes('stash'))
    return 'Stash'
  if (l.includes('clash'))
    return 'Clash'
  if (l.includes('shadowrocket'))
    return 'Shadowrocket'
  if (l.includes('quantumult'))
    return 'Quantumult X'
  if (l.includes('sing-box') || l.includes('sfi') || l.includes('sfa') || l.includes('sfm'))
    return 'sing-box'
  if (l.includes('v2rayn'))
    return 'v2rayN'
  if (l.includes('curl'))
    return 'curl'
  return u.length > 24 ? `${u.slice(0, 24)}…` : u
}

// ---------------------------------------------------------------------------
// subscription targets (rule profiles, external groups)
// ---------------------------------------------------------------------------

export interface NameLookup {
  server?: (id: number) => string | undefined
  ext?: (id: number) => string | undefined
  /** v0.17 自定义分组 of the profile being shown */
  group?: (id: number) => string | undefined
}

const FIXED_TARGETS: Readonly<Record<string, string>> = {
  proxy: '节点选择',
  auto: '自动选择',
  direct: '直连',
  block: '拒绝',
  drop: '丢弃',
}

/** "节点选择" / "服务器：东京VPS" / "外部订阅：某机场" / "#3（已删除）" / v0.17 "分组：AI" / "已删除的分组" */
export function subTargetLabel(t: string | null | undefined, names: NameLookup = {}): string {
  const v = t ?? ''
  if (!v)
    return '自动'
  if (FIXED_TARGETS[v])
    return FIXED_TARGETS[v]
  const m = /^(server|ext):(\d+)$/.exec(v)
  if (m) {
    const id = Number(m[2])
    const n = m[1] === 'server' ? names.server?.(id) : names.ext?.(id)
    return `${m[1] === 'server' ? '服务器' : '外部订阅'}：${n ?? `#${id}（已删除）`}`
  }
  const g = /^group:(\d+)$/.exec(v)
  if (g) {
    const n = names.group?.(Number(g[1]))
    return n ? `分组：${n}` : '已删除的分组'
  }
  return v
}

export function subTargetKind(t: string | null | undefined): 'proxy' | 'direct' | 'block' {
  if (t === 'direct')
    return 'direct'
  if (t === 'block' || t === 'drop')
    return 'block'
  return 'proxy'
}

const TARGET_RE = /^(?:proxy|auto|direct|block|drop|server:\d+|ext:\d+|group:\d+)$/
export function isSubTarget(t: string): t is SubTarget {
  return TARGET_RE.test(t)
}

export interface TargetOption { label: string, value: string }
export interface TargetOptionGroup { label: string, options: TargetOption[] }

/** select options: 内置 → v0.17 自定义分组 (「分组 · AI」, after 节点选择 / 自动选择) → 我的服务器 → 外部订阅 */
export function subTargetOptions(
  servers: readonly { id: number, name: string }[],
  exts: readonly { id: number, name: string }[],
  opts: { auto?: boolean, autoLabel?: string, groups?: readonly { id: number, name: string }[] } = {},
): TargetOptionGroup[] {
  const builtin: TargetOption[] = [
    ...(opts.auto ? [{ label: opts.autoLabel ?? '自动', value: '' }] : []),
    ...Object.entries(FIXED_TARGETS).map(([value, label]) => ({ label, value })),
  ]
  const out: TargetOptionGroup[] = []
  if (opts.groups?.length) {
    // 节点选择 / 自动选择, then the profile's groups, then 直连 / 拒绝 / 丢弃
    const cut = builtin.findIndex(o => o.value === 'auto') + 1
    out.push({ label: '内置', options: builtin.slice(0, cut) })
    out.push({ label: '自定义分组', options: opts.groups.map(g => ({ label: `分组 · ${g.name}`, value: `group:${g.id}` })) })
    out.push({ label: '直连 / 拦截', options: builtin.slice(cut) })
  }
  else {
    out.push({ label: '内置', options: builtin })
  }
  if (servers.length)
    out.push({ label: '某台服务器', options: servers.map(s => ({ label: s.name, value: `server:${s.id}` })) })
  if (exts.length)
    out.push({ label: '某个外部订阅', options: exts.map(e => ({ label: e.name, value: `ext:${e.id}` })) })
  return out
}

// ---------------------------------------------------------------------------
// v0.11 global rules inside a rule profile
// ---------------------------------------------------------------------------

/**
 * The subscription target a global rule's outbound becomes (mirrors the
 * server's globalTarget): direct / block / drop stay, a node of 我的服务器 →
 * server:N, a node of an external subscription → ext:N, anything else → proxy.
 */
export function globalRuleTarget(
  outbound: string,
  node: (id: number) => { serverId?: number | null, extSubId?: number | null } | undefined,
): SubTarget {
  if (outbound === 'direct' || outbound === 'block' || outbound === 'drop')
    return outbound
  const m = /^node:(\d+)$/.exec(outbound)
  const n = m ? node(Number(m[1])) : undefined
  if (n?.serverId)
    return `server:${n.serverId}`
  if (n?.extSubId)
    return `ext:${n.extSubId}`
  return 'proxy'
}

/** the global list split into 前置 / 后置, each rule with its 1-based number within its stage */
export function splitGlobalRules<R extends Pick<Rule, 'stage'>>(rules: readonly R[]): { pre: { rule: R, n: number }[], post: { rule: R, n: number }[] } {
  const pre: { rule: R, n: number }[] = []
  const post: { rule: R, n: number }[] = []
  for (const r of rules) {
    const list = r.stage === 'pre' ? pre : post
    list.push({ rule: r, n: list.length + 1 })
  }
  return { pre, post }
}

// ---------------------------------------------------------------------------
// client how-to
/**
 * 能用哪些服务器 in the list and the drawer: 「全部服务器」, 「N 台服务器」, v0.31 选择节点 「N 个节点」
 * (「没有节点」 when every chosen node is gone).
 */
export function subscriberScopeText(s: Pick<Subscriber, 'allServers' | 'serverCount'> & Partial<Pick<Subscriber, 'pickNodes' | 'nodeIds'>>): string {
  if (s.allServers)
    return '全部服务器'
  if (s.pickNodes) {
    const n = s.nodeIds?.length ?? 0
    return n ? `${n} 个节点` : '没有节点'
  }
  return `${s.serverCount} 台服务器`
}

// ---------------------------------------------------------------------------

export interface ClientGuide {
  key: string
  name: string
  /** URL kinds to show, in order (with a label each) */
  links: { kind: 'auto' | SubFormat, label: string }[]
  steps: string[]
  /** the client can dial a node through a relay (mirrors internal/subscribe/chain.go) */
  chain: boolean
}

/** what a client does with the nodes that go through a relay; null = there are none */
export function viaNodesHint(
  g: Pick<ClientGuide, 'key' | 'name' | 'chain'>,
  s: Pick<Subscriber, 'viaNodeCount' | 'viaPending' | 'viaNoPort' | 'viaDirect' | 'viaFwdPending' | 'viaFwdNoPort'> & Partial<Pick<Subscriber, 'viaKeepDirect' | 'viaKeepDirectFwd' | AltField>>,
): { type: 'info' | 'warning', text: string } | null {
  const count = s.viaNodeCount ?? 0
  if (!count)
    return null
  const names = (l: readonly string[]): string => `「${l.join('」「')}」`
  // v0.31 额外中转: the 「· 经 X」 nodes, after the main text; a problem of an extra relay makes the
  // hint a warning but keeps the main text (its nodes are left out, the others are fine)
  const altHint = viaAltHint(g, s)
  const alts = altHint.text
  const info = (text: string) => ({ type: altHint.problem ? 'warning' as const : 'info' as const, text })
  const warn = (text: string) => ({ type: 'warning' as const, text: text + alts })
  // 保留直连节点: an extra node to pick by hand, not a fallback
  // clients without chains list a twin only next to a node at a 转发端口 (ShadowTLS has none)
  const kept = (g.chain ? s.viaKeepDirect : (s.viaKeepDirectFwd ?? s.viaKeepDirect)) ?? 0
  const twins = kept ? `另外${kept === count ? '' : `其中 ${kept} 个`}还各有一个名字后面带「直连」的节点，直接连服务器，不需要中转的地方可以手动选它。` : ''
  if (!g.chain) {
    // no chains: the client dials a 转发端口 of the relay, which passes it on to the exit (internal/relay/subfwd.go)
    if (s.viaFwdNoPort?.length)
      return warn(`中转${names(s.viaFwdNoPort)}没有空闲端口给 ${g.name} 转发，经由它的部分节点会直接连接，可能连不上。请在它的「NAT 端口」里多填几个 1024 以上的端口（不是 NAT 机器的话，把它的「放行的端口区间」放大），再点「立即部署」，完成后更新订阅。`)
    if (s.viaFwdPending?.length)
      return warn(`中转${names(s.viaFwdPending)}还没有部署给 ${g.name} 用的转发端口，经由它的节点现在是直接连接，可能连不上。如果它没有正在部署，请到它的页面点「立即部署」，完成后再更新订阅。`)
    return info(`有 ${count} 个节点要经由中转：${g.name} 会连中转的「转发端口」，由中转转到出口服务器。${twins}${alts}`)
  }
  if (s.viaNoPort?.length)
    return warn(`中转${names(s.viaNoPort)}没有空闲端口给订阅用，经由它的节点会直接连接，可能连不上。请在它的「NAT 端口」里多填一个 1024 以上的端口（不是 NAT 机器的话，把它的「放行的端口区间」放大），再点「立即部署」，完成后更新订阅。`)
  if (s.viaPending?.length)
    return warn(`中转${names(s.viaPending)}还没有给订阅准备好，经由它的节点现在可能连不上。如果它没有正在部署，请到它的页面点「立即部署」，完成后再更新订阅。`)
  const direct = s.viaDirect?.[g.key as SubFormat] ?? 0
  if (direct)
    return warn(`有 ${count} 个节点要经由中转，其中 ${direct} 个的协议在 ${g.name} 里不能经由中转去连域名，中转也还没有它们的转发端口，会直接连接，可能连不上。请到中转的页面点「立即部署」，或给服务器加一个 VLESS Reality，或把它的地址改成 IP。`)
  return info(`有 ${count} 个节点要经由中转，这个客户端会自动先连中转。${twins}${alts}`)
}

type AltField = 'viaAltNodes' | 'viaAltPending' | 'viaAltNoPort' | 'viaAltFwdMissing' | 'viaAltFwdNoPort'

/**
 * v0.31 额外中转 in viaNodesHint: 「另有 N 个节点经过额外中转…」, then the extra relays whose 「· 经 X」 nodes
 * this client does not get yet ('' = no such nodes). Those nodes are left out, never direct: an extra relay
 * is never told about as 「会直接连接」. problem: some are missing (the hint becomes a warning).
 */
export function viaAltHint(
  g: Pick<ClientGuide, 'chain'>,
  s: Partial<Pick<Subscriber, AltField>>,
): { text: string, problem: boolean } {
  const n = s.viaAltNodes ?? 0
  if (!n)
    return { text: '', problem: false }
  const names = (l: readonly string[]): string => `「${l.join('」「')}」`
  let text = `另有 ${n} 个节点经过额外中转（名字后面带「· 经 …」），只在手动选择时使用。`
  let problem = false
  // clients with chains go through the 订阅中转 (or a 转发端口 when it cannot carry a node)
  const noPort = (g.chain ? s.viaAltNoPort : s.viaAltFwdNoPort) ?? []
  const pending = (g.chain ? s.viaAltPending : s.viaAltFwdMissing) ?? []
  const where = g.chain ? '订阅' : ' Shadowrocket、Quantumult X 和分享链接'
  if (noPort.length) {
    problem = true
    text += `经${names(noPort)}的节点暂时不在${where}里：它没有空闲端口${g.chain ? '给订阅用' : '给它们转发'}。请在它的「NAT 端口」里多填几个 1024 以上的端口（不是 NAT 机器的话，把它的「放行的端口区间」放大），再点「立即部署」，完成后更新订阅。`
  }
  if (pending.length) {
    problem = true
    text += `经${names(pending)}的节点暂时不在${where}里（等它部署完成后更新订阅；如果它没有正在部署，请到它的页面点「立即部署」）。`
  }
  return { text, problem }
}

export const CLIENT_GUIDES: readonly ClientGuide[] = [
  {
    key: 'clash',
    name: 'Clash Verge Rev / Clash Meta',
    links: [{ kind: 'auto', label: '订阅链接' }],
    steps: ['打开「订阅」，粘贴链接后点「导入」', '选中这个订阅，打开「系统代理」即可'],
    chain: true,
  },
  {
    key: 'shadowrocket',
    name: 'Shadowrocket（小火箭）',
    links: [{ kind: 'auto', label: '节点订阅' }, { kind: 'shadowrocket', label: '分流配置' }],
    steps: ['首页右上角「+」→ 类型选 Subscribe，粘贴「节点订阅」', '「配置」页右上角「+」，粘贴「分流配置」并下载，点它选「使用配置」'],
    chain: false,
  },
  {
    key: 'quanx',
    name: 'Quantumult X',
    links: [{ kind: 'quanx', label: '配置链接' }, { kind: 'quanx-nodes', label: '节点订阅（可选）' }],
    steps: [
      '右下角风车 →「配置文件」→「下载」，粘贴「配置链接」。不要加到「节点」→「引用（订阅）」里：那里只收节点，整份配置会报 response invalid',
      '回到首页打开开关',
      '只想要节点、分流用自己的配置时：风车 →「节点」→「引用（订阅）」→ 右上角「添加」，粘贴「节点订阅」',
    ],
    chain: false,
  },
  {
    key: 'singbox',
    name: 'sing-box（SFI / SFA / SFM）',
    links: [{ kind: 'singbox', label: '订阅链接' }],
    steps: ['「Profiles」→「New Profile」，类型选 Remote，粘贴链接', '回到「Dashboard」选中并启动'],
    chain: true,
  },
]

export const PREVIEW_TABS: readonly { key: SubFormat, label: string, language: 'json' | 'plaintext' }[] = [
  { key: 'clash', label: 'Clash', language: 'plaintext' },
  { key: 'shadowrocket', label: 'Shadowrocket', language: 'plaintext' },
  { key: 'quanx', label: 'Quantumult X', language: 'plaintext' },
  { key: 'singbox', label: 'sing-box', language: 'json' },
]

/** where a preview warning came from: "规则方案 #3" / "前置全局规则 #1" / "全局规则 #2" / "外部订阅「X」#5" / "" */
export function warningLayerText(layer: string, index: number, extName?: (id: number) => string | undefined): string {
  const n = index >= 0 ? ` #${index + 1}` : ''
  if (layer === 'profile')
    return `规则方案${n}`
  if (layer === 'pre')
    return `前置全局规则${n}`
  if (layer === 'global')
    return `全局规则${n}`
  const m = /^external:(\d+)$/.exec(layer)
  if (m)
    return `外部订阅「${extName?.(Number(m[1])) ?? `#${m[1]}`}」${n}`
  return ''
}

// ---------------------------------------------------------------------------
// external subscriptions
// ---------------------------------------------------------------------------

/** provider usage: used / total / expiry from subscription-userinfo */
export function userinfoSummary(u: ExtUserinfo | null | undefined): { used: number, total: number, pct: number, expire: string } | null {
  if (!u)
    return null
  const used = (u.upload || 0) + (u.download || 0)
  const total = u.total || 0
  let expire = ''
  if (u.expire > 0) {
    const d = new Date(u.expire * 1000)
    const p = (x: number) => String(x).padStart(2, '0')
    expire = `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
  }
  return { used, total, pct: quotaPercent(used, total), expire }
}

/** "每 12 小时" / "每 30 分钟" / "每 2 天" */
export function intervalText(min: number): string {
  if (min >= 1440 && min % 1440 === 0)
    return `每 ${min / 1440} 天`
  if (min >= 60 && min % 60 === 0)
    return `每 ${min / 60} 小时`
  return `每 ${min} 分钟`
}

export const INTERVAL_OPTIONS = [
  { label: '每小时', value: 60 },
  { label: '每 6 小时', value: 360 },
  { label: '每 12 小时（推荐）', value: 720 },
  { label: '每天', value: 1440 },
  { label: '每 3 天', value: 4320 },
  { label: '每周', value: 10080 },
]

// ---------------------------------------------------------------------------
// alerts
// ---------------------------------------------------------------------------

export function alertTone(level: Alert['level']): Tone {
  return level === 'crit' ? 'bad' : level === 'warn' ? 'warn' : 'info'
}

/**
 * v0.36 「标记已处理」 keeps the same reminder (same kind, same 订阅用户 / 服务器) quiet for a while:
 * the checks run every ~15 min and used to bring it straight back. It comes back sooner only when it
 * turns more severe (提醒 → 严重). The first option is the plain 「标记已处理」 button; the server caps
 * the period at 30 days (store.AlertQuietMax).
 */
export const ALERT_QUIET_OPTIONS: readonly { hours: number, label: string }[] = [
  { hours: 24, label: '24 小时内不再提醒' },
  { hours: 24 * 7, label: '7 天内不再提醒' },
  { hours: 24 * 30, label: '30 天内不再提醒' },
]
export const ALERT_QUIET_DEFAULT_HOURS = 24

/** 24 → 「24 小时」, 168 → 「7 天」 */
export function alertQuietText(hours: number): string {
  return hours >= 48 && hours % 24 === 0 ? `${hours / 24} 天` : `${hours} 小时`
}

/** the toast after 「标记已处理」 */
export function alertResolvedText(hours: number, level: Alert['level']): string {
  const base = `已标记处理，${alertQuietText(hours)}内不再提醒这一条`
  return level === 'crit' ? base : `${base}（情况变严重时仍会提醒）`
}

export const ALERT_KIND_LABEL: Readonly<Record<string, string>> = {
  quota_near: '流量快用完',
  quota_used: '流量用完',
  expire_near: '快到期',
  expired: '已到期',
  sharing: '疑似共享',
  server_quota: '服务器流量',
  host_quota: '本机流量',
  agent_stale: '用量采集中断',
  push_failed: '用户改动没送到',
  sub_relay_blocked: '订阅中转用不了',
  sub_fwd_blocked: '转发端口用不了',
  cert_expiring: '证书快过期',
  server_expiring: '服务器快到期',
  ext_failed: '外部订阅更新失败',
  ext_low: '外部订阅快用完',
  connlog_paused: '连接记录暂停保存',
}

/** what the alert is about: { kind, id } of its ref ("server:2/trojan" → server 2, "host" → this machine, "connlog" → 连接 page's 长期保存) */
export function alertRef(ref: string): { kind: 'subscriber' | 'server' | 'ext' | 'host' | 'connlog' | '', id: number } {
  if (ref === 'host')
    return { kind: 'host', id: 0 }
  if (ref === 'connlog')
    return { kind: 'connlog', id: 0 }
  const m = /^(subscriber|server|ext):(\d+)/.exec(ref)
  if (!m)
    return { kind: '', id: 0 }
  return { kind: m[1] as 'subscriber' | 'server' | 'ext', id: Number(m[2]) }
}

/** where an alert's 「查看」 goes: the host quota lives on 流量与用量 › 节点 (#host) */
export function alertLink(ref: string): { path: string, query?: Record<string, string>, hash?: string } | null {
  const r = alertRef(ref)
  switch (r.kind) {
    case 'host':
      return { path: '/usage', query: { tab: 'nodes' }, hash: '#host' }
    case 'server':
      return { path: '/usage', query: { tab: 'servers' } }
    case 'subscriber':
      return { path: '/subscriptions', query: { user: String(r.id) } }
    case 'ext':
      return { path: '/subscriptions', query: { tab: 'external', ext: String(r.id) } }
    case 'connlog':
      return { path: '/connections', query: { tab: 'closed' } }
    default:
      return null
  }
}

// ---------------------------------------------------------------------------
// tables
// ---------------------------------------------------------------------------

export type UsageSortKey = 'name' | 'periodUsed' | 'range' | 'expiresAt' | 'lastActive' | 'peakIps24h'

/** comparator for the 用户表 (nulls last, then by name) */
export function compareUsageRows(a: UsageSubscriberRow, b: UsageSubscriberRow, key: UsageSortKey): number {
  const num = (r: UsageSubscriberRow): number | null => {
    switch (key) {
      case 'periodUsed':
        return r.periodUsed
      case 'range':
        return r.rangeUp + r.rangeDown
      case 'peakIps24h':
        return r.peakIps24h
      case 'expiresAt':
        return r.expiresAt ? Date.parse(r.expiresAt) : null
      case 'lastActive':
        return r.lastActive ? Date.parse(r.lastActive) : null
      default:
        return null
    }
  }
  if (key === 'name')
    return a.name.localeCompare(b.name, 'zh-CN')
  const x = num(a)
  const y = num(b)
  if (x === null && y === null)
    return a.name.localeCompare(b.name, 'zh-CN')
  if (x === null)
    return 1
  if (y === null)
    return -1
  return x - y
}

/** "2026-12-31T23:59:59+08:00"-style end of a local date picked in the UI (YYYY-MM-DD) */
export function endOfLocalDay(date: string): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(date)
  if (!m)
    return ''
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]), 23, 59, 59)
  return d.toISOString()
}

/** local YYYY-MM-DD of an ISO time ('' for none) */
export function localDate(iso: string | null | undefined): string {
  if (!iso)
    return ''
  const t = Date.parse(iso)
  if (Number.isNaN(t))
    return ''
  const d = new Date(t)
  const p = (x: number) => String(x).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}
