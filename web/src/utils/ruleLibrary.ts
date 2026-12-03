// 规则库: helpers for the built-in categories (names "builtin-…", v0.22), the
// old built-in sets they replace ("lib-…") and imported rule groups.
// Pure: no Vue, no API calls (unit-tested in tests/ruleLibrary.test.ts).

import type { LibraryNewRule, LibrarySet, OutboundRef, Rule, RuleMatch, UserRuleSet } from '../api/types.ts'

/** the built-in sets of v0.11–v0.21; lib-direct-custom (个人例外) is not replaced */
const LEGACY = new Set(['lan', 'ai', 'ads', 'apple-proxy', 'apple-direct', 'cn-direct', 'cn-tld', 'proxy-key', 'proxy', 'telegram', 'google-cn'].map(n => `lib-${n}`))
export const isLegacySet = (name: string) => LEGACY.has(name)

/** only rule sets, no other condition (the server converts nothing else) */
const plainSets = (m: RuleMatch) => Object.entries(m).every(([k, v]) => k === 'ruleSet' || !v || (Array.isArray(v) && !v.length))

/** whether 切换到新规则库 has something to convert in this list */
export function usesLegacySets(rules: readonly Pick<Rule, 'match'>[]): boolean {
  return rules.some(r => plainSets(r.match) && (r.match.ruleSet ?? []).some(isLegacySet))
}

/**
 * The converted list as rules: every new rule keeps the exit, 备用节点 and
 * stage of the old rule it comes from, and (`replaces`) who skips it. Untouched rules are returned as the
 * same objects.
 */
export function applyConversion(old: readonly Rule[], next: readonly LibraryNewRule[]): Rule[] {
  return next.map((n) => {
    const src = old[n.from]!
    if (!n.category && JSON.stringify(n.match) === JSON.stringify(src.match))
      return src
    if (!n.category) // the user's own sets of a mixed rule: still that rule
      return { ...src, enabled: n.enabled, match: n.match }
    return { ...src, id: 0, enabled: n.enabled, match: n.match, note: n.note, ...(src.id > 0 ? { replaces: src.id } : {}) }
  })
}

/** every category in the recommended order with its usual exit, then 国内 IP; 广告 and the optional ones off */
export function libraryRules(library: readonly LibrarySet[], exit: (s: LibrarySet['suggest']) => OutboundRef): Rule[] {
  const rule = (match: RuleMatch, outbound: OutboundRef, note: string, enabled = true): Rule => ({ id: 0, enabled, match, outbound, note })
  return [
    ...[...library].sort((a, b) => a.order - b.order).map(s => rule({ ruleSet: [s.name] }, exit(s.suggest), s.label, s.suggest !== 'block' && !s.optional)),
    rule({ geoip: ['cn'] }, exit('direct'), '国内 IP'),
  ]
}

export const SUGGEST_META: Readonly<Record<LibrarySet['suggest'], { text: string, tone: 'ok' | 'accent' | 'bad' }>> = {
  ai: { text: '建议固定一个出口', tone: 'accent' },
  direct: { text: '建议直连', tone: 'ok' },
  proxy: { text: '建议走代理', tone: 'accent' },
  block: { text: '建议拦截', tone: 'bad' },
}

/** every list item of an inline set's rules (domains, suffixes, keywords, IP ranges …), depth-first */
export function ruleSetItems(rules: readonly RuleMatch[] | undefined): string[] {
  const out: string[] = []
  const walk = (m: RuleMatch) => {
    out.push(...(m.domain ?? []), ...(m.domainSuffix ?? []), ...(m.domainKeyword ?? []), ...(m.domainRegex ?? []), ...(m.ipCidr ?? []))
    for (const c of m.logical?.rules ?? [])
      walk(c)
  }
  for (const m of rules ?? [])
    walk(m)
  return out
}

/** 「共 42 条：openai.com、chatgpt.com、claude.ai…」 */
export function ruleSetSample(rules: readonly RuleMatch[] | undefined, max = 6): string {
  const items = ruleSetItems(rules)
  if (!items.length)
    return ''
  const head = items.slice(0, max).join('、')
  return `共 ${items.length} 条：${head}${items.length > max ? '…' : ''}`
}

/** where to put a skipped rule by hand: after = sets before it in the group */
export function skipPlace(after: number, total: number): string {
  if (after < 0)
    return '不用处理'
  if (after === 0)
    return total ? '放在 #1 之前' : '单独添加'
  if (after >= total)
    return `放在 #${total} 之后`
  return `放在 #${after} 和 #${after + 1} 之间`
}

export interface RuleSetSection {
  key: string
  title: string
  kind: 'legacy' | 'group' | 'other'
  sets: UserRuleSet[]
}

/**
 * 我的规则集 sections: each imported group (in first-appearance order, sets by
 * their order), everything else, and last the old built-in sets.
 */
export function ruleSetSections(sets: readonly UserRuleSet[]): RuleSetSection[] {
  const old: UserRuleSet[] = []
  const other: UserRuleSet[] = []
  const groups = new Map<string, UserRuleSet[]>()
  for (const s of sets) {
    if (isLegacySet(s.name))
      old.push(s)
    else if (s.group)
      groups.set(s.group, [...(groups.get(s.group) ?? []), s])
    else other.push(s)
  }
  const out: RuleSetSection[] = []
  for (const [g, list] of groups)
    out.push({ key: `group:${g}`, title: g, kind: 'group', sets: [...list].sort((a, b) => (a.order ?? 0) - (b.order ?? 0)) })
  if (other.length)
    out.push({ key: 'other', title: out.length ? '其它规则集' : '', kind: 'other', sets: other })
  if (old.length)
    out.push({ key: 'legacy', title: '旧的内置规则集（不再更新）', kind: 'legacy', sets: old })
  return out
}
