// v0.16 page rules editor (RulesWorkbench): pure helpers for the editable items of the visual
// mode, the 前置 / 后置 stages of global rules and dirty counting. tests/ruleItems.test.ts.

import type { OutboundRef, Rule } from '../api/types.ts'
import type { RuleScope } from './ruleDocs.ts'
import type { CondGroup } from './ruleTree.ts'
import { rulesSnapshot } from './layers.ts'
import { fillMissingIds, joinStages, keepRuleIds } from './ruleStages.ts'

export type Stage = 'pre' | ''

export interface RuleItem {
  uid: number
  /** last valid rule (what save sends) */
  rule: Rule
  /** only while expanded: the RuleBuilder draft */
  tree: CondGroup | null
  /** live problems of the inline editor (treeToMatch, blocking warnings, missing outbound) */
  problems: string[]
  /** problems the server reported for this rule on the last failed save */
  serverProblems: string[]
  /** created in this session, never valid yet */
  isNew: boolean
  /** global only */
  stage: Stage
}

/** the two visual lists; non-global scopes only use `post` ('' stage) */
export interface StageLists {
  pre: RuleItem[]
  post: RuleItem[]
}

let uidSeq = 0
export function nextUid(): number {
  return ++uidSeq
}

function cloneRule(r: Rule): Rule {
  return JSON.parse(JSON.stringify(r)) as Rule
}

/** one rule's identity for dirty counting / uid keeping (ids ignored, stage counts) */
export function ruleSig(r: Rule): string {
  return `${r.stage === 'pre' ? 'pre' : ''}|${rulesSnapshot([r])}`
}

export function newItem(rule: Rule, stage: Stage = '', extra: Partial<RuleItem> = {}): RuleItem {
  return { uid: nextUid(), rule: cloneRule(rule), tree: null, problems: [], serverProblems: [], isNew: false, stage, ...extra }
}

/** saved list → lists (global: split by stage, order kept; others: everything in `post`) */
export function toLists(rules: readonly Rule[], scope: RuleScope): StageLists {
  const pre: RuleItem[] = []
  const post: RuleItem[] = []
  for (const r of rules) {
    if (scope === 'global' && r.stage === 'pre')
      pre.push(newItem(r, 'pre'))
    else
      post.push(newItem(r, ''))
  }
  return { pre, post }
}

/**
 * Rebuild the lists from a new rule list (code mode → visual), keeping the uid of an
 * unchanged rule (same signature, first unused) so highlights / flashes survive.
 */
export function rebuildLists(rules: readonly Rule[], prev: StageLists, scope: RuleScope): StageLists {
  const pool = [...prev.pre, ...prev.post]
  const used = new Set<number>()
  const next = toLists(rules, scope)
  for (const it of [...next.pre, ...next.post]) {
    const sig = ruleSig(it.rule)
    const hit = pool.find(p => !used.has(p.uid) && ruleSig(p.rule) === sig)
    if (hit) {
      used.add(hit.uid)
      it.uid = hit.uid
    }
  }
  return next
}

/** the edited rules in save order: 前置 first (stage 'pre'), then the rest (no stage) */
export function collectLists(lists: StageLists, scope: RuleScope): Rule[] {
  if (scope !== 'global')
    return [...lists.pre, ...lists.post].map(i => stripStage(i.rule))
  return joinStages(lists.pre.map(i => i.rule), lists.post.map(i => i.rule))
}

function stripStage(r: Rule): Rule {
  const { stage: _, ...rest } = r
  return rest as Rule
}

/** global save body: ids kept for unchanged rules (exclusions keep pointing at them) */
export function globalSaveBody(rules: readonly Rule[], saved: readonly Rule[]): Rule[] {
  return fillMissingIds(rules, saved)
}

/**
 * code mode → items: give parsed rules (no ids) back the ids of the same saved rules. Every
 * scope keeps them: device / node saves ignore ids, but flashRule (规则体检 jumps) finds a
 * rule by its saved id while the list is dirty.
 */
export function withKeptIds(rules: readonly Rule[], pool: readonly Rule[], scope: RuleScope): Rule[] {
  if (scope !== 'global')
    return keepRuleIds(rules, pool)
  return keepRuleIds(rules, pool).map((r, i) => (rules[i]!.stage === 'pre' ? { ...r, stage: 'pre' as const } : r))
}

/**
 * Changed rules for the UnsavedBar: rules matched by content (not position), so inserting
 * one counts 1; an edit counts 1; a reorder of unchanged rules adds 1.
 */
