// 模拟请求 (v0.11): left-to-right flow diagram of simulated requests.
// target → device/inbound → deciding rule → outbound → [relay] → [exit].
// Pure: no Vue, no API calls (unit-tested with node:test in tests/simFlow.test.ts).
//
// Boxes shared by several targets (same rule, same node …) are drawn once;
// every target keeps its own coloured path, slightly offset inside shared
// boxes so parallel paths stay visible. Colour slot = target index (fixed
// order, never cycled: the API caps targets at SIM_SLOTS).

import type { ExplainLayer, OutboundRef, SimResult, SimVia } from '../api/types.ts'
import { LAYER_META } from './layers.ts'

export const SIM_SLOTS = 8

export type SimCol = 'target' | 'entry' | 'rule' | 'outbound' | 'relay' | 'exit'

export type SimTone = 'plain' | 'ok' | 'bad' | 'warn'

export interface SimBox {
  id: string
  col: SimCol
  x: number
  y: number
  w: number
  h: number
  label: string
  sub: string
  tone: SimTone
  /** target indices passing through */
  targets: number[]
  /** full text for <title> / aria-label */
  title: string
}

export interface SimPath {
  target: number
  /** colour slot 0..SIM_SLOTS-1 */
  slot: number
  d: string
  /** the verdict skipped rules it could not decide */
  uncertain: boolean
  /** ends at a block / drop outbound */
  blocked: boolean
  boxes: string[]
}

export interface SimFlow {
  width: number
  height: number
  cols: { col: SimCol, x: number, w: number, title: string }[]
  boxes: SimBox[]
  paths: SimPath[]
}

export interface SimLookup {
  outboundLabel: (ref: string) => string
  node: (id: number) => { name: string, server: string, protocol: string, serverName?: string } | undefined
  relay: (id: number) => { name: string, host: string } | undefined
}

const COL_W: Readonly<Record<SimCol, number>> = { target: 170, entry: 140, rule: 184, outbound: 164, relay: 140, exit: 164 }
const COL_TITLE: Readonly<Record<SimCol, string>> = {
  target: '请求',
  entry: '从哪进来',
  rule: '命中的规则',
  outbound: '出口',
  relay: '经过中转',
  exit: '最后从哪出去',
}
export const SIM_GAP_X = 48
export const SIM_ROW_H = 46
export const SIM_ROW_GAP = 12
export const SIM_PAD = 12
/** header row with the column titles */
export const SIM_HEAD = 28

/** rough text width: CJK ≈ 13 px, other ≈ 7.2 px at 13 px font */
export function textWidth(s: string): number {
  let w = 0
  for (const ch of s)
    w += /[⺀-鿿豈-﫿＀-￯]/.test(ch) ? 13 : 7.2
  return w
}

/** truncate s with … to fit maxPx */
export function fitText(s: string, maxPx: number): string {
  if (textWidth(s) <= maxPx)
    return s
  let out = ''
  for (const ch of s) {
    if (textWidth(`${out + ch}…`) > maxPx)
      break
    out += ch
  }
  return `${out}…`
}

export function refNodeId(ref: string): number | null {
  const m = /^node:(\d+)$/.exec(ref)
  return m ? Number(m[1]) : null
}
export function refRelayIdOf(ref: string): number | null {
  const m = /^relay:(\d+)$/.exec(ref)
  return m ? Number(m[1]) : null
}

export function isBlockRef(ref: OutboundRef | string): boolean {
  return ref === 'block' || ref === 'drop'
}

/** the "why" part of an explain reason: after the first "：", before the first "；" */
export function reasonWhy(reason: string): string {
  const head = reason.split('；')[0] ?? ''
  const i = head.indexOf('：')
  let why = (i >= 0 ? head.slice(i + 1) : head).trim()
  // the server's ipOnlyNote is a general remark, not part of the hit
  const j = why.indexOf('（目标为域名，前面规则中的 IP 段')
  if (j >= 0)
    why = why.slice(0, j)
  return why
}

/** true when the verdict skipped rules it could not decide offline */
export function isUncertain(r: Pick<SimResult, 'uncertainEffective' | 'dnsError'>): boolean {
  return (r.uncertainEffective?.length ?? 0) > 0 || !!r.dnsError
}

export function targetLabel(r: Pick<SimResult, 'host' | 'port' | 'target'>): string {
  const host = r.host || r.target
  return r.port && r.port !== 443 ? `${host.includes(':') ? `[${host}]` : host}:${r.port}` : host
}

