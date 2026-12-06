// v0.18 exit adapter for the shared rules list (RuleListRow / RuleInlineEditor / SmartRuleInput).
// The device / node / global pages provide nothing and keep the OutboundRef behaviour
// (OutboundTag, describeRule, ActionPicker with 备用节点). The 规则方案 page provides an adapter
// whose exits are subscription targets (节点选择 / 分组 / 直连 …) and maps
// ProfileRule{target} ↔ Rule{outbound: target} so the ruleItems helpers work unchanged.
// Pure helpers below are unit-tested (tests/ruleExit.test.ts).

import type { Component, InjectionKey } from 'vue'
import type { OutboundRef, ProfileGroup, ProfileRule, Rule, RuleMatch, RuleProfile, RuleProfileInput, SubTarget } from '../api/types.ts'
import type { RuleContext } from './layers.ts'
import { inject, provide } from 'vue'
import { countRuleChanges } from './ruleItems.ts'

export type ExitTone = 'ok' | 'bad' | 'accent'

export interface ExitAdapter {
  /** short label of an exit value (the row's target chip) */
  label: (v: string) => string
  tone: (v: string) => ExitTone
  /** the plain-language sentence of a rule */
  describe: (match: RuleMatch, v: string) => string
  /** exit picker, used as `<component :is="picker" v-model:value>` */
  picker: Component
  /** problem shown while no exit is picked */
  required: string
  /** 备用节点 editor / tags (the default adapter only) */
  backups: boolean
  /** ruleWarnings context */
  warnContext: RuleContext
  /** exit a quick-added rule starts with */
  initial: string
  /** added to the row number (rows above this list in the same order, e.g. 前置全局) */
  offset?: number
}

const KEY: InjectionKey<ExitAdapter | null> = Symbol('sy-exit-adapter')

/** used by a page / workbench that is not about OutboundRef exits */
export function provideExitAdapter(a: ExitAdapter): void {
  provide(KEY, a)
}

/** null = the default OutboundRef behaviour (device / node / global rules) */
export function useExitAdapter(): ExitAdapter | null {
  return inject(KEY, null)
}

// ---------------------------------------------------------------------------
// 规则方案: ProfileRule ↔ Rule
// ---------------------------------------------------------------------------

/** a profile rule as a Rule (target carried in `outbound`), for RuleItem / ruleItems helpers */
export function profileRuleToRule(r: Pick<ProfileRule, 'enabled' | 'match' | 'target' | 'note'> & { id?: number }): Rule {
  return { id: r.id ?? 0, enabled: r.enabled !== false, match: r.match, outbound: r.target as unknown as OutboundRef, note: r.note ?? '' }
}

/** back to the save body shape (no id, no stage / backups) */
export function ruleToProfileRule(r: Pick<Rule, 'enabled' | 'match' | 'outbound' | 'note'>): Omit<ProfileRule, 'id'> {
  return { enabled: r.enabled !== false, match: r.match, target: r.outbound as unknown as SubTarget, note: r.note ?? '' }
}

/** chip colour of a subscription target */
export function subTargetTone(t: string): ExitTone {
  if (t === 'direct')
    return 'ok'
  if (t === 'block' || t === 'drop')
    return 'bad'
  return 'accent'
}

// ---------------------------------------------------------------------------
// 按分组 board: the effective order bucketed by exit
// ---------------------------------------------------------------------------

export type ProfileLayer = 'pre' | 'profile' | 'post'

export interface OrderedRule {
  layer: ProfileLayer
  /** index within its layer */
  index: number
  /** 1-based position in the 按顺序 view (every shown row counts) */
  n: number
  target: string
  /** disabled, or a global rule this profile skips */
  off: boolean
}

/**
 * Number the rows of the 按顺序 view: 前置全局 → 本方案 → 后置全局. Global rules only
 * count while 接上全局规则 is on (otherwise they are not shown).
 */