export function countRuleChanges(next: readonly Rule[], saved: readonly Rule[]): number {
  const free = new Map<string, number[]>()
  saved.forEach((r, j) => {
    const k = ruleSig(r)
    const l = free.get(k)
    if (l)
      l.push(j)
    else free.set(k, [j])
  })
  let unmatched = 0
  const order: number[] = []
  for (const r of next) {
    const j = free.get(ruleSig(r))?.shift()
    if (j === undefined)
      unmatched++
    else order.push(j)
  }
  const reordered = order.some((j, i) => i > 0 && j < order[i - 1]!)
  return Math.max(unmatched, saved.length - order.length) + (reordered ? 1 : 0)
}

/** saved list in the order the editor shows it (global: 前置 first) */
export function savedOrder(rules: readonly Rule[], scope: RuleScope): Rule[] {
  if (scope !== 'global')
    return [...rules]
  return [...rules.filter(r => r.stage === 'pre'), ...rules.filter(r => r.stage !== 'pre')]
}

/** two saved lists hold the same rules in the same order (ids ignored): nobody changed the list in between */
export function sameSavedRules(a: readonly Rule[], b: readonly Rule[], scope: RuleScope): boolean {
  const key = (l: readonly Rule[]) => savedOrder(l, scope).map(ruleSig).join('\n')
  return key(a) === key(b)
}

/** a copy of a rule as a new rule (id 0) */
export function duplicateRule(r: Rule): Rule {
  return { ...cloneRule(r), id: 0 }
}

/** move an element within a list (returns a new array); out-of-range moves are no-ops */
export function moveItem<T>(list: readonly T[], from: number, to: number): T[] {
  if (from < 0 || from >= list.length || to < 0 || to >= list.length || from === to)
    return [...list]
  const next = [...list]
  const [x] = next.splice(from, 1)
  next.splice(to, 0, x!)
  return next
}

/** the outbound a brand-new rule starts with: device → its default exit (else direct); node → this node; global → direct */
export function newRuleOutbound(scope: RuleScope, defaultOutbound: OutboundRef | undefined): OutboundRef {
  if ((scope === 'device' || scope === 'node') && defaultOutbound && /^(?:node|relay):\d+$/.test(defaultOutbound))
    return defaultOutbound
  return 'direct'
}

/** first item (in display order) that still has problems */
export function firstInvalid(lists: StageLists): { item: RuleItem, index: number, stage: Stage } | null {
  const pre = lists.pre.findIndex(i => i.problems.length > 0)
  if (pre >= 0)
    return { item: lists.pre[pre]!, index: pre, stage: 'pre' }
  const post = lists.post.findIndex(i => i.problems.length > 0)
  return post >= 0 ? { item: lists.post[post]!, index: post, stage: '' } : null
}

/** sync each item's stage with the list it sits in (after a drag between 前置 / 后置) */
export function syncStages(lists: StageLists): void {
  for (const it of lists.pre) {
    it.stage = 'pre'
    it.rule.stage = 'pre'
  }
  for (const it of lists.post) {
    it.stage = ''
    if (it.rule.stage)
      delete it.rule.stage
  }
}

// ---------------------------------------------------------------------------
// Server problems (ApiError.problems of a failed save)
// ---------------------------------------------------------------------------

export interface MappedServerProblem {
  /** global: 'pre' / '' ; device / node: null */
  stage: 'pre' | '' | null
  /** 0-based index (within the stage for global; over the PUT array otherwise) */
  index: number
  /** the message without its prefix */
  rest: string
}

/**
 * "设备 my laptop 规则 #3: …" → {stage: null, index: 2}; "前置全局规则 #1: …" → {stage: 'pre', index: 0};
 * "全局规则 #2: …" → {stage: '', index: 1}. null when the message names no rule.
 */
export function mapServerProblem(msg: string, scope: RuleScope): MappedServerProblem | null {
  if (scope === 'global') {
    const pre = /^前置全局规则 #(\d+): ?/.exec(msg)
    if (pre)
      return { stage: 'pre', index: Number(pre[1]) - 1, rest: msg.slice(pre[0].length) }
    const post = /^全局规则 #(\d+): ?/.exec(msg)
    if (post)
      return { stage: '', index: Number(post[1]) - 1, rest: msg.slice(post[0].length) }
    return null
  }
  const m = /^(?:设备|节点) .+? 规则 #(\d+): ?/.exec(msg)
  if (m)
    return { stage: null, index: Number(m[1]) - 1, rest: msg.slice(m[0].length) }
  return null
}

/** document index of a mapped server problem (global: the Nth rule of that stage in document order) */
export function serverProblemRuleIndex(rules: readonly Pick<Rule, 'stage'>[], p: MappedServerProblem): number | null {
  if (p.stage === null)
    return p.index >= 0 && p.index < rules.length ? p.index : null
  let n = -1
  for (let i = 0; i < rules.length; i++) {
    if ((rules[i]!.stage === 'pre' ? 'pre' : '') === p.stage && ++n === p.index)
      return i
  }
  return null
}
