import type { OutboundRef, Rule, RuleMatch } from '@/api/types'
import { COND_META, conditionPhrase, COND_TYPES, GEOIP_LABELS, GEOSITE_LABELS, isClassicMatch } from './ruleTree.ts'

/** The pre-v0.9 list-valued matchers edited by the classic form (v0.9 keys are handled elsewhere). */
export type ListKey = 'domain' | 'domainSuffix' | 'domainKeyword' | 'domainRegex' | 'geosite' | 'geoip' | 'ipCidr' | 'port' | 'portRange'

export interface MatcherCategory {
  key: ListKey
  label: string
  /** short chip label */
  short: string
  placeholder: string
  kind: 'dest' | 'port'
}

export const MATCHER_CATEGORIES: readonly MatcherCategory[] = [
  { key: 'domain', label: '域名', short: '域名', placeholder: 'api.openai.com', kind: 'dest' },
  { key: 'domainSuffix', label: '域名后缀', short: '后缀', placeholder: 'openai.com', kind: 'dest' },
  { key: 'domainKeyword', label: '域名关键词', short: '关键词', placeholder: 'google', kind: 'dest' },
  { key: 'domainRegex', label: '域名正则', short: '正则', placeholder: '^.+\\.example\\.com$', kind: 'dest' },
  { key: 'geosite', label: 'geosite', short: 'geosite', placeholder: 'netflix、cn、category-ads-all', kind: 'dest' },
  { key: 'geoip', label: 'geoip', short: 'geoip', placeholder: 'cn、private', kind: 'dest' },
  { key: 'ipCidr', label: 'IP 段', short: 'IP段', placeholder: '10.0.0.0/8', kind: 'dest' },
  { key: 'port', label: '端口', short: '端口', placeholder: '443', kind: 'port' },
  { key: 'portRange', label: '端口范围', short: '端口范围', placeholder: '1000:2000、:3000、4000:', kind: 'port' },
] as const

export interface MatcherChip {
  key: string
  label: string
  value: string
}

export function ruleChips(m: RuleMatch): MatcherChip[] {
  const chips: MatcherChip[] = []
  if (m.logical) {
    // 组合条件: chips of every leaf (RuleRow shows the 组合条件 tag itself)
    for (const c of m.logical.rules ?? [])
      chips.push(...ruleChips(c))
    return chips
  }
  if (!isClassicMatch({ ...m, invert: false })) {
    const rec = m as Record<string, unknown>
    for (const t of COND_TYPES) {
      const meta = COND_META[t]
      const v = rec[t]
      if (Array.isArray(v)) {
        for (const x of v)
          chips.push({ key: t, label: meta.short, value: String(x) })
      }
      else if (v === true) {
        chips.push({ key: t, label: meta.short, value: '是' })
      }
      else if (typeof v === 'string' && v) {
        chips.push({ key: t, label: meta.short, value: v.toUpperCase() })
      }
      else if (typeof v === 'number' && v) {
        chips.push({ key: t, label: meta.short, value: `IPv${v}` })
      }
    }
    return chips
  }
  for (const c of MATCHER_CATEGORIES) {
    const values = m[c.key] as Array<string | number> | undefined
    for (const v of values ?? [])
      chips.push({ key: c.key, label: c.short, value: String(v) })
  }
  if (m.network)
    chips.push({ key: 'network', label: '协议', value: m.network.toUpperCase() })
  return chips
}

/** Draft form model used by the rule editor: every list is a string[] for tag inputs. */
export type RuleDraft = Record<ListKey, string[]> & {
  network: NonNullable<RuleMatch['network']>
  outbound: Rule['outbound']
  /** v0.16 备用节点 of `outbound` */
  backups: OutboundRef[]
  note: string
  enabled: boolean
}

export function emptyDraft(outbound: Rule['outbound'] = 'direct'): RuleDraft {
  return {
    domain: [],
    domainSuffix: [],
    domainKeyword: [],
    domainRegex: [],
    geosite: [],
    geoip: [],
    ipCidr: [],
    port: [],
    portRange: [],
    network: '',
    outbound,
    backups: [],
    note: '',
    enabled: true,
  }
}

export function ruleToDraft(r: Rule): RuleDraft {
  const d = emptyDraft(r.outbound)
  for (const c of MATCHER_CATEGORIES)
    d[c.key] = ((r.match[c.key] as Array<string | number> | undefined) ?? []).map(String)
  d.network = r.match.network ?? ''
  d.backups = [...(r.backups ?? [])]
  d.note = r.note
  d.enabled = r.enabled
  return d
}