export function orderRules(ctx: {
  pre: readonly { target: string, off: boolean }[]
  profile: readonly { target: string, off: boolean }[]
  post: readonly { target: string, off: boolean }[]
  inheritGlobal: boolean
}): OrderedRule[] {
  const out: OrderedRule[] = []
  const push = (layer: ProfileLayer, list: readonly { target: string, off: boolean }[]) => {
    list.forEach((r, index) => out.push({ layer, index, n: out.length + 1, target: r.target, off: r.off }))
  }
  if (ctx.inheritGlobal)
    push('pre', ctx.pre)
  push('profile', ctx.profile)
  if (ctx.inheritGlobal)
    push('post', ctx.post)
  return out
}

/** the board card a target belongs to (拦截 and 静默丢弃 share 拦截) */
export function exitKey(t: string): string {
  return t === 'drop' ? 'block' : t
}

export interface BoardCard {
  key: string
  /** a 自定义分组 of the profile */
  custom: boolean
  /** 最后兜底 goes here too */
  isFinal: boolean
  rules: OrderedRule[]
}

/**
 * Cards of the 按分组 view, in client-like order: 节点选择, 自动选择, the custom groups
 * (always, even without rules), servers, external subscriptions, 直连, 拦截, then anything
 * else (a deleted group still in use). 节点选择 / 直连 / 拦截 always show (common exits);
 * the others only when some rule goes there. Rules keep their order (n ascending).
 */
export function exitBoard(rules: readonly OrderedRule[], ctx: { groups: readonly { id: number }[], finalTarget: string }): BoardCard[] {
  const by = new Map<string, OrderedRule[]>()
  for (const r of rules) {
    const k = exitKey(r.target)
    const l = by.get(k)
    if (l)
      l.push(r)
    else by.set(k, [r])
  }
  const groupKeys = ctx.groups.map(g => `group:${g.id}`)
  const used = [...by.keys()]
  const num = (k: string) => Number(k.split(':')[1])
  const pick = (prefix: string) => used.filter(k => k.startsWith(prefix) && !groupKeys.includes(k)).sort((a, b) => num(a) - num(b))
  const order = [
    'proxy',
    ...(by.has('auto') ? ['auto'] : []),
    ...groupKeys,
    ...pick('server:'),
    ...pick('ext:'),
    'direct',
    'block',
  ]
  for (const k of used) {
    if (!order.includes(k))
      order.push(k)
  }
  const fin = ctx.finalTarget ? exitKey(ctx.finalTarget) : ''
  return order.map(key => ({
    key,
    custom: groupKeys.includes(key),
    isFinal: key === fin,
    rules: [...(by.get(key) ?? [])].sort((a, b) => a.n - b.n),
  }))
}

// ---------------------------------------------------------------------------
// 「＋ 新建分组…」 from an exit picker
// ---------------------------------------------------------------------------

/** option value of 「＋ 新建分组…」 in SubTargetSelect (never stored) */
export const NEW_GROUP_OPTION = '__sy_new_group__'

/** who asked for a new group from a picker: a rule (by uid), 最后兜底 or the quick-add box */
export type GroupRequester = { kind: 'rule', uid: number } | { kind: 'final' } | { kind: 'quick' }

export interface PendingGroup {
  groupId: number
  for: GroupRequester
}

/**
 * A group editor was closed (完成 / 收起). When it is the pending one: valid → hand back who
 * gets `group:<id>` and clear the pending state; invalid → keep waiting (the row stays marked);
 * removed (discarded / deleted) → clear without assigning.
 */
export function settlePendingGroup(
  pending: PendingGroup | null,
  closed: { groupId: number, valid: boolean, removed?: boolean },
): { assign: GroupRequester | null, target: string, pending: PendingGroup | null } {
  if (!pending || pending.groupId !== closed.groupId)
    return { assign: null, target: '', pending }
  if (closed.removed)
    return { assign: null, target: '', pending: null }
  if (!closed.valid)
    return { assign: null, target: '', pending }
  return { assign: pending.for, target: `group:${closed.groupId}`, pending: null }
}

// ---------------------------------------------------------------------------
// save errors (400 「规则方案无效」)
// ---------------------------------------------------------------------------

export interface ProfileProblem {
  kind: 'rule' | 'group' | null
  /** 0-based (rule: within the profile's own rules; group: within the custom groups) */
  index: number
  rest: string
}