function ruleBox(r: SimResult): { id: string, label: string, sub: string, title: string } {
  const layer: ExplainLayer = r.layer ?? (r.ruleIndex >= 0 ? 'device' : 'default')
  if (layer === 'default')
    return { id: 'rule:default', label: '默认出口', sub: '没有规则命中', title: '没有规则命中，使用设备的默认出口' }
  if (layer === 'builtin') {
    const short = (r.reason.split('：')[0] ?? r.reason).trim()
    return { id: `rule:builtin:${short}`, label: '内置规则', sub: short, title: r.reason }
  }
  const n = (r.layerIndex ?? r.ruleIndex) + 1
  const owner = layer === 'node' && r.source?.nodeName
    ? `「${r.source.nodeName}」`
    : layer === 'profile' && r.source?.profileName
      ? `${r.source.profilePrivate ? '（专用）' : ''}「${r.source.profileName}」`
      : layer === 'external' && r.source?.extSubName ? `「${r.source.extSubName}」` : ''
  const why = r.note || r.why || reasonWhy(r.reason)
  return {
    id: `rule:${r.effectiveIndex ?? `${layer}:${n}`}`,
    label: `${LAYER_META[layer].name}${owner} #${n}`,
    sub: why,
    title: `${LAYER_META[layer].name}${owner} 第 ${n} 条：${why}`,
  }
}

function outboundSub(ref: string, look: SimLookup): string {
  if (ref === 'direct')
    return '不走代理'
  if (ref === 'block')
    return '禁止访问'
  if (ref === 'drop')
    return '静默丢弃'
  const rid = refRelayIdOf(ref)
  if (rid !== null)
    return '直接从中转机出去'
  const nid = refNodeId(ref)
  const n = nid !== null ? look.node(nid) : undefined
  return n ? n.protocol : '节点已删除'
}

function exitBox(r: SimResult, look: SimLookup): { id: string, label: string, sub: string } | null {
  const ref = r.outbound
  if (isBlockRef(ref))
    return null
  if (ref === 'direct')
    return { id: 'exit:direct', label: '本机网络', sub: '直接访问目标网站' }
  const rid = refRelayIdOf(ref)
  if (rid !== null) {
    const rl = look.relay(rid)
    return { id: `exit:relay:${rid}`, label: rl?.host || `中转机 #${rid}`, sub: rl?.name ?? '' }
  }
  const nid = refNodeId(ref)
  if (nid === null)
    return null
  const n = look.node(nid)
  if (!n)
    return null
  if (n.serverName)
    return { id: `exit:server:${n.serverName}`, label: n.serverName, sub: n.server }
  return { id: `exit:host:${n.server}`, label: n.server, sub: '节点服务器' }
}

