import type { Rule, RuleMatch } from '@/api/types'

export type ListKey = Exclude<keyof RuleMatch, 'network'>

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
  key: ListKey | 'network'
  label: string
  value: string
}

export function ruleChips(m: RuleMatch): MatcherChip[] {
  const chips: MatcherChip[] = []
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
  network: '' | 'tcp' | 'udp'
  outbound: Rule['outbound']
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
    note: '',
    enabled: true,
  }
}

export function ruleToDraft(r: Rule): RuleDraft {
  const d = emptyDraft(r.outbound)
  for (const c of MATCHER_CATEGORIES)
    d[c.key] = ((r.match[c.key] as Array<string | number> | undefined) ?? []).map(String)
  d.network = r.match.network ?? ''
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
