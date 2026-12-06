// Layered rules (v0.4): (v0.11) 前置 global → device → (v0.20) 规则方案 → node → global (后置) → (v0.10) external → default outbound.
// Pure helpers for the rule editor contexts, JSON mode, inherited-count hints and
// explain wording. No Vue / API imports (unit-tested with node:test).

import type { Device, ExplainLayer, Node, OutboundRef, Rule, RuleSource } from '../api/types.ts'
import type { RulePack } from './presets.ts'
import { isExitRef, MAX_BACKUPS } from './failover.ts'
import { decodeMatchJson, matchToTree, ruleWarnings, treeToMatch } from './ruleTree.ts'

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
  profile: { tag: '方案', name: '规则方案', tone: 'accent' },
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
  // v0.16: backups only when set, so lists without 备用节点 read exactly as before
  const plain = rules.map(r => ({ enabled: r.enabled, match: r.match, outbound: r.outbound, ...(r.backups?.length ? { backups: r.backups } : {}), note: r.note }))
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

/** v0.16: one structured problem of a rule document (path into the parsed value) */
export interface RuleValueProblem {
  severity: 'error' | 'warning'
  message: string
  /** e.g. ['rules', 2, 'match', 'port', 0]; [] = the whole document */
  path: (string | number)[]
  /** 0-based rule index in the document, null for document-level problems */
  ruleIndex: number | null
  /** the problem is about a key itself (unknown field), not its value */
  onKey?: boolean
}

export interface RulesValueOptions {
  /**
   * v0.16 code mode: the editor scope. When set, the stricter document checks apply:
   * top level must be `rules` (or a bare list), rule-level unknown keys warn, `stage`
   * is checked (global only), invert-only matches and blocking rule warnings are errors.
   */
  scope?: RuleContext
  nodeIds?: ReadonlySet<number>
  relayIds?: ReadonlySet<number>
  ruleSets?: readonly string[]
  /** device rules: reached through 旁路由 / has a proxy account (ruleWarnings) */
  gateway?: boolean
  proxy?: boolean
}

/** rule-level keys the server understands (`id` is ignored) */
export const RULE_KEYS: readonly string[] = ['note', 'enabled', 'stage', 'match', 'outbound', 'backups', 'id']