/** Lay out the simulated requests. `deviceName` / `via` label the entry box. */
export function layoutSimFlow(results: readonly SimResult[], deviceName: string, via: SimVia, look: SimLookup): SimFlow {
  const hasRelay = results.some(r => r.relayId && refRelayIdOf(r.outbound) === null && !isBlockRef(r.outbound))
  const hasExit = results.some(r => !isBlockRef(r.outbound))
  const order: SimCol[] = ['target', 'entry', 'rule', 'outbound']
  if (hasRelay)
    order.push('relay')
  if (hasExit)
    order.push('exit')

  const cols: SimFlow['cols'] = []
  let x = SIM_PAD
  for (const c of order) {
    cols.push({ col: c, x, w: COL_W[c], title: COL_TITLE[c] })
    x += COL_W[c] + SIM_GAP_X
  }
  const width = x - SIM_GAP_X + SIM_PAD
  const colOf = (c: SimCol) => cols.find(k => k.col === c)!

  // boxes per column in first-appearance order
  const byCol = new Map<SimCol, SimBox[]>()
  const byId = new Map<string, SimBox>()
  function box(col: SimCol, id: string, label: string, sub: string, tone: SimTone, target: number, title?: string): string {
    let b = byId.get(id)
    if (!b) {
      const c = colOf(col)
      b = { id, col, x: c.x, y: 0, w: c.w, h: SIM_ROW_H, label: fitText(label, c.w - 20), sub: fitText(sub, c.w - 20), tone, targets: [], title: title ?? (sub ? `${label}：${sub}` : label) }
      byId.set(id, b)
      const list = byCol.get(col) ?? []
      list.push(b)
      byCol.set(col, list)
    }
    else if (tone === 'warn' && b.tone === 'plain') {
      b.tone = 'warn'
    }
    if (!b.targets.includes(target))
      b.targets.push(target)
    return id
  }

  const seqs: string[][] = []
  // a rule box shared by targets that matched different conditions (e.g.
  // two suffixes of one rule) must not show the first target's detail
  const ruleSubs = new Map<string, Set<string>>()
  results.forEach((r, i) => {
    const seq: string[] = []
    const unc = isUncertain(r)
    const outLabel = look.outboundLabel(r.outbound)
    seq.push(box('target', `t:${i}`, targetLabel(r), `→ ${outLabel}`, unc ? 'warn' : 'plain', i, `${r.target} → ${outLabel}`))
    seq.push(box('entry', 'entry', deviceName, via === 'gateway' ? '旁路由' : '代理端口', 'plain', i))
    const rb = ruleBox(r)
    seq.push(box('rule', rb.id, rb.label, rb.sub, 'plain', i, rb.title))
    const subs = ruleSubs.get(rb.id) ?? new Set<string>()
    subs.add(rb.sub)
    ruleSubs.set(rb.id, subs)
    const blocked = isBlockRef(r.outbound)
    // v0.16 备用节点: own box per (exit, backups) list, sub 「备用：B、C」
    const backups = blocked || r.outbound === 'direct' ? [] : (r.backups ?? [])
    if (backups.length) {
      const names = `备用：${backups.map(b => look.outboundLabel(b)).join('、')}`
      seq.push(box('outbound', `out:${r.outbound}|${backups.join(',')}`, outLabel, names, 'plain', i, `${outLabel}：${outboundSub(r.outbound, look)}；${names}（主节点不可用时按顺序切换）`))
    }
    else {
      seq.push(box('outbound', `out:${r.outbound}`, outLabel, outboundSub(r.outbound, look), blocked ? 'bad' : r.outbound === 'direct' ? 'ok' : 'plain', i))
    }
    if (hasRelay && r.relayId && refRelayIdOf(r.outbound) === null && !blocked) {
      const rl = look.relay(r.relayId)
      seq.push(box('relay', `relay:${r.relayId}`, rl?.name ?? `中转机 #${r.relayId}`, '中转机', 'plain', i))
    }
    const ex = exitBox(r, look)
    if (ex)
      seq.push(box('exit', ex.id, ex.label, ex.sub, 'plain', i))
    seqs.push(seq)
  })

  for (const [id, subs] of ruleSubs) {
    const b = byId.get(id)!
    if (subs.size > 1) {
      b.sub = `${b.targets.length} 个网址命中`
      b.title = `${b.label}：${[...subs].join('；')}`
    }
  }

  // vertical placement: each column centred against the tallest
  const maxRows = Math.max(1, ...[...byCol.values()].map(l => l.length))
  const pitch = SIM_ROW_H + SIM_ROW_GAP
  for (const list of byCol.values()) {
    const top = SIM_HEAD + SIM_PAD + (maxRows - list.length) * pitch / 2
    list.forEach((b, k) => {
      b.y = top + k * pitch
    })
  }
  const height = SIM_HEAD + SIM_PAD * 2 + maxRows * pitch - SIM_ROW_GAP

  // paths: offset inside shared boxes so parallel paths stay apart
  const yIn = (b: SimBox, target: number) => {
    const n = b.targets.length
    const k = b.targets.indexOf(target)
    const step = Math.min(5, (b.h - 12) / Math.max(1, n - 1))
    return b.y + b.h / 2 + (k - (n - 1) / 2) * (n > 1 ? step : 0)
  }
  const paths: SimPath[] = seqs.map((seq, i) => {
    let d = ''
    for (let k = 0; k + 1 < seq.length; k++) {
      const a = byId.get(seq[k]!)!
      const b = byId.get(seq[k + 1]!)!
      const x1 = a.x + a.w
      const y1 = yIn(a, i)
      const x2 = b.x
      const y2 = yIn(b, i)
      const mx = (x1 + x2) / 2
      d += `${d ? ' ' : ''}M${x1},${y1} C${mx},${y1} ${mx},${y2} ${x2},${y2}`
    }
    const r = results[i]!
    return { target: i, slot: i % SIM_SLOTS, d, uncertain: isUncertain(r), blocked: isBlockRef(r.outbound), boxes: seq }
  })

  return { width, height, cols, boxes: [...byId.values()], paths }
}

/** Split user input into targets: newlines, commas, spaces; de-duplicated, at most SIM_SLOTS. */
export function splitTargets(text: string): { targets: string[], dropped: number } {
  const seen = new Set<string>()
  const all: string[] = []
  for (const raw of text.split(/[\s,，、;；]+/)) {
    const t = raw.trim()
    if (!t || seen.has(t.toLowerCase()))
      continue
    seen.add(t.toLowerCase())
    all.push(t)
  }
  return { targets: all.slice(0, SIM_SLOTS), dropped: Math.max(0, all.length - SIM_SLOTS) }
}
