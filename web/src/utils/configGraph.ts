// v0.19 配置拓扑 · 规则走向: pure helpers + deterministic layout for GET /api/config-graph.
// Three columns: 规则（按顺序） → 出口（分组 / 备用 / 节点） → 线路（中转 → 服务器 / 外部订阅 → 互联网 / 直连 / 拦截）.
// No Vue, no API calls (unit-tested with node:test in tests/configGraph.test.ts).
//
// Colour restraint (dataviz): an edge is one of three categories by where traffic ends up —
// 走代理 (accent) / 直连 (ok) / 拦截 (bad) — plus 备用 (dashed) and 不会生效 (grey dashed).
// No per-exit hue cycling: exits are told apart by their labels.

import type {
  ConfigGraphResponse,
  Finding,
  FindingSeverity,
  GraphDns,
  GraphExit,
  GraphExitKind,
  GraphRule,
  GraphRuleLayer,
  GraphSubject,
  GraphSubjectKey,
} from '../api/types.ts'
import { bezier, truncate } from './topology.ts'

// ---------------------------------------------------------------- subject (?subject=)

/** ?subject= value → key; anything else → null */
export function parseSubject(q: unknown): GraphSubjectKey | null {
  if (typeof q !== 'string')
    return null
  if (q === 'unknown')
    return 'unknown'
  const m = /^(device|profile):(\d+)$/.exec(q)
  return m && Number(m[2]) > 0 ? `${m[1] as 'device' | 'profile'}:${Number(m[2])}` : null
}

/** device:3 → device=3; unknown → unknown=1; profile:2 → profile=2 (GET /api/config-graph query) */
export function graphQuery(subject: GraphSubjectKey): string {
  if (subject === 'unknown')
    return 'unknown=1'
  const [kind, id] = subject.split(':')
  return `${kind}=${encodeURIComponent(id ?? '')}`
}

export function subjectKeyOf(s: Pick<GraphSubject, 'kind' | 'id'>): GraphSubjectKey | null {
  if (s.kind === 'unknown')
    return 'unknown'
  return s.id ? `${s.kind}:${s.id}` : null
}

// ---------------------------------------------------------------- wording

export const GRAPH_LAYER_LABEL: Readonly<Record<GraphRuleLayer, string>> = {
  pre: '前置全局规则',
  device: '设备规则',
  node: '节点规则',
  global: '全局规则',
  external: '外部订阅规则',
  profile: '方案规则',
  default: '默认出口',
  final: '兜底',
}

/** short tag on a rule row */
export const GRAPH_LAYER_TAG: Readonly<Record<GraphRuleLayer, string>> = {
  pre: '前置',
  device: '设备',
  node: '节点',
  global: '全局',
  external: '外部',
  profile: '方案',
  default: '默认',
  final: '兜底',
}

export const EXIT_KIND_LABEL: Readonly<Record<GraphExitKind, string>> = {
  direct: '直连',
  block: '拦截',
  node: '节点',
  relay: '中转',
  failover: '备用组',
  group: '分组',
  server: '服务器',
  ext: '外部订阅',
  builtin: '分组',
}

/** the three edge / legend categories (plus backup and dead, which are line styles) */
export type ExitTone = 'proxy' | 'direct' | 'block'

export function exitTone(kind: GraphExitKind): ExitTone {
  return kind === 'direct' ? 'direct' : kind === 'block' ? 'block' : 'proxy'
}

export function isGroupKind(kind: GraphExitKind): boolean {
  return kind === 'group' || kind === 'failover' || kind === 'builtin'
}

export const HEALTH_LABEL: Readonly<Record<GraphExit['health'], string>> = {
  ok: '正常',
  down: '连不上',
  disabled: '已停用',
  removed: '已删除',
  unknown: '',
}

export interface DnsChip {
  text: string
  /** leak = orange (DNS 泄露风险) */
  leak: boolean
  title: string
}

/** chip text per kind (neutral); a leak always reads 「DNS 泄露」 so it is not told by colour alone */
export const DNS_KIND_TEXT: Readonly<Record<GraphDns['kind'], string>> = {
  remote: 'DNS 远端',
  node: 'DNS 经节点',
  client: 'DNS 客户端',
  direct: 'DNS 本地',
}