export interface DraftCheck { match: RuleMatch, problems: string[] }

const portRangeRe = /^(?:\d{1,5}:\d{1,5}|:\d{1,5}|\d{1,5}:)$/

/** Converts the draft into a RuleMatch, normalising values and reporting obvious problems. */
export function draftToMatch(d: RuleDraft): DraftCheck {
  const problems: string[] = []
  const match: RuleMatch = {}
  const clean = (xs: string[]) => [...new Set(xs.map(x => x.trim()).filter(Boolean))]
  for (const c of MATCHER_CATEGORIES) {
    const values = clean(d[c.key])
    if (!values.length)
      continue
    if (c.key === 'port') {
      const ports: number[] = []
      for (const v of values) {
        const n = Number(v)
        if (!/^\d+$/.test(v) || n < 1 || n > 65535)
          problems.push(`端口 “${v}” 无效，应为 1–65535`)
        else ports.push(n)
      }
      if (ports.length)
        match.port = ports
      continue
    }
    if (c.key === 'portRange') {
      for (const v of values) {
        if (!portRangeRe.test(v))
          problems.push(`端口范围 “${v}” 无效，格式为 a:b、:b 或 a:`)
      }
    }
    if (c.key === 'geosite' || c.key === 'geoip') {
      for (const v of values) {
        if (!/^[a-z0-9!@._-]+$/.test(v))
          problems.push(`${c.label} 名称 “${v}” 无效，只能包含小写字母、数字和 !@._-`)
      }
    }
    // domainRegex is not pre-compiled here: JS RegExp and Go RE2 disagree (e.g. (?i) is valid RE2
    // but rejected by JS, lookahead is the reverse). The server's Go regexp is the authority and
    // reports invalid patterns as problems on save.
    ;(match as Record<string, unknown>)[c.key] = values
  }
  if (d.network)
    match.network = d.network
  const hasAny = MATCHER_CATEGORIES.some(c => (match[c.key]?.length ?? 0) > 0) || !!match.network
  if (!hasAny)
    problems.push('至少填写一个匹配条件')
  return { match, problems }
}

/** Stable deep clone of a rule list (for dirty tracking / undo). */
export function cloneRules(rules: Rule[]): Rule[] {
  return JSON.parse(JSON.stringify(rules)) as Rule[]
}

// ---------------------------------------------------------------------------
// Plain-Chinese descriptions for novices
// ---------------------------------------------------------------------------

/** Friendly names for common geosite categories. */
export const GEOSITE_NAMES: Readonly<Record<string, string>> = GEOSITE_LABELS

/** Friendly names for common geoip codes. */
export const GEOIP_NAMES: Readonly<Record<string, string>> = GEOIP_LABELS

export function geositeName(v: string): string {
  return GEOSITE_NAMES[v] ?? `${v} 类网站`
}

export function geoipName(v: string): string {
  return GEOIP_NAMES[v] ?? `${v.toUpperCase()} 地区 IP`
}

const PRIVATE_V4: Array<[number, number]> = [
  [0x0A000000, 8], // 10/8
  [0xAC100000, 12], // 172.16/12
  [0xC0A80000, 16], // 192.168/16
  [0x64400000, 10], // 100.64/10
  [0xA9FE0000, 16], // 169.254/16
  [0x7F000000, 8], // 127/8
]

/** Whether a CIDR lies entirely inside a private / LAN range. */
export function isPrivateCidr(cidr: string): boolean {
  const [ip = '', bitsStr] = cidr.split('/')
  const v = ip.toLowerCase()
  if (v.includes(':'))
    return /^f[cd]/.test(v) || /^fe[89ab]/.test(v) || v === '::1'
  const parts = v.split('.').map(Number)
  if (parts.length !== 4 || parts.some(p => !Number.isInteger(p) || p < 0 || p > 255))
    return false
  const n = ((parts[0]! << 24) | (parts[1]! << 16) | (parts[2]! << 8) | parts[3]!) >>> 0
  const bits = bitsStr === undefined ? 32 : Number(bitsStr)
  return PRIVATE_V4.some(([net, len]) => {
    if (bits < len)
      return false
    const mask = len === 0 ? 0 : (0xFFFFFFFF << (32 - len)) >>> 0
    return ((n & mask) >>> 0) === net
  })
}