/** "规则 #3：…" → rule 2; "分组 #1「AI」：…" → group 0; anything else → kind null */
export function mapProfileProblem(msg: string): ProfileProblem {
  const r = /^规则 #(\d+)[：:]\s*/.exec(msg)
  if (r)
    return { kind: 'rule', index: Number(r[1]) - 1, rest: msg.slice(r[0].length) }
  const g = /^分组 #(\d+)(?:「[^」]*」)?[：:]\s*/.exec(msg)
  if (g)
    return { kind: 'group', index: Number(g[1]) - 1, rest: msg.slice(g[0].length) }
  return { kind: null, index: -1, rest: msg }
}

/** an inline editor's unfinished fields (sent while its conditions are still incomplete) */
export interface RuleWip { outbound?: OutboundRef, note: string, enabled: boolean }

/**
 * Keep an open editor's unfinished exit / note / enabled on the item's rule (the tree is kept on the
 * item already), so a remounted editor (view switch, renumbering) starts from what the user picked.
 */
export function mergeRuleWip<R extends Pick<Rule, 'outbound' | 'note' | 'enabled'>>(rule: R, wip: RuleWip): R {
  return { ...rule, ...(wip.outbound ? { outbound: wip.outbound } : {}), note: wip.note, enabled: wip.enabled }
}

/**
 * where the page puts its rows: 前置全局 1..preCount, 本方案 after them, 后置全局 from postStart + 1.
 * onlyProfile (v0.32 a device's private copy): the page shows the profile's own rules only, so the
 * other layers keep the server's labels (they are the device's rules, not rows of this page).
 */
export interface PageNumbering { preCount: number, postStart: number, onlyProfile?: boolean }

/**
 * The page numbers every row straight through (前置 → 本方案 → 后置); the server's 体检 labels
 * count each layer from 1 (「方案规则 #1」, 「全局规则 #1」). Same rule → same number on the page.
 */
export function pageRuleLabel(ref: { layer: string, index: number, label: string }, n: PageNumbering): string {
  if (ref.layer === 'profile')
    return `规则 #${n.preCount + ref.index + 1}`
  if (ref.layer === 'global' && !n.onlyProfile)
    return `全局规则 #${n.postStart + ref.index + 1}`
  return ref.label
}

/** 体检 findings with their labels in page numbering */
export function relabelFindings<F extends { rule: { layer: string, index: number, label: string }, by: { layer: string, index: number, label: string }[] }>(findings: readonly F[], n: PageNumbering): F[] {
  return findings.map(f => ({
    ...f,
    rule: { ...f.rule, label: pageRuleLabel(f.rule, n) },
    by: f.by.map(b => ({ ...b, label: pageRuleLabel(b, n) })),
  }))
}