export const DNS_LEAK_TEXT = 'DNS 泄露'

export function dnsChip(dns: GraphDns | undefined): DnsChip | null {
  if (!dns)
    return null
  const text = dns.leak ? DNS_LEAK_TEXT : (DNS_KIND_TEXT[dns.kind] ?? 'DNS 本地')
  const title = dns.leak ? `${dns.label}（有 DNS 泄露风险）` : dns.label
  return { text, leak: dns.leak, title }
}

/** one plain sentence about where this rule's domains are resolved */
export function dnsSentence(dns: GraphDns | undefined): string {
  if (!dns)
    return ''
  const where = dns.label || DNS_KIND_TEXT[dns.kind] || 'DNS'
  if (dns.leak) {
    return dns.kind === 'client'
      ? `域名解析：${where}。这些网站本该走代理，但客户端会先在本地查一遍域名，查询记录可能被运营商或国内 DNS 看到。`
      : `域名解析：${where}。这些网站本该走代理，域名却在本地查，查询记录可能被运营商看到，也可能拿到被污染的地址。`
  }
  if (dns.kind === 'remote')
    return `域名解析：${where}。由出口那边解析，本地看不到查了什么。`
  if (dns.kind === 'node')
    return `域名解析：${where}。查询经节点发出，不会泄露。`
  return `域名解析：${where}。`
}

const SEV_RANK: Readonly<Record<FindingSeverity, number>> = { danger: 3, warn: 2, info: 1 }

export const SEVERITY_LABEL: Readonly<Record<FindingSeverity, string>> = { danger: '危险', warn: '警告', info: '提示' }

export function maxSeverity(fs: readonly Pick<Finding, 'severity'>[]): FindingSeverity | null {
  let best: FindingSeverity | null = null
  for (const f of fs) {
    if (!best || SEV_RANK[f.severity] > SEV_RANK[best])
      best = f.severity
  }
  return best
}

/** findings about a rule: its own `findings` ids plus any finding whose rule refs point at its position */
export function findingsOfRule(g: Pick<ConfigGraphResponse, 'findings'>, r: Pick<GraphRule, 'n' | 'findings'>): Finding[] {
  const ids = new Set(r.findings ?? [])
  return (g.findings ?? []).filter(f => ids.has(f.id) || (f.rules ?? []).some(x => x.effective === r.n))
    .sort((a, b) => SEV_RANK[b.severity] - SEV_RANK[a.severity])
}

// ---------------------------------------------------------------- exits

/** a placeholder for a ref the server did not describe */
export function guessExit(ref: string): GraphExit {
  const kind: GraphExitKind = ref === 'direct'
    ? 'direct'
    : ref === 'block' || ref === 'drop'
      ? 'block'
      : ref === 'proxy' || ref === 'auto'
        ? 'builtin'
        : /^(node|relay|group|server|ext):/.test(ref)
          ? ref.split(':')[0] as GraphExitKind
          : 'failover'
  const label = kind === 'direct' ? '直连' : kind === 'block' ? '拦截' : ref === 'proxy' ? '节点选择' : ref === 'auto' ? '自动选择' : ref
  return { ref, kind, label, members: [], chain: [], health: kind === 'direct' || kind === 'block' || kind === 'builtin' ? 'ok' : 'unknown' }
}

export type ExitIndex = ReadonlyMap<string, GraphExit>

export function indexExits(g: Pick<ConfigGraphResponse, 'exits'>): Map<string, GraphExit> {
  return new Map((g.exits ?? []).map(e => [e.ref, e]))
}

export function exitOf(idx: ExitIndex, ref: string): GraphExit {
  return idx.get(ref) ?? guessExit(ref)
}

export function exitLabel(idx: ExitIndex, ref: string): string {
  return exitOf(idx, ref).label || ref
}

/**
 * Concrete exits behind a ref: groups / failover / builtins expand to their members (recursively,
 * cycle-safe, first occurrence wins); anything else is itself. An empty group behaves as 直连,
 * unless it adds members by name (`auto`): then the group itself is the leaf.
 */