function cidrText(c: string): string {
  return c.replace(/\/(32|128)$/, '')
}

function portRangeText(r: string): string {
  const [a, b] = r.split(':')
  if (!a)
    return `${b} 及以下端口`
  if (!b)
    return `${a} 及以上端口`
  return `${a}–${b}`
}

/** Joins two text pieces with a space only at a CJK/Latin boundary (中文排版习惯). */
function cat(a: string, b: string): string {
  if (!a || !b)
    return a + b
  const latin = /[\x21-\x7E]/
  return latin.test(a.at(-1)!) || latin.test(b[0]!) ? `${a} ${b}` : a + b
}

/** "openai.com 等 3 个网站" / "国内网站、国内 IP" / "" when the rule has no destination. */
export function describeTargets(m: RuleMatch): string {
  const names: string[] = []
  let siteOnly = true
  for (const g of m.geosite ?? [])
    names.push(geositeName(g))
  for (const d of m.domain ?? [])
    names.push(d)
  for (const d of m.domainSuffix ?? [])
    names.push(d)
  for (const k of m.domainKeyword ?? [])
    names.push(`含“${k}”的网站`)
  for (const r of m.domainRegex ?? [])
    names.push(`符合 ${r} 的网站`)
  const ipNames: string[] = []
  for (const g of m.geoip ?? [])
    ipNames.push(geoipName(g))
  const cidrs = m.ipCidr ?? []
  const priv = cidrs.filter(isPrivateCidr)
  const pub = cidrs.filter(c => !isPrivateCidr(c))
  if (priv.length)
    ipNames.push('内网地址')
  if (pub.length > 2)
    ipNames.push(`${pub.length} 个 IP 段`)
  else ipNames.push(...pub.map(cidrText))
  if (ipNames.length)
    siteOnly = false
  // lead with the most meaningful bits: private ranges first for LAN rules
  const all = priv.length ? [...ipNames, ...names] : [...names, ...ipNames]
  if (all.length <= 2)
    return all.join('、')
  return cat(all[0]!, `等 ${all.length} 个${siteOnly ? '网站' : '目标'}`)
}

export function describePorts(m: RuleMatch): string {
  const ps = [...(m.port ?? []).map(String), ...(m.portRange ?? []).map(portRangeText)]
  if (!ps.length)
    return ''
  const shown = ps.length > 4 ? `${ps.slice(0, 3).join('、')} 等 ${ps.length} 个` : ps.join('、')
  return `端口 ${shown}`
}

/**
 * "访问 openai.com 等 3 个网站时". v0.9 shapes (logical, invert, source / sniff conditions,
 * rule sets) read "访问 openai.com 及子域名 并且 端口是 443时"; `setLabel` names rule sets.
 */
export function describeCondition(m: RuleMatch, setLabel?: (name: string) => string): string {
  if (!isClassicMatch(m))
    return `${conditionPhrase(m, setLabel)}时`
  const t = describeTargets(m)
  const p = describePorts(m)
  const net = m.network ? `（仅 ${m.network.toUpperCase()}）` : ''
  if (t && p)
    return `${cat(cat(cat('访问', t), `的${p}`), '时')}${net}`
  if (t)
    return `${cat(cat('访问', t), '时')}${net}`
  if (p)
    return `${cat(`连接${p}`, '时')}${net}`
  return net ? `所有 ${m.network!.toUpperCase()} 连接` : '任何连接'
}

/**
 * "走 美国-洛杉矶-01" / "直接连接（不走代理）" / "拦截（禁止访问）"; v0.16 with 备用节点
 * "走 美国-洛杉矶-01（+2 备用）".
 */
export function describeOutbound(ref: string, label: (ref: string) => string, backups?: readonly string[] | null): string {
  if (ref === 'direct')
    return '直接连接（不走代理）'
  if (ref === 'block')
    return '拦截（禁止访问）'
  if (ref === 'drop')
    return '静默拦截（丢弃连接，对方等到超时）'
  return backups?.length ? `走 ${label(ref)}（+${backups.length} 备用）` : `走 ${label(ref)}`
}

export function describeRule(r: Pick<Rule, 'match' | 'outbound' | 'backups'>, label: (ref: string) => string, setLabel?: (name: string) => string): string {
  return `${describeCondition(r.match, setLabel)} → ${describeOutbound(r.outbound, label, r.backups)}`
}