const QUOTED_RE = /[“"]([^”"]+)[”"]/g

/** every [path, value] in a raw match (keys and list items), depth first */
function matchPaths(raw: unknown, base: (string | number)[], out: { path: (string | number)[], key: string, value: unknown }[] = []) {
  if (!isObj(raw))
    return out
  for (const [k, v] of Object.entries(raw)) {
    out.push({ path: [...base, k], key: k, value: v })
    if (k === 'logical' && isObj(v)) {
      for (const lk of Object.keys(v))
        out.push({ path: [...base, k, lk], key: lk, value: v[lk] })
      if (Array.isArray(v.rules))
        v.rules.forEach((c, i) => matchPaths(c, [...base, k, 'rules', i], out))
    }
    else if (Array.isArray(v)) {
      v.forEach((x, i) => out.push({ path: [...base, k, i], key: String(i), value: x }))
    }
  }
  return out
}

/**
 * Best-effort location of a match problem (decodeMatchJson / treeToMatch return plain
 * sentences): the quoted value or key it names, else the key it starts with, else `match`.
 */
function locateMatchProblem(raw: unknown, base: (string | number)[], msg: string): { path: (string | number)[], onKey?: boolean } {
  const all = matchPaths(raw, base)
  for (const q of msg.matchAll(QUOTED_RE)) {
    const token = q[1]!
    const val = all.find(e => (typeof e.value === 'string' || typeof e.value === 'number') && String(e.value) === token)
    if (val)
      return { path: val.path }
    const key = all.find(e => e.key === token && typeof e.path[e.path.length - 1] === 'string')
    if (key)
      return { path: key.path, onKey: true }
  }
  for (const e of all) {
    if (typeof e.path[e.path.length - 1] === 'string' && (msg.startsWith(`${e.key} `) || msg.startsWith(`${e.key}：`)))
      return { path: e.path, onKey: true }
  }
  if (/组合|logical/.test(msg)) {
    const l = all.find(e => e.key === 'logical')
    if (l)
      return { path: l.path, onKey: true }
  }
  if (/规则集/.test(msg)) {
    const l = all.find(e => e.key === 'ruleSet')
    if (l)
      return { path: l.path, onKey: true }
  }
  return { path: base, onKey: true }
}

/**
 * v0.16 structured core of the rule list checks (JSON mode, YAML / JSON code mode): the
 * same checks the form does, as {path, message, severity}. The server stays the
 * authority (e.g. for regexes). `rules` is null when there is any error.
 * Accepts a bare list, {rules: [...]}, or null / undefined (no rules).
 */
export function validateRulesValue(data: unknown, o: RulesValueOptions = {}): { rules: Rule[] | null, problems: RuleValueProblem[] } {
  const strict = o.scope !== undefined
  const problems: RuleValueProblem[] = []
  const err = (message: string, path: (string | number)[], ruleIndex: number | null, onKey?: boolean) =>
    problems.push({ severity: 'error', message, path, ruleIndex, ...(onKey ? { onKey } : {}) })
  const warn = (message: string, path: (string | number)[], ruleIndex: number | null, onKey?: boolean) =>
    problems.push({ severity: 'warning', message, path, ruleIndex, ...(onKey ? { onKey } : {}) })

  let base: (string | number)[] = []
  if (isObj(data)) {
    if (strict) {
      for (const k of Object.keys(data)) {
        if (k !== 'rules')
          err(`顶层只能有 rules，不认识 "${k}"`, [k], null, true)
      }
      if (!('rules' in data)) {
        if (!problems.length)
          err('顶层要写 rules:，下面列出规则', [], null)
        return { rules: null, problems }
      }
      data = data.rules
      base = ['rules']
    }
    else if ('rules' in data) {
      data = data.rules
      base = ['rules']
    }
  }
  if (data === null || data === undefined)
    return { rules: problems.length ? null : [], problems }
  if (!Array.isArray(data)) {
    err(strict ? 'rules 应该是一个列表（每条规则以 - 开头）' : '最外层应该是规则数组 [...]，或 {"rules": [...]}', base, null)
    return { rules: null, problems }
  }
  if (data.length > MAX_RULES)
    err(`规则太多：最多 ${MAX_RULES} 条，现在 ${data.length} 条`, base, null)

  const rules: Rule[] = []
  data.forEach((raw, i) => {
    const at = [...base, i]
    if (!isObj(raw)) {
      err('每条规则应该是一个对象 {...}', at, i)
      return
    }
    if (strict) {
      for (const k of Object.keys(raw)) {
        if (!RULE_KEYS.includes(k))
          warn(`不认识的字段 "${k}"，保存时会被忽略`, [...at, k], i, true)
      }
    }
    const outbound = raw.outbound
    if (typeof outbound !== 'string' || !OUTBOUND_RE.test(outbound)) {
      err('outbound 应为 "direct"、"block"、"drop"、"node:<编号>" 或 "relay:<编号>"', 'outbound' in raw ? [...at, 'outbound'] : at, i)
    }
    else {
      const id = nodeIdOf(outbound)
      if (o.nodeIds && id !== null && !o.nodeIds.has(id))
        err(`节点 #${id} 不存在`, [...at, 'outbound'], i)
      const rid = /^relay:(\d+)$/.exec(outbound)
      if (o.relayIds && rid && !o.relayIds.has(Number(rid[1])))
        err(`中转机 #${rid[1]} 不存在`, [...at, 'outbound'], i)
    }
    // v0.16 备用节点: node:/relay: only, never the main exit, no repeats, at most MAX_BACKUPS
    let backups: OutboundRef[] = []
    if (raw.backups !== undefined && raw.backups !== null) {
      const bp = [...at, 'backups']
      if (!Array.isArray(raw.backups) || raw.backups.some(b => typeof b !== 'string' || !isExitRef(b))) {
        err('backups 应为 ["node:<编号>", "relay:<编号>", …]', bp, i)
      }
      else if (raw.backups.length) {
        const list = raw.backups as OutboundRef[]
        if (typeof outbound !== 'string' || !isExitRef(outbound))
          err('只有走节点或中转机的规则才能设置备用节点（backups）', bp, i, true)
        else if (list.includes(outbound))
          err('备用节点不能和主节点相同', [...bp, list.indexOf(outbound)], i)
        else if (new Set(list).size !== list.length)
          err('备用节点有重复', [...bp, list.findIndex((b, j) => list.indexOf(b) !== j)], i)
        else if (list.length > MAX_BACKUPS)
          err(`备用节点最多 ${MAX_BACKUPS} 个`, bp, i, true)
        list.forEach((b, j) => {
          const id = nodeIdOf(b)
          if (o.nodeIds && id !== null && !o.nodeIds.has(id))
            err(`备用节点 #${id} 不存在`, [...bp, j], i)
          const rid = /^relay:(\d+)$/.exec(b)
          if (o.relayIds && rid && !o.relayIds.has(Number(rid[1])))
            err(`备用中转机 #${rid[1]} 不存在`, [...bp, j], i)
        })
        backups = list
      }
    }
    if (raw.enabled !== undefined && typeof raw.enabled !== 'boolean' && !(strict && raw.enabled === null))
      err('enabled 只能是 true 或 false', [...at, 'enabled'], i)
    if (raw.note !== undefined && typeof raw.note !== 'string' && !(strict && raw.note === null))
      err('note 应为文字', [...at, 'note'], i)
    let stage: 'pre' | '' = ''
    if (strict && raw.stage !== undefined && raw.stage !== null) {
      if (o.scope !== 'global')
        warn('只有全局规则有 stage，这里会被忽略', [...at, 'stage'], i, true)
      else if (raw.stage === 'pre')
        stage = 'pre'
      else if (raw.stage !== '' && raw.stage !== 'post')
        err('stage 只能是 pre 或不写', [...at, 'stage'], i)
    }

    const m = raw.match
    const mp = [...at, 'match']
    if (!isObj(m)) {
      err('缺少 match 匹配条件', 'match' in raw ? mp : at, i)
      return
    }
    if (strict && Object.keys(m).length && Object.keys(m).every(k => k === 'invert')) {
      err('只有 invert 没有条件：至少要写一个匹配条件', [...mp, 'invert'], i, true)
      return
    }
    const decodeProblems: string[] = []
    const decoded = decodeMatchJson(m, decodeProblems)
    for (const p of decodeProblems) {
      const loc = locateMatchProblem(m, mp, p)
      err(p, loc.path, i, loc.onKey)
    }
    if (!decoded)
      return
    const checked = treeToMatch(matchToTree(decoded), { ruleSets: o.ruleSets })
    for (const p of checked.problems) {
      const loc = locateMatchProblem(m, mp, p)
      err(p, loc.path, i, loc.onKey)
    }
    if (!checked.match)
      return
    if (strict) {
      for (const w of ruleWarnings(checked.match, { context: o.scope!, gateway: o.gateway, proxy: o.proxy })) {
        if (w.level === 'error') {
          const loc = locateMatchProblem(m, mp, w.text.includes('ICMP') ? '"icmp"' : w.text)
          err(w.text, loc.path, i, loc.onKey)
        }
      }
    }
    rules.push({
      id: 0,
      enabled: raw.enabled === undefined || raw.enabled === null ? true : !!raw.enabled,
      match: checked.match,
      outbound: (typeof outbound === 'string' ? outbound : 'direct') as OutboundRef,
      ...(backups.length ? { backups: [...backups] } : {}),
      note: typeof raw.note === 'string' ? raw.note.trim() : '',
      ...(strict && o.scope === 'global' && stage === 'pre' ? { stage } : {}),
    })
  })
  return { rules: problems.some(p => p.severity === 'error') ? null : rules, problems }
}

/**
 * Parse the JSON editor text: an array of rules, or {"rules": [...]}.
 * `enabled` defaults to true, `note` to "". Reports problems as "#n: …" (1-based), the
 * same checks the form does (the server stays the authority, e.g. for regexes).
 * `nodeIds`, when given, is the set of existing node ids for `node:<id>` outbounds;
 * `relayIds` (v0.7) the same for `relay:<id>`; `ruleSets` (v0.9) the known rule-set names.
 * v0.9: every condition of COND_META, `invert` and nested `logical` are accepted.
 * v0.16: a thin wrapper over validateRulesValue.
 */
export function parseRulesJson(text: string, nodeIds?: ReadonlySet<number>, relayIds?: ReadonlySet<number>, ruleSets?: readonly string[]): JsonParseResult {
  if (!text.trim())
    return { rules: [], problems: [] }
  let data: unknown
  try {
    data = JSON.parse(text)
  }
  catch (e) {
    return { rules: [], problems: [`JSON 格式错误：${e instanceof Error ? e.message : String(e)}`] }
  }
  const r = validateRulesValue(data, { nodeIds, relayIds, ruleSets })
  const problems = r.problems
    .filter(p => p.severity === 'error')
    .map(p => (p.ruleIndex === null ? p.message : `#${p.ruleIndex + 1}: ${p.message}`))
  return { rules: problems.length ? [] : r.rules ?? [], problems }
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
  global: readonly Pick<Rule, 'outbound' | 'stage' | 'backups'>[] | null | undefined,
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
      // 备用节点 count too: the server refuses the delete for them as well.
      for (const ref of [r.outbound, ...(r.backups ?? [])]) {
        const id = nodeIdOf(ref)
        if (id !== null && id !== n.id)
          add(id, `节点 ${n.name} 的规则`)
      }
    }
  }
  for (const r of global ?? []) {
    for (const ref of [r.outbound, ...(r.backups ?? [])]) {
      const id = nodeIdOf(ref)
      if (id !== null)
        add(id, isPreRule(r) ? '前置全局规则' : '全局规则')
    }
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
    case 'profile':
      return `命中${r.source?.profilePrivate ? '这台设备专用的' : ''}规则方案「${r.source?.profileName || (r.source?.profileId ? `#${r.source.profileId}` : '?')}」的第 ${idx} 条规则${note}`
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
  // v0.16: 备用节点 count only when set, so snapshots of lists without them are unchanged
  return JSON.stringify(rules.map(r => r.backups?.length
    ? [r.enabled, r.outbound, r.note ?? '', canonicalMatch(r.match ?? {}), r.backups]
    : [r.enabled, r.outbound, r.note ?? '', canonicalMatch(r.match ?? {})]))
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