export function leavesOf(idx: ExitIndex, ref: string, seen: Set<string> = new Set()): GraphExit[] {
  if (seen.has(ref))
    return []
  seen.add(ref)
  const e = exitOf(idx, ref)
  if (!isGroupKind(e.kind))
    return [e]
  const members = e.members ?? []
  if (!members.length) {
    if (e.auto)
      return [e]
    return seen.size === 1 ? [exitOf(idx, 'direct')] : []
  }
  const out: GraphExit[] = []
  for (const m of members) {
    for (const l of leavesOf(idx, m, seen)) {
      if (!out.some(o => o.ref === l.ref))
        out.push(l)
    }
  }
  return out
}

export interface LineInfo {
  /** 'line:direct' | 'line:block' | 'line:<ref>' */
  key: string
  /** box text: the last hop before the internet */
  label: string
  /** the whole route, 「中转 A → 服务器 B → 互联网」 */
  route: string
  tone: ExitTone
}

/** where a concrete exit really goes (column 3) */
export function lineOf(idx: ExitIndex, e: GraphExit): LineInfo {
  if (e.kind === 'direct')
    return { key: 'line:direct', label: '直连', route: '不经过代理，直接上网', tone: 'direct' }
  if (e.kind === 'block')
    return { key: 'line:block', label: '拦截', route: '请求直接被拒绝', tone: 'block' }
  const hops = (e.chain ?? []).map(r => `中转 ${exitLabel(idx, r)}`)
  const last = e.server
    ? `服务器 ${e.server.name}`
    : e.extSub
      ? `外部订阅 ${e.extSub.name}`
      : e.kind === 'relay'
        ? `中转 ${e.label}`
        : `${EXIT_KIND_LABEL[e.kind]} ${e.label}`
  return { key: `line:${e.ref}`, label: last, route: [...hops, last, '互联网'].join(' → '), tone: 'proxy' }
}

/**
 * A rule with 备用节点 points at a failover exit (`failover:<members>`) whose members are the
 * primary plus the backups; its `backups` list the same refs again. Those are already drawn through
 * the failover box, so they get no box / edge of their own from that rule.
 */
export function coveredBackup(idx: ExitIndex, r: Pick<GraphRule, 'exit'>, b: string): boolean {
  const e = exitOf(idx, r.exit)
  return e.kind === 'failover' && (e.members ?? []).includes(b)
}

// ---------------------------------------------------------------- sentences

/** 「访问 openai.com 时，走「美国节点」；它不可用时改走「日本节点」」 */
export function ruleSentence(idx: ExitIndex, r: Pick<GraphRule, 'layer' | 'summary' | 'exit' | 'backups'>): string {
  const exit = exitOf(idx, r.exit)
  const lead = r.layer === 'default' || r.layer === 'final'
    ? '上面的规则都没命中时'
    : (r.summary || '命中这条规则时').replace(/[，,]$/, '')
  // a failover exit: the first member is the primary, the rest are the backups
  const fo = exit.kind === 'failover' && (exit.members ?? []).length > 0 ? exit.members! : null
  const main = fo ? exitOf(idx, fo[0]!) : exit
  const verb = main.kind === 'block' ? '拦截' : main.kind === 'direct' ? '直连上网' : `走「${main.label}」`
  let s = `${lead}，${verb}`
  const backupRefs = fo ? fo.slice(1) : (r.backups ?? [])
  const backups = backupRefs.map(b => `「${exitLabel(idx, b)}」`)
  if (backups.length)
    s += `；它不可用时依次改走${backups.join('、')}`
  return `${s}。`
}

// ---------------------------------------------------------------- jump links

/** a route location (router-agnostic so it stays testable): the server's path, or a named route */
export type GraphTo = string | { name: string, params?: Record<string, string | number>, query?: Record<string, string> }

export interface GraphLink {
  to: GraphTo
  /** link text */
  text: string
}

function linkText(s: GraphSubject, layer: GraphRuleLayer): string {
  switch (layer) {
    case 'pre':
    case 'global':
      return '去全局规则里修改'
    case 'device':
      return '去设备规则里修改'
    case 'node':
      return '去节点规则里修改'
    case 'external':
      return '去看外部订阅'
    case 'default':
      return s.kind === 'unknown' ? '去旁路由设置里修改' : '去改默认出口'
  }
  return '去规则方案里修改'
}

