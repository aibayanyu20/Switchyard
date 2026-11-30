// Layered rules (v0.4): (v0.11) 前置 global → device → node → global (后置) → (v0.10) external → default outbound.
// Pure helpers for the rule editor contexts, JSON mode, inherited-count hints and
// explain wording. No Vue / API imports (unit-tested with node:test).

import type { Device, ExplainLayer, Node, OutboundRef, Rule, RuleSource } from '../api/types.ts'
import type { RulePack } from './presets.ts'
import { decodeMatchJson, matchToTree, treeToMatch } from './ruleTree.ts'

/** Where a rule list lives / which editor is open. */
export type RuleContext = 'device' | 'node' | 'global'

export interface LayerMeta {
  /** short tag text */
  tag: string
  /** long name used in sentences */
  name: string
  /** sy-chip-* tone */
  tone: 'accent' | 'signal' | 'ok' | 'plain'
}

export const LAYER_META: Readonly<Record<ExplainLayer, LayerMeta>> = {
  pre: { tag: '前置', name: '前置全局规则', tone: 'signal' },
  device: { tag: '设备', name: '设备规则', tone: 'accent' },
  node: { tag: '节点', name: '节点规则', tone: 'signal' },
  global: { tag: '全局', name: '全局规则', tone: 'ok' },
  external: { tag: '外部订阅', name: '外部订阅规则', tone: 'plain' },
  default: { tag: '默认', name: '默认出口', tone: 'plain' },
  builtin: { tag: '内置', name: '内置规则', tone: 'plain' },
}

export function nodeIdOf(ref: string | null | undefined): number | null {
  const m = /^node:(\d+)$/.exec(ref ?? '')
  return m ? Number(m[1]) : null
}

/**
 * Concrete outbound for a quick pack in an editor context, or null when the user still has
 * to pick a node. In the node context "走代理" means "this node", so no picker is needed.
 */
export function resolvePackTarget(pack: Pick<RulePack, 'target'>, ctx: RuleContext, nodeRef?: OutboundRef | null): OutboundRef | null {
  if (pack.target === 'direct')
    return 'direct'
  if (pack.target === 'block')
    return 'block'
  if (ctx === 'node' && nodeRef && nodeIdOf(nodeRef) !== null)
    return nodeRef
  return null
}

/**
 * Initial outbound for the smart "add a site" input. In the node context it is this node
 * (node rules apply even when the node is disabled, so no enabled check); elsewhere it is
 * the preferred enabled node from `preferred(defaultOutbound)`, else direct.
 */
export function smartInitialOutbound(
  ctx: RuleContext,
  defaultOutbound: OutboundRef | null | undefined,
  preferred: (ref?: OutboundRef) => OutboundRef | null | undefined,
): OutboundRef {
  if (ctx === 'node' && defaultOutbound && nodeIdOf(defaultOutbound) !== null)
    return defaultOutbound
  return preferred(defaultOutbound ?? undefined) ?? 'direct'
}

/** Tag text for a pack target in a context ("走代理" becomes "走本节点" for node rules). */
export function packTargetText(target: RulePack['target'], ctx: RuleContext): string {
  if (target === 'direct')
    return '直连'
  if (target === 'block')
    return '拦截'
  return ctx === 'node' ? '走本节点' : '走代理'
}

/**
 * v0.9: the 「按未命中处理」 notes of an explain reason, e.g.
 * "设备规则 #2 含来源条件：取决于是哪台设备/哪个端口发起的连接，按未命中处理".
 */
export function uncertainNotes(reason: string | null | undefined): string[] {
  return (reason ?? '').split('；').slice(1).map(s => s.trim()).filter(s => s.endsWith('按未命中处理'))
}

// ---------------------------------------------------------------------------
// JSON mode
// ---------------------------------------------------------------------------

/** Rule list as editable JSON: ids are server-assigned, so they are left out. */
export function rulesToJson(rules: readonly Rule[]): string {
  const plain = rules.map(r => ({ enabled: r.enabled, match: r.match, outbound: r.outbound, note: r.note }))
  return JSON.stringify(plain, null, 2)
}

export interface JsonParseResult {
  rules: Rule[]
  problems: string[]
}

