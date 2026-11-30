// v0.11 规则库: helpers for built-in library rule sets (names "lib-…").
// Pure: no Vue, no API calls (unit-tested in tests/ruleLibrary.test.ts).

import type { LibraryRuleSet, RuleMatch, UserRuleSet } from '../api/types.ts'

export const LIBRARY_PREFIX = 'lib-'

/**
 * The library entry a user set came from: same name in the catalogue and an
 * inline set (a user's own set that merely took a library name is not one).
 */
export function libraryEntryOf(s: Pick<UserRuleSet, 'name' | 'kind'>, library: ReadonlyMap<string, LibraryRuleSet>): LibraryRuleSet | undefined {
  return s.kind === 'inline' && s.name.startsWith(LIBRARY_PREFIX) ? library.get(s.name) : undefined
}

export const SUGGEST_META: Readonly<Record<LibraryRuleSet['suggest'], { text: string, tone: 'ok' | 'accent' | 'bad' }>> = {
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

/** the library sets (in recommended order) that are not in the user's list */
export function missingLibrarySets(library: readonly LibraryRuleSet[], mine: readonly Pick<UserRuleSet, 'name'>[]): LibraryRuleSet[] {
  const have = new Set(mine.map(s => s.name))
  return [...library].sort((a, b) => a.order - b.order).filter(s => !have.has(s.name))
}

/** a library entry as a plain user rule set (drops the catalogue fields) */
export function toUserRuleSet(s: LibraryRuleSet): UserRuleSet {
  const { since: _s, order: _o, suggest: _g, installed: _i, ...rest } = s
  return rest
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
  kind: 'library' | 'group' | 'other'
  sets: UserRuleSet[]
}

/**
 * 我的规则集 sections: built-in library sets, then each imported group (in
 * first-appearance order, sets by their order), then everything else.
 */
export function ruleSetSections(sets: readonly UserRuleSet[], isLibrary: (s: UserRuleSet) => boolean): RuleSetSection[] {
  const lib: UserRuleSet[] = []
  const other: UserRuleSet[] = []
  const groups = new Map<string, UserRuleSet[]>()
  for (const s of sets) {
    if (isLibrary(s))
      lib.push(s)
    else if (s.group)
      groups.set(s.group, [...(groups.get(s.group) ?? []), s])
    else other.push(s)
  }
  const out: RuleSetSection[] = []
  if (lib.length)
    out.push({ key: 'library', title: '内置规则库', kind: 'library', sets: lib })
  for (const [g, list] of groups)
    out.push({ key: `group:${g}`, title: g, kind: 'group', sets: [...list].sort((a, b) => (a.order ?? 0) - (b.order ?? 0)) })
  if (other.length)
    out.push({ key: 'other', title: out.length ? '其它规则集' : '', kind: 'other', sets: other })
  return out
}