/**
 * Where to edit a rule (or the default exit) of this subject: the server's `link` (it knows the
 * node behind a node rule), else a guess from the layer.
 */
export function ruleEditLink(g: Pick<ConfigGraphResponse, 'subject'>, r: Pick<GraphRule, 'layer' | 'ruleId' | 'link'>): GraphLink | null {
  const s = g.subject
  if (r.link && /^\/(?!\/)/.test(r.link))
    return { to: r.link, text: linkText(s, r.layer) }
  const ruleQ: Record<string, string> = r.ruleId ? { rule: String(r.ruleId) } : {}
  const text = linkText(s, r.layer)
  if (r.layer === 'pre' || r.layer === 'global')
    return { to: { name: 'rules', query: ruleQ }, text }
  if (r.layer === 'external')
    return { to: '/subscriptions?tab=external', text }
  if (s.kind === 'device' && s.id) {
    if (r.layer === 'device')
      return { to: { name: 'device', params: { id: s.id }, query: { tab: 'rules', ...ruleQ } }, text }
    if (r.layer === 'default')
      return { to: { name: 'device', params: { id: s.id }, query: { tab: 'rules' } }, text }
    return null // a node rule without the server's link: which node is unknown
  }
  if (s.kind === 'unknown')
    return r.layer === 'default' ? { to: { name: 'gateway', query: { tab: 'devices' } }, text } : null // v0.35: 陌生设备的出口 is on 接入设备
  if (s.kind === 'profile' && s.id)
    return { to: { name: 'rule-profile', params: { id: s.id }, query: ruleQ }, text }
  return null
}

// ---------------------------------------------------------------- layout (desktop SVG)

export const CG_COL = {
  rule: { x: 0, w: 320 },
  exit: { x: 380, w: 180 },
  line: { x: 620, w: 200 },
} as const
export const CG_PAD = 16
export const CG_HEAD = 28
export const CG_RULE_H = 40
export const CG_RULE_GAP = 6
export const CG_BOX_H = 44
export const CG_BOX_GAP = 10
/** a group with more concrete exits than this shows the rest as one 「另有 N 条」 box */
export const CG_MAX_LEAVES = 6

export type CgFocus = { rule: number } | { exit: string } | null

export interface CgRuleBox {
  id: string
  n: number
  x: number
  y: number
  w: number
  h: number
  label: string
  title: string
  tag: string
  dns: DnsChip | null
  severity: FindingSeverity | null
  dead: boolean
  dim: boolean
  active: boolean
  rule: GraphRule
}

export interface CgExitBox {
  id: string
  ref: string
  x: number
  y: number
  w: number
  h: number
  label: string
  title: string
  sub: string
  kind: GraphExitKind
  tone: ExitTone
  /** down / removed / disabled exits are dashed */
  health: GraphExit['health']
  dim: boolean
  active: boolean
}

export interface CgLineBox {
  id: string
  x: number
  y: number
  w: number
  h: number
  label: string
  title: string
  sub: string
  tone: ExitTone
  dim: boolean
  /** 「另有 N 条线路」 */
  more: boolean
}

export type CgEdgeTone = ExitTone | 'backup' | 'dead'

export interface CgEdge {
  id: string
  from: string
  to: string
  d: string
  tone: CgEdgeTone
  dim: boolean
  /** on the focused path (drawn last, thicker) */
  hot: boolean
}

export interface CgLayout {
  width: number
  height: number
  heads: { x: number, text: string }[]
  rules: CgRuleBox[]
  exits: CgExitBox[]
  lines: CgLineBox[]
  edges: CgEdge[]
}

/** Stack boxes in order, each as close to its desired centre as the box above allows (never overlapping). */
function placeColumn(desired: number[], h: number, gap: number, top: number): number[] {
  const ys: number[] = []
  let next = top
  for (const want of desired) {
    const y = Math.max(next, Math.round(want - h / 2))
    ys.push(y)
    next = y + h + gap
  }
  return ys
}

const mean = (xs: number[]) => xs.reduce((a, b) => a + b, 0) / xs.length

/** CJK and other wide characters count 2, the rest 1 (as in topology.truncate) */
function width(s: string): number {
  let w = 0
  for (const ch of s) w += (ch.codePointAt(0) ?? 0) >= 0x2E80 ? 2 : 1
  return w
}