/** a save error 「规则 #n：…」 (n within the profile's own rules) shown as-is: renumber to the page */
export function pageProblemText(msg: string, preCount: number): string {
  return msg.replace(/^规则 #(\d+)/, (_, d: string) => `规则 #${preCount + Number(d)}`)
}

// ---------------------------------------------------------------------------
// the page draft: build, save body, changes for the UnsavedBar
// ---------------------------------------------------------------------------

export interface ProfileDraft {
  name: string
  inheritGlobal: boolean
  finalTarget: string
  excludeGlobal: number[]
  rules: Omit<ProfileRule, 'id'>[]
  groups: ProfileGroup[]
  /** v0.19 防 DNS 泄露 (GEOIP no-resolve): new profiles on, saved ones as stored (absent = off) */
  geoipNoResolve: boolean
}

function cloneGroup(g: ProfileGroup): ProfileGroup {
  return { ...g, members: [...(g.members ?? [])], include: [...(g.include ?? [])], exclude: [...(g.exclude ?? [])] }
}

/** a saved profile (null = new) as a draft (deep copies) */
export function profileDraft(p: RuleProfile | null): ProfileDraft {
  return {
    name: p?.name ?? '',
    inheritGlobal: p?.inheritGlobal ?? true,
    finalTarget: p?.finalTarget ?? '',
    excludeGlobal: [...(p?.excludeGlobal ?? [])].sort((a, b) => a - b),
    rules: (p?.rules ?? []).map(r => ({ enabled: r.enabled, match: JSON.parse(JSON.stringify(r.match)) as RuleMatch, target: r.target, note: r.note ?? '' })),
    groups: (p?.groups ?? []).map(cloneGroup),
    geoipNoResolve: p ? p.geoipNoResolve === true : true,
  }
}

type MovedFields = Pick<RuleProfile, 'updatedAt' | 'excludeGlobal'> & { name?: string }

/**
 * The saved profile is not the one the draft was built on. Saving the global rules can pass a skipped
 * rule on to its successor without touching updatedAt, so excludeGlobal is compared too; v0.32 and the
 * name (a device rename renames its private copy).
 */
export function profileMoved(base: MovedFields, now: MovedFields): boolean {
  const ids = (p: Pick<RuleProfile, 'excludeGlobal'>) => [...(p.excludeGlobal ?? [])].sort((a, b) => a - b).join()
  return base.updatedAt !== now.updatedAt || ids(base) !== ids(now) || (base.name !== undefined && now.name !== undefined && base.name !== now.name)
}

/**
 * v0.32: the profile now under this id is ANOTHER one (the draft's was deleted and the id reused, e.g. a
 * private copy reverted and another device copying): saving would overwrite it, so treat it as deleted.
 */
export function profileReplaced(base: Pick<RuleProfile, 'createdAt' | 'ownerDeviceId'>, now: Pick<RuleProfile, 'createdAt' | 'ownerDeviceId'>): boolean {
  return base.createdAt !== now.createdAt || (base.ownerDeviceId ?? null) !== (now.ownerDeviceId ?? null)
}

/** ?rule=<id>: position of that rule in the saved profile (the draft drops the ids), -1 = not there; null = no rule asked for */
export function ruleQueryIndex(p: Pick<RuleProfile, 'rules'>, q: unknown): number | null {
  const id = Number(q)
  return Number.isInteger(id) && id > 0 ? (p.rules ?? []).findIndex(r => r.id === id) : null
}

/** PUT / POST body */
export function profileBody(d: ProfileDraft): RuleProfileInput {
  return {
    name: d.name.trim(),
    inheritGlobal: d.inheritGlobal,
    finalTarget: d.finalTarget as RuleProfileInput['finalTarget'],
    rules: d.rules.map(r => ({ enabled: r.enabled, match: r.match, target: r.target, note: r.note.trim() })),
    excludeGlobal: [...d.excludeGlobal].sort((a, b) => a - b),
    groups: d.groups.map(cloneGroup),
    geoipNoResolve: d.geoipNoResolve,
  }
}

/**
 * 「有 N 处修改还没生效」: name / 接上全局规则 / 最后兜底 / skipped global rules count 1 each;
 * rules as on the rules pages (countRuleChanges); groups: each added, removed or edited one
 * counts 1, a reorder adds 1.
 */
export function profileChanges(cur: ProfileDraft, saved: ProfileDraft): number {
  let n = 0
  if (cur.name.trim() !== saved.name.trim())
    n++
  if (cur.inheritGlobal !== saved.inheritGlobal)
    n++
  if (cur.finalTarget !== saved.finalTarget)
    n++
  if (cur.geoipNoResolve !== saved.geoipNoResolve)
    n++
  if ([...cur.excludeGlobal].sort((a, b) => a - b).join() !== [...saved.excludeGlobal].sort((a, b) => a - b).join())
    n++
  n += countRuleChanges(cur.rules.map(r => profileRuleToRule(r)), saved.rules.map(r => profileRuleToRule(r)))
  const sig = (g: ProfileGroup) => JSON.stringify([g.name.trim(), g.kind, g.members, g.include, g.exclude])
  const before = new Map(saved.groups.map(g => [g.id, g]))
  const ids = new Set(cur.groups.map(g => g.id))
  for (const g of cur.groups) {
    const b = before.get(g.id)
    if (!b || sig(b) !== sig(g))
      n++
  }
  n += saved.groups.filter(g => !ids.has(g.id)).length
  const kept = cur.groups.map(g => g.id).filter(id => before.has(id))
  const savedKept = saved.groups.map(g => g.id).filter(id => ids.has(id))
  if (kept.join() !== savedKept.join())
    n++
  return n
}