const OUTBOUND_RE = /^(?:direct|block|drop|node:\d+|relay:\d+)$/
export const MAX_RULES = 1000

function isObj(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

/**
 * Parse the JSON editor text: an array of rules, or {"rules": [...]}.
 * `enabled` defaults to true, `note` to "". Reports problems as "#n: …" (1-based), the
 * same checks the form does (the server stays the authority, e.g. for regexes).
 * `nodeIds`, when given, is the set of existing node ids for `node:<id>` outbounds;
 * `relayIds` (v0.7) the same for `relay:<id>`; `ruleSets` (v0.9) the known rule-set names.
 * v0.9: every condition of COND_META, `invert` and nested `logical` are accepted.
 */
export function parseRulesJson(text: string, nodeIds?: ReadonlySet<number>, relayIds?: ReadonlySet<number>, ruleSets?: readonly string[]): JsonParseResult {
  const problems: string[] = []
  if (!text.trim())
    return { rules: [], problems }
  let data: unknown
  try {
    data = JSON.parse(text)
  }
  catch (e) {
    return { rules: [], problems: [`JSON 格式错误：${e instanceof Error ? e.message : String(e)}`] }
  }
  if (isObj(data) && 'rules' in data)
    data = data.rules
  if (data === null)
    return { rules: [], problems }
  if (!Array.isArray(data))
    return { rules: [], problems: ['最外层应该是规则数组 [...]，或 {"rules": [...]}'] }
  if (data.length > MAX_RULES)
    problems.push(`规则太多：最多 ${MAX_RULES} 条，现在 ${data.length} 条`)

  const rules: Rule[] = []
  data.forEach((raw, i) => {
    const at = `#${i + 1}`
    if (!isObj(raw)) {
      problems.push(`${at}: 每条规则应该是一个对象 {...}`)
      return
    }
    const outbound = raw.outbound
    if (typeof outbound !== 'string' || !OUTBOUND_RE.test(outbound)) {
      problems.push(`${at}: outbound 应为 "direct"、"block"、"drop"、"node:<编号>" 或 "relay:<编号>"`)
    }
    else {
      const id = nodeIdOf(outbound)
      if (nodeIds && id !== null && !nodeIds.has(id))
        problems.push(`${at}: 节点 #${id} 不存在`)
      const rid = /^relay:(\d+)$/.exec(outbound)
      if (relayIds && rid && !relayIds.has(Number(rid[1])))
        problems.push(`${at}: 中转机 #${rid[1]} 不存在`)
    }
    if (raw.enabled !== undefined && typeof raw.enabled !== 'boolean')
      problems.push(`${at}: enabled 只能是 true 或 false`)
    if (raw.note !== undefined && typeof raw.note !== 'string')
      problems.push(`${at}: note 应为文字`)

    const m = raw.match
    if (!isObj(m)) {
      problems.push(`${at}: 缺少 match 匹配条件`)
      return
    }
    const decodeProblems: string[] = []
    const decoded = decodeMatchJson(m, decodeProblems)
    for (const p of decodeProblems)
      problems.push(`${at}: ${p}`)
    if (!decoded)
      return
    const checked = treeToMatch(matchToTree(decoded), { ruleSets })
    for (const p of checked.problems)
      problems.push(`${at}: ${p}`)
    if (!checked.match)
      return
    rules.push({
      id: 0,
      enabled: raw.enabled === undefined ? true : !!raw.enabled,
      match: checked.match,
      outbound: (typeof outbound === 'string' ? outbound : 'direct') as OutboundRef,
      note: typeof raw.note === 'string' ? raw.note.trim() : '',
    })
  })
  return { rules: problems.length ? [] : rules, problems }
}

// ---------------------------------------------------------------------------
// Inheritance helpers
// ---------------------------------------------------------------------------

type InheritFlags = Pick<Device, 'inheritNodeRules' | 'inheritGlobalRules'>

/** Server default is true; a missing flag (pre-v0.4 payload) counts as true. */
export function inheritsNode(d: InheritFlags): boolean {
  return d.inheritNodeRules !== false
}
export function inheritsGlobal(d: InheritFlags): boolean {
  return d.inheritGlobalRules !== false
}

const enabledCount = (rs: readonly Pick<Rule, 'enabled'>[] | null | undefined) => (rs ?? []).filter(r => r.enabled).length

/** v0.11: a 前置 global rule (checked before the device's own rules) */
export function isPreRule(r: Pick<Rule, 'stage'>): boolean {
  return r.stage === 'pre'
}

/** v0.11: layers whose rows are global rules (a device can opt out of them one by one) */
export function isGlobalLayer(layer: string): layer is 'pre' | 'global' {
  return layer === 'pre' || layer === 'global'
}

export interface GlobalCounts {
  /** enabled 前置 rules not excluded */
  pre: number
  /** enabled 后置 rules not excluded */
  global: number
  /** enabled global rules (either stage) this device / profile skips */
  excluded: number
}

/** Enabled global rules split by stage, minus the excluded ids (counted apart). */
export function globalCounts(
  global: readonly Pick<Rule, 'id' | 'enabled' | 'stage'>[] | null | undefined,
  excluded: readonly number[] | null | undefined = [],
): GlobalCounts {
  const ex = new Set(excluded ?? [])
  const c: GlobalCounts = { pre: 0, global: 0, excluded: 0 }
  for (const r of global ?? []) {
    if (!r.enabled)
      continue
    if (ex.has(r.id))
      c.excluded++
    else if (isPreRule(r))
      c.pre++
    else
      c.global++
  }
  return c
}

export interface InheritedCounts extends GlobalCounts {
  node: number
}

/**
 * Enabled inherited rules of a device: 前置 / 后置 global rules (if inherited, minus the
 * device's exclusions) and its default node's rules (if inherited).
 */
export function inheritedCounts(
  d: Pick<Device, 'defaultOutbound' | 'excludedGlobalRules'> & InheritFlags,
  nodes: readonly Pick<Node, 'id' | 'rules'>[],
  global: readonly Pick<Rule, 'id' | 'enabled' | 'stage'>[] | null | undefined,
): InheritedCounts {
  const id = nodeIdOf(d.defaultOutbound)
  const node = id !== null && inheritsNode(d) ? enabledCount(nodes.find(n => n.id === id)?.rules) : 0
  const g = inheritsGlobal(d) ? globalCounts(global, d.excludedGlobalRules) : { pre: 0, global: 0, excluded: 0 }
  return { node, ...g }
}

type CountParts = Pick<InheritedCounts, 'node' | 'global'> & { pre?: number }

/** "3 条" / "3 条 + 继承 5 条" (table cell) */
export function ruleCountWithInherited(own: number, inherited: CountParts): string {
  const inh = (inherited.pre ?? 0) + inherited.node + inherited.global
  return inh ? `${own} 条 + 继承 ${inh} 条` : `${own} 条`
}

/** Tooltip for the inherited part: "前置全局规则 1 条，节点规则 2 条，全局规则 3 条". '' when nothing is inherited. */
export function inheritedTitle(inherited: CountParts & { excluded?: number }): string {
  const parts: string[] = []
  if (inherited.pre)
    parts.push(`前置全局规则 ${inherited.pre} 条`)
  if (inherited.node)
    parts.push(`节点规则 ${inherited.node} 条`)
  if (inherited.global)
    parts.push(`全局规则 ${inherited.global} 条`)
  if (inherited.excluded)
    parts.push(`已排除 ${inherited.excluded} 条`)
  return parts.join('，')
}

/** excluded id list with `id` added (exclude = true) or removed; sorted, deduped */
export function toggleExcluded(list: readonly number[] | null | undefined, id: number, exclude: boolean): number[] {
  const s = new Set(list ?? [])
  if (exclude)
    s.add(id)
  else
    s.delete(id)
  return [...s].sort((a, b) => a - b)
}

/** Devices whose default outbound is this node, split by whether they inherit the node's rules. */
export function devicesOnNode<D extends Pick<Device, 'defaultOutbound'> & InheritFlags>(devices: readonly D[], nodeId: number): { inheriting: D[], optedOut: D[] } {
  const on = devices.filter(d => nodeIdOf(d.defaultOutbound) === nodeId)
  return { inheriting: on.filter(inheritsNode), optedOut: on.filter(d => !inheritsNode(d)) }
}

/**
 * Who besides devices references a node through layered rules (other nodes' rules, global
 * rules); the server refuses to delete such a node. A node's own rules do not count.
 */
export function layeredNodeRefs(
  nodes: readonly Pick<Node, 'id' | 'name' | 'rules'>[],
  global: readonly Pick<Rule, 'outbound' | 'stage'>[] | null | undefined,
): Map<number, string[]> {
  const out = new Map<number, string[]>()
  const add = (id: number, who: string) => {
    const list = out.get(id) ?? []
    if (!list.includes(who))
      list.push(who)
    out.set(id, list)
  }
  for (const n of nodes) {
    for (const r of n.rules ?? []) {
      const id = nodeIdOf(r.outbound)
      if (id !== null && id !== n.id)
        add(id, `节点 ${n.name} 的规则`)
    }
  }
  for (const r of global ?? []) {
    const id = nodeIdOf(r.outbound)
    if (id !== null)
      add(id, isPreRule(r) ? '前置全局规则' : '全局规则')
  }
  return out
}

// ---------------------------------------------------------------------------
// Explain wording
// ---------------------------------------------------------------------------

export interface LayerHit {
  layer?: ExplainLayer
  layerIndex?: number
  ruleIndex: number
  note?: string
  source?: RuleSource
}

/** "命中第 2 条设备规则「AI 服务」" / "命中节点「香港-01」的第 1 条规则" / "命中外部订阅「X」的第 3 条规则" / "没有命中任何规则，使用默认出口" */
export function layerHitText(r: LayerHit): string {
  // pre-v0.4 server: only ruleIndex
  const layer = r.layer ?? (r.ruleIndex >= 0 ? 'device' : 'default')
  const idx = (r.layerIndex ?? r.ruleIndex) + 1
  const note = r.note ? `「${r.note}」` : ''
  switch (layer) {
    case 'device':
      return `命中第 ${idx} 条设备规则${note}`
    case 'node':
      return `命中节点「${r.source?.nodeName || (r.source?.nodeId ? `#${r.source.nodeId}` : '?')}」的第 ${idx} 条规则${note}`
    case 'pre':
      return `命中第 ${idx} 条前置全局规则${note}`
    case 'global':
      return `命中第 ${idx} 条全局规则${note}`
    case 'external':
      return `命中外部订阅「${r.source?.extSubName || (r.source?.extSubId ? `#${r.source.extSubId}` : '?')}」的第 ${idx} 条规则`
    case 'builtin':
      return '由内置规则决定'
    default:
      return '没有命中任何规则，使用默认出口'
  }
}

/**
 * Highlight for the device rule editor from an explain result: index of the matched device
 * rule, -1 for the default outbound, null when another layer decided.
 */
export function deviceHighlightIndex(r: Pick<LayerHit, 'layer' | 'ruleIndex'>): number | null {
  if (!r.layer)
    return r.ruleIndex
  if (r.layer === 'device')
    return r.ruleIndex
  return r.layer === 'default' ? -1 : null
}

/**
 * Order-independent snapshot of a rule list for dirty tracking: ids (server-assigned) are
 * ignored, match keys sorted and empty matchers dropped, so a JSON round-trip of an
 * unchanged list is not "dirty".
 */
export function rulesSnapshot(rules: readonly Rule[]): string {
  return JSON.stringify(rules.map(r => [r.enabled, r.outbound, r.note ?? '', canonicalMatch(r.match ?? {})]))
}

/** match with sorted keys and empty values dropped, recursively (logical children too) */
function canonicalMatch(match: object): Record<string, unknown> {
  const m: Record<string, unknown> = {}
  for (const k of Object.keys(match).sort()) {
    const v = (match as Record<string, unknown>)[k]
    if (v === undefined || v === null || v === '' || v === false || v === 0 || (Array.isArray(v) && !v.length))
      continue
    if (k === 'logical' && typeof v === 'object') {
      const l = v as { mode?: string, rules?: object[] }
      m[k] = { mode: l.mode, rules: (l.rules ?? []).map(canonicalMatch) }
      continue
    }
    m[k] = v
  }
  return m
}