/**
 * Cut to `max` CJK widths keeping the tail (head + "…" + the last ~6 units), so a 「（端口 443）」
 * or a geoip:cn / geoip:telegram ending stays visible.
 */
export function truncateMiddle(s: string, max: number): string {
  const budget = max * 2
  if (width(s) <= budget)
    return s
  const chars = [...s]
  let tail = ''
  let tw = 0
  for (let i = chars.length - 1; i >= 0; i--) {
    const cw = width(chars[i]!)
    if (tw + cw > 6)
      break
    tail = chars[i]! + tail
    tw += cw
  }
  let head = ''
  let hw = 0
  for (const ch of chars) {
    const cw = width(ch)
    if (hw + cw > budget - 1 - tw)
      break
    head += ch
    hw += cw
  }
  return `${head}…${tail}`
}

/** canvas text of a rule summary: the boilerplate (「访问 」「目标 IP 属于 」「 里的网站」「时」) dropped */
export function compactRuleLabel(summary: string): string {
  const s = summary.replace(/^(?:访问|目标 IP 属于)\s*/, '').replace(/(?:\s*里的网站)?\s*时$/, '').trim()
  return s || summary
}

export function layoutConfigGraph(g: ConfigGraphResponse, opts: { focus?: CgFocus } = {}): CgLayout {
  const idx = indexExits(g)
  const rules = g.rules ?? []
  const focus = opts.focus ?? null
  const top = CG_PAD + CG_HEAD

  // ---- column 1: rules, in order
  const ruleY = new Map<number, number>()
  const ruleBoxes: CgRuleBox[] = rules.map((r, i) => {
    const y = top + i * (CG_RULE_H + CG_RULE_GAP)
    ruleY.set(r.n, y + CG_RULE_H / 2)
    const fs = findingsOfRule(g, r)
    const label = r.layer === 'default' || r.layer === 'final' ? '其余流量' : (r.summary || `第 ${r.n} 条`)
    // text area ≈ 12 CJK widths next to a DNS chip, 16 without one
    const short = r.layer === 'default' || r.layer === 'final' ? label : compactRuleLabel(label)
    return {
      id: `rule:${r.n}`,
      n: r.n,
      x: CG_PAD + CG_COL.rule.x,
      y,
      w: CG_COL.rule.w,
      h: CG_RULE_H,
      label: truncateMiddle(short, r.dns ? 12 : 16),
      title: `${r.n}. ${GRAPH_LAYER_LABEL[r.layer]}：${label}`,
      tag: GRAPH_LAYER_TAG[r.layer],
      dns: dnsChip(r.dns),
      severity: maxSeverity(fs),
      dead: r.dead,
      dim: false,
      active: false,
      rule: r,
    }
  })

  // ---- column 2: exits referenced by rules (primary before backups, by first use)
  const exitRefs: string[] = []
  const exitUsers = new Map<string, number[]>()
  const use = (ref: string, n: number) => {
    if (!exitUsers.has(ref)) {
      exitUsers.set(ref, [])
      exitRefs.push(ref)
    }
    exitUsers.get(ref)!.push(n)
  }
  for (const r of rules) {
    use(r.exit, r.n)
    for (const b of r.backups ?? []) {
      if (!coveredBackup(idx, r, b))
        use(b, r.n)
    }
  }
  const exitYs = placeColumn(exitRefs.map(ref => mean(exitUsers.get(ref)!.map(n => ruleY.get(n)!))), CG_BOX_H, CG_BOX_GAP, top)
  const exitY = new Map<string, number>()
  const exitBoxes: CgExitBox[] = exitRefs.map((ref, i) => {
    const e = exitOf(idx, ref)
    exitY.set(ref, exitYs[i]! + CG_BOX_H / 2)
    const health = HEALTH_LABEL[e.health]
    const kindText = EXIT_KIND_LABEL[e.kind]
    const sub = [kindText !== e.label ? kindText : '', health && e.health !== 'ok' ? health : '', e.latencyMs ? `${e.latencyMs} ms` : '']
      .filter(Boolean).join(' · ')
    return {
      id: `exit:${ref}`,
      ref,
      x: CG_PAD + CG_COL.exit.x,
      y: exitYs[i]!,
      w: CG_COL.exit.w,
      h: CG_BOX_H,
      label: truncate(e.label || ref, 11),
      title: [e.label || ref, sub, e.detail ?? ''].filter(Boolean).join('，'),
      sub,
      kind: e.kind,
      tone: exitTone(e.kind),
      health: e.health,
      dim: false,
      active: false,
    }
  })

  // ---- column 3: lines (concrete exits → internet / 直连 / 拦截)
  interface LineSeed { info: LineInfo, from: { exit: string, backup: boolean }[], more: number }
  const lineSeeds = new Map<string, LineSeed>()
  const exitLines = new Map<string, string[]>()
  for (const ref of exitRefs) {
    const e = exitOf(idx, ref)
    const leaves = leavesOf(idx, ref)
    const shown = leaves.slice(0, CG_MAX_LEAVES)
    const keys: string[] = []
    shown.forEach((leaf, i) => {
      const info = lineOf(idx, leaf)
      let seed = lineSeeds.get(info.key)
      if (!seed) {
        seed = { info, from: [], more: 0 }
        lineSeeds.set(info.key, seed)
      }
      // failover: the first member is the primary, the rest are 备用
      seed.from.push({ exit: ref, backup: e.kind === 'failover' && i > 0 })
      keys.push(info.key)
    })
    if (leaves.length > shown.length) {
      const key = `line:more:${ref}`
      const rest = leaves.length - shown.length
      lineSeeds.set(key, {
        info: { key, label: `另有 ${rest} 条线路`, route: leaves.slice(CG_MAX_LEAVES).map(l => l.label).join('、'), tone: 'proxy' },
        from: [{ exit: ref, backup: e.kind === 'failover' }],
        more: rest,
      })
      keys.push(key)
    }
    exitLines.set(ref, keys)
  }
  const lineKeys = [...lineSeeds.keys()]
  const lineYs = placeColumn(lineKeys.map(k => mean(lineSeeds.get(k)!.from.map(f => exitY.get(f.exit)!))), CG_BOX_H, CG_BOX_GAP, top)
  const lineY = new Map<string, number>()
  const lineBoxes: CgLineBox[] = lineKeys.map((k, i) => {
    const s = lineSeeds.get(k)!
    lineY.set(k, lineYs[i]! + CG_BOX_H / 2)
    const sub = s.more ? '' : s.info.tone === 'proxy' ? '→ 互联网' : s.info.route
    return {
      id: k,
      x: CG_PAD + CG_COL.line.x,
      y: lineYs[i]!,
      w: CG_COL.line.w,
      h: CG_BOX_H,
      label: truncate(s.info.label, 12),
      title: s.more ? `${s.info.label}：${s.info.route}` : s.info.route,
      sub,
      tone: s.info.tone,
      dim: false,
      more: s.more > 0,
    }
  })

  // ---- edges
  const edges: CgEdge[] = []
  const rx = CG_PAD + CG_COL.rule.x + CG_COL.rule.w
  const ex1 = CG_PAD + CG_COL.exit.x
  const ex2 = ex1 + CG_COL.exit.w
  const lx = CG_PAD + CG_COL.line.x
  for (const r of rules) {
    const y1 = ruleY.get(r.n)!
    const primary = exitOf(idx, r.exit)
    edges.push({
      id: `e:${r.n}:${r.exit}`,
      from: `rule:${r.n}`,
      to: `exit:${r.exit}`,
      d: bezier(rx, y1, ex1, exitY.get(r.exit)!),
      tone: r.dead ? 'dead' : exitTone(primary.kind),
      dim: false,
      hot: false,
    })
    for (const b of r.backups ?? []) {
      if (b === r.exit || coveredBackup(idx, r, b))
        continue
      edges.push({
        id: `e:${r.n}:${b}:backup`,
        from: `rule:${r.n}`,
        to: `exit:${b}`,
        d: bezier(rx, y1, ex1, exitY.get(b)!),
        tone: r.dead ? 'dead' : 'backup',
        dim: false,
        hot: false,
      })
    }
  }
  for (const [k, s] of lineSeeds) {
    for (const f of s.from) {
      edges.push({
        id: `e:${f.exit}:${k}`,
        from: `exit:${f.exit}`,
        to: k,
        d: bezier(ex2, exitY.get(f.exit)!, lx, lineY.get(k)!),
        tone: f.backup ? 'backup' : s.info.tone,
        dim: false,
        hot: false,
      })
    }
  }

  // ---- focus: dim everything off the path
  if (focus) {
    const hotRules = new Set<number>()
    const hotExits = new Set<string>()
    if ('rule' in focus) {
      const r = rules.find(x => x.n === focus.rule)
      if (r) {
        hotRules.add(r.n)
        hotExits.add(r.exit)
        for (const b of r.backups ?? []) {
          if (!coveredBackup(idx, r, b))
            hotExits.add(b)
        }
      }
    }
    else {
      hotExits.add(focus.exit)
      for (const n of exitUsers.get(focus.exit) ?? []) hotRules.add(n)
    }
    const hotLines = new Set<string>()
    for (const ex of hotExits) {
      for (const k of exitLines.get(ex) ?? []) hotLines.add(k)
    }
    if (hotRules.size || hotExits.size) {
      for (const b of ruleBoxes) {
        b.dim = !hotRules.has(b.n)
        b.active = 'rule' in focus && focus.rule === b.n
      }
      for (const b of exitBoxes) {
        b.dim = !hotExits.has(b.ref)
        b.active = 'exit' in focus && focus.exit === b.ref
      }
      for (const b of lineBoxes) b.dim = !hotLines.has(b.id)
      for (const e of edges) {
        const fromRule = e.from.startsWith('rule:')
        const on = fromRule
          ? hotRules.has(Number(e.from.slice(5))) && hotExits.has(e.to.slice(5))
          : hotExits.has(e.from.slice(5)) && hotLines.has(e.to)
        e.dim = !on
        e.hot = on
      }
      // hot edges last so they draw on top
      edges.sort((a, b) => Number(a.hot) - Number(b.hot))
    }
  }

  const bottom = (bs: { y: number, h: number }[]) => bs.reduce((m, b) => Math.max(m, b.y + b.h), top)
  return {
    width: CG_PAD * 2 + CG_COL.line.x + CG_COL.line.w,
    height: Math.max(bottom(ruleBoxes), bottom(exitBoxes), bottom(lineBoxes)) + CG_PAD,
    heads: [
      { x: CG_PAD + CG_COL.rule.x, text: '规则（按顺序）' },
      { x: CG_PAD + CG_COL.exit.x, text: '出口（分组 / 备用 / 节点）' },
      { x: CG_PAD + CG_COL.line.x, text: '线路' },
    ],
    rules: ruleBoxes,
    exits: exitBoxes,
    lines: lineBoxes,
    edges,
  }
}

// ---------------------------------------------------------------- phone list

export interface CgListGroup {
  ref: string
  exit: GraphExit
  /** 「中转 A → 服务器 B → 互联网」, or 「3 条线路」 for a group */
  route: string
  rules: GraphRule[]
}

/** phone view: rules grouped by their (primary) exit, groups in order of first use */
export function groupRulesByExit(g: Pick<ConfigGraphResponse, 'rules' | 'exits'>): CgListGroup[] {
  const idx = indexExits(g)
  const out: CgListGroup[] = []
  for (const r of g.rules ?? []) {
    let grp = out.find(x => x.ref === r.exit)
    if (!grp) {
      const exit = exitOf(idx, r.exit)
      const leaves = leavesOf(idx, r.exit)
      const route = isGroupKind(exit.kind)
        ? leaves.length === 1 ? lineOf(idx, leaves[0]!).route : `${leaves.length} 条线路`
        : lineOf(idx, exit).route
      grp = { ref: r.exit, exit, route, rules: [] }
      out.push(grp)
    }
    grp.rules.push(r)
  }
  return out
}

/** counts for the summary line above the graph */
export function graphStats(g: Pick<ConfigGraphResponse, 'rules'>): { rules: number, dead: number, leaks: number } {
  const rs = g.rules ?? []
  return { rules: rs.length, dead: rs.filter(r => r.dead).length, leaks: rs.filter(r => r.dns?.leak).length }
}
