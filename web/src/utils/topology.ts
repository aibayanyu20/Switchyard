// Routing topology (路由拓扑): deterministic column layout for GET /api/topology.
// Pure: no Vue, no API calls (unit-tested with node:test in tests/topology.test.ts).
//
// Columns, left to right: clients → inbounds → rule layers → [relays] → outbounds → internet.
// v0.7: the relay column only exists when some relay carries chained nodes; without it the
// layout is identical to v0.6.
// Nothing is re-sorted here: the server already returns clients and outbounds in display
// order, so a poll never moves a box.

import type {
  OutboundRef,
  TopoClient,
  TopoClientMode,
  TopoFlow,
  TopologyResponse,
  TopoOutbound,
  TopoRelay,
  TopoRouteLayer,
  TopoStats,
  TopoVia,
} from '../api/types.ts'
import { formatBytes } from './gateway.ts'
import { LAYER_META } from './layers.ts'
import { relayStatusMeta } from './relay.ts'

export type TopoCol = 'client' | 'inbound' | 'layer' | 'relay' | 'outbound' | 'internet'

/** v0.6 columns (no relay column) */
export const COL: Readonly<Record<Exclude<TopoCol, 'relay'>, { x: number, w: number }>> = {
  client: { x: 0, w: 200 },
  inbound: { x: 270, w: 150 },
  layer: { x: 490, w: 140 },
  outbound: { x: 700, w: 200 },
  internet: { x: 970, w: 100 },
}

/** v0.7 columns with the narrow relay column between layers and outbounds (+200 px total) */
export const COL_RELAY: Readonly<Record<TopoCol, { x: number, w: number }>> = {
  client: { x: 0, w: 200 },
  inbound: { x: 270, w: 150 },
  layer: { x: 490, w: 140 },
  relay: { x: 700, w: 130 },
  outbound: { x: 900, w: 200 },
  internet: { x: 1170, w: 100 },
}

/** The relay column is drawn only when some relay carries chained nodes. */
export function hasRelayColumn(t: Pick<TopologyResponse, 'relays'>): boolean {
  return (t.relays ?? []).some(r => r.nodeIds.length > 0)
}

export function relayStatusLabel(status: string): string {
  return relayStatusMeta(status).label
}
export const ROW_H = 40
export const ROW_GAP = 8
export const PAD = 16

/**
 * Every rule layer, in evaluation order (v0.11: 前置全局规则 first, v0.10: 外部订阅 before default).
 * v0.19: 'pre' and 'external' were missing, so the detail panel / legend / users-per-outbound
 * ignored them. topoLayers() still draws those two (and v0.20 规则方案) only when some client routes through them.
 */
export const TOPO_LAYERS: readonly TopoRouteLayer[] = ['pre', 'device', 'profile', 'node', 'global', 'external', 'default']

/**
 * the layers to draw — TOPO_LAYERS plus, only when some client routes through them,
 * v0.11 前置全局规则 (first) and v0.10 外部订阅 (before default)
 */
export function topoLayers(t: Pick<TopologyResponse, 'clients'>): TopoRouteLayer[] {
  const used = (l: TopoRouteLayer) => t.clients.some(c => c.routes.some(r => r.layer === l))
  return [
    ...(used('pre') ? ['pre' as const] : []),
    'device',
    ...(used('profile') ? ['profile' as const] : []),
    'node',
    'global',
    ...(used('external') ? ['external' as const] : []),
    'default',
  ]
}

export type TopoBoxKind = 'client' | 'collapsed' | 'more' | 'inbound' | 'layer' | 'relay' | 'outbound' | 'internet'

export interface TopoBox {
  /** client id | 'in:proxy' | 'layer:device' | 'relay:<id>' | 'out:<ref>' | 'internet' | 'collapsed' | 'discovered-more' */
  id: string
  col: TopoCol
  x: number
  y: number
  w: number
  h: number
  kind: TopoBoxKind
  /** display text (truncated) */
  label: string
  /** full text for <title> / aria */
  title: string
  sub: string
  /**
   * style key: client → proxy | gateway | both | faint; inbound → on | off;
   * layer → pre | device | node | global | external | default; outbound → node | relay | direct | block | missing | disabled;
   * relay (column) → ok | warn | bad | off
   */
  tone: string
  /** outside the selected path */
  dim: boolean
  /** this box is the selection */
  active: boolean
  /** client: online; others: has live traffic */
  online: boolean
  /** drawn with a dashed outline (discovered/unknown clients, missing/disabled nodes, inactive inbound) */
  dashed: boolean
  /** the 其他设备 policy box while no device uses it: drawn pale */
  idle?: boolean
  /** can be selected (collapsed/more boxes are buttons with their own action) */
  selectable: boolean
}

export type TopoEdgeTone = 'idle' | 'live' | 'block' | 'focus' | 'off'

export interface TopoEdge {
  id: string
  from: string
  to: string
  /** SVG path */
  d: string
  width: number
  tone: TopoEdgeTone
  animated: boolean
  label?: string
  /** label anchor (overlay edges) */
  lx?: number
  ly?: number
  dim: boolean
  /** live per-client→outbound overlay of the selected client */
  overlay: boolean
}

export interface TopoLayout {
  width: number
  height: number
  boxes: TopoBox[]
  edges: TopoEdge[]
}

export interface TopoLayoutOptions {
  selected?: string | null
  /** collapse offline, idle devices into one box above this many clients (default 60) */
  collapseOfflineOver?: number
  /** drop the internet column (cards / device page) */
  compact?: boolean
}

// ---------------------------------------------------------------------------
// formatting
// ---------------------------------------------------------------------------

export function formatRate(bps: number): string {
  return `${formatBytes(bps)}/s`
}

export function formatFlow(s: Pick<TopoStats, 'connections' | 'downRate'>): string {
  return `${s.connections} 连接 · ↓${formatRate(s.downRate)}`
}

export function modeLabel(mode: TopoClientMode): string {
  return mode === 'gateway' ? '旁路由' : mode === 'both' ? '代理+旁路由' : '代理'
}

export function viaLabel(via: TopoVia): string {
  return via === 'gateway' ? '旁路由' : '代理'
}

/** Line width for a number of live connections: 1.5 idle, growing logarithmically to 3.5. */
export function edgeWidth(conns: number): number {
  return conns <= 0 ? 1.5 : Math.min(3.5, 1.75 + Math.log2(1 + conns) * 0.4)
}

const r5 = (n: number) => Math.round(n * 2) / 2

/** Horizontal S-curve from (x1,y1) to (x2,y2). */
export function bezier(x1: number, y1: number, x2: number, y2: number): string {
  const [a, b, c, d] = [r5(x1), r5(y1), r5(x2), r5(y2)]
  const mx = r5((a + c) / 2)
  return `M ${a} ${b} C ${mx} ${b}, ${mx} ${d}, ${c} ${d}`
}

/** CJK and other wide characters count 2, the rest 1. */
function charWidth(ch: string): number {
  const c = ch.codePointAt(0) ?? 0
  return c >= 0x2E80 ? 2 : 1
}

/** Truncate to `max` CJK-width characters (2 units each), adding "…". */
export function truncate(s: string, max = 14): string {
  const budget = max * 2
  let w = 0
  for (const ch of s) w += charWidth(ch)
  if (w <= budget)
    return s
  let out = ''
  w = 0
  for (const ch of s) {
    const cw = charWidth(ch)
    if (w + cw > budget - 1)
      break
    out += ch
    w += cw
  }
  return `${out}…`
}

export function outboundLabelOf(t: Pick<TopologyResponse, 'outbounds' | 'relays'>, ref: OutboundRef): string {
  const o = t.outbounds.find(x => x.ref === ref)
  if (o)
    return o.label
  if (ref === 'direct')
    return '直连'
  if (ref === 'block')
    return '拦截'
  if (ref === 'drop')
    return '拦截·静默'
  const m = /^node:(\d+)$/.exec(ref)
  if (m)
    return `节点 #${m[1]}（已删除）`
  const r = /^relay:(\d+)$/.exec(ref)
  if (r)
    return t.relays?.find(x => x.id === Number(r[1]))?.name ?? `中转机 #${r[1]}（已删除）`
  return ref
}

/** Relay a node outbound chains through (only relays present in t.relays). */
export function chainedRelayOf(t: Pick<TopologyResponse, 'outbounds' | 'relays'>, ref: OutboundRef): TopoRelay | undefined {
  const o = t.outbounds.find(x => x.ref === ref)
  if (!o || o.kind !== 'node' || !o.relayId)
    return undefined
  return t.relays?.find(r => r.id === o.relayId)
}

/** Sum of a client's live connections on one access path. */
export function viaConnections(c: Pick<TopoClient, 'live'>, via: string): number {
  let n = 0
  for (const f of c.live) {
    if (f.via === via)
      n += f.connections
  }
  return n
}

// ---------------------------------------------------------------------------
// layout
// ---------------------------------------------------------------------------

interface PathSeg { client: string, inbound: string | null, layer: string, outbound: string }

/**
 * State of the 其他设备 box. It is the gateway's policy for unregistered devices, not a device, so it is
 * never 在线/离线. Without live data, or when the policy blocks, "nobody uses it" is not something we know.
 */
export function unknownState(c: Pick<TopoClient, 'routes' | 'totals'>, liveAvailable: boolean): { text: string, idle: boolean } {
  if (c.totals.connections > 0)
    return { text: `未登记的设备 · ${c.totals.connections} 连接`, idle: false }
  if (c.routes.length === 1 && c.routes[0]!.layer === 'default' && c.routes[0]!.outbound === 'block')
    return { text: '未登记的设备一律拦截', idle: false }
  return liveAvailable ? { text: '目前没有设备在用', idle: true } : { text: '未登记的设备走这里', idle: false }
}

function clientSub(c: TopoClient, liveAvailable: boolean): string {
  if (c.kind === 'unknown')
    return unknownState(c, liveAvailable).text
  if (!c.enabled)
    return '已停用'
  if (c.kind === 'device' && !c.inbounds.length)
    return '暂时不能上网'
  const base = c.kind === 'discovered' ? '未登记' : modeLabel(c.mode)
  if (c.totals.connections > 0)
    return `${base} · ${c.totals.connections} 连接`
  return `${base} · ${c.online ? '在线' : '离线'}`
}

function outboundTone(o: TopoOutbound): string {
  if (o.missing)
    return 'missing'
  if ((o.kind === 'node' || o.kind === 'relay') && !o.enabled)
    return 'disabled'
  return o.kind
}

function outboundSub(o: TopoOutbound, relays: readonly TopoRelay[]): string {
  if (o.missing)
    return o.kind === 'relay' ? '中转机已删除' : '节点已删除'
  if (o.totals.connections > 0)
    return formatFlow(o.totals)
  if (o.kind === 'relay') {
    const r = relays.find(x => x.id === o.relayId)
    const parts = [o.enabled ? '' : '已停用', '中转机出网', r && r.status !== 'ready' ? relayStatusLabel(r.status) : '', o.latencyMs === null || o.latencyMs === undefined ? '' : o.latencyMs < 0 ? '超时' : `${o.latencyMs} ms`]
    return parts.filter(Boolean).join(' · ')
  }
  if (o.kind === 'node') {
    const parts = [o.enabled ? '' : '已停用', o.protocol ?? '', o.latencyMs === null || o.latencyMs === undefined ? '' : o.latencyMs < 0 ? '超时' : `${o.latencyMs} ms`]
    return parts.filter(Boolean).join(' · ')
  }
  return o.kind === 'direct' ? '不经过代理' : '直接断开'
}

function relayBoxTone(r: TopoRelay): string {
  if (!r.enabled)
    return 'off'
  return r.status === 'ready' ? 'ok' : r.status === 'unreachable' || r.status === 'deploying' ? 'warn' : r.status === 'failed' ? 'bad' : 'off'
}

function relaySub(r: TopoRelay): string {
  if (r.totals.connections > 0)
    return formatFlow(r.totals)
  if (!r.enabled)
    return `已停用 · ${relayStatusLabel(r.status)}`
  const lat = r.status === 'ready' && r.latencyMs !== null && r.latencyMs !== undefined ? (r.latencyMs < 0 ? ' · 超时' : ` · ${r.latencyMs} ms`) : ''
  return `${relayStatusLabel(r.status)}${lat}`
}

export function layoutTopology(t: TopologyResponse, opts: TopoLayoutOptions = {}): TopoLayout {
  const layers = topoLayers(t)
  const selected = opts.selected ?? null
  const collapseOver = opts.collapseOfflineOver ?? 60
  const compact = !!opts.compact
  const inbounds = new Map(t.inbounds.map(i => [i.id, i]))
  const relayCol = hasRelayColumn(t)
  const C: Readonly<Record<TopoCol, { x: number, w: number }>> = relayCol ? COL_RELAY : { ...COL, relay: { x: 0, w: 0 } }
  /** relays drawn in the relay column (those carrying chained nodes) */
  const relayBoxes = relayCol ? (t.relays ?? []).filter(r => r.nodeIds.length > 0) : []
  /** node outbound ref → relay box id it is drawn through */
  const chain = new Map<string, string>()
  for (const r of relayBoxes) {
    for (const id of r.nodeIds) chain.set(`node:${id}`, `relay:${r.id}`)
  }

  // ---- client column (with collapse) ----
  const collapse = t.clients.length > collapseOver
  const isIdleOffline = (c: TopoClient) => c.kind === 'device' && !c.online && c.totals.connections === 0
  const visible: TopoClient[] = []
  let collapsed = 0
  type Row = { kind: 'client', c: TopoClient } | { kind: 'collapsed' } | { kind: 'more' }
  const clientRows: Row[] = []
  let insertedCollapsed = false
  let insertedMore = false
  for (const c of t.clients) {
    if (collapse && isIdleOffline(c)) {
      collapsed++
      continue
    }
    if (c.kind !== 'device' && collapse && collapsed > 0 && !insertedCollapsed) {
      clientRows.push({ kind: 'collapsed' })
      insertedCollapsed = true
    }
    if (c.kind === 'unknown' && t.summary.discoveredHidden > 0 && !insertedMore) {
      clientRows.push({ kind: 'more' })
      insertedMore = true
    }
    visible.push(c)
    clientRows.push({ kind: 'client', c })
  }
  if (collapsed > 0 && !insertedCollapsed)
    clientRows.push({ kind: 'collapsed' })
  if (t.summary.discoveredHidden > 0 && !insertedMore)
    clientRows.push({ kind: 'more' })

  const cols: TopoCol[] = [
    'client',
    'inbound',
    'layer',
    ...(relayCol ? ['relay' as const] : []),
    'outbound',
    ...(compact ? [] : ['internet' as const]),
  ]
  const counts: Record<TopoCol, number> = {
    client: clientRows.length,
    inbound: t.inbounds.length,
    layer: layers.length,
    relay: relayBoxes.length,
    outbound: t.outbounds.length,
    internet: compact ? 0 : 1,
  }
  const colH = (n: number) => n > 0 ? n * ROW_H + (n - 1) * ROW_GAP : 0
  const inner = Math.max(...cols.map(c => colH(counts[c])))
  const height = inner + 2 * PAD
  const width = (compact ? C.outbound.x + C.outbound.w : C.internet.x + C.internet.w) + 2 * PAD
  const yAt = (col: TopoCol, i: number) => PAD + (inner - colH(counts[col])) / 2 + i * (ROW_H + ROW_GAP)

  const boxes: TopoBox[] = []
  const byId = new Map<string, TopoBox>()
  const add = (b: Omit<TopoBox, 'x' | 'y' | 'w' | 'h' | 'dim' | 'active'>, i: number) => {
    const box: TopoBox = { ...b, x: PAD + C[b.col].x, y: yAt(b.col, i), w: C[b.col].w, h: ROW_H, dim: false, active: b.id === selected }
    boxes.push(box)
    byId.set(box.id, box)
  }

  clientRows.forEach((row, i) => {
    if (row.kind === 'collapsed') {
      add({ id: 'collapsed', col: 'client', kind: 'collapsed', label: `离线设备 ${collapsed} 台`, title: `离线设备 ${collapsed} 台（点击展开）`, sub: '点击展开', tone: 'faint', online: false, dashed: true, selectable: false }, i)
      return
    }
    if (row.kind === 'more') {
      const n = t.summary.discoveredHidden
      add({ id: 'discovered-more', col: 'client', kind: 'more', label: `其他 ${n} 台未登记`, title: `另有 ${n} 台未登记设备没有画出来`, sub: '只显示最近的 20 台', tone: 'faint', online: false, dashed: true, selectable: false }, i)
      return
    }
    const c = row.c
    const faint = c.kind !== 'device'
    add({ id: c.id, col: 'client', kind: 'client', label: truncate(c.name, 12), title: c.name, sub: clientSub(c, t.live.available), tone: faint ? 'faint' : c.mode, online: c.online, dashed: faint, idle: c.kind === 'unknown' && unknownState(c, t.live.available).idle, selectable: true }, i)
  })
  t.inbounds.forEach((inb, i) => {
    const sub = inb.id === 'proxy'
      ? `${inb.port ? `端口 ${inb.port}` : ''}${inb.active ? '' : `${inb.port ? ' · ' : ''}未运行`}`
      : inb.active ? `已生效${inb.listen ? ` · ${inb.listen}` : ''}` : '未生效'
    add({ id: `in:${inb.id}`, col: 'inbound', kind: 'inbound', label: inb.label, title: inb.error ? `${inb.label}：${inb.error}` : inb.label, sub, tone: inb.active ? 'on' : 'off', online: inb.active, dashed: !inb.active, selectable: true }, i)
  })
  const layerUsers = new Map<string, number>()
  for (const c of t.clients) {
    // the 其他设备 policy is not a device: it only counts while something uses it
    if (c.kind === 'unknown' && c.totals.connections === 0)
      continue
    for (const l of new Set(c.routes.map(r => r.layer))) layerUsers.set(l, (layerUsers.get(l) ?? 0) + 1)
  }
  layers.forEach((l, i) => {
    const n = layerUsers.get(l) ?? 0
    add({ id: `layer:${l}`, col: 'layer', kind: 'layer', label: LAYER_META[l].name, title: LAYER_META[l].name, sub: n ? `${n} 台在用` : '没有在用', tone: l, online: n > 0, dashed: false, selectable: true }, i)
  })
  relayBoxes.forEach((r, i) => {
    add({ id: `relay:${r.id}`, col: 'relay', kind: 'relay', label: truncate(r.name, 9), title: `中转机：${r.name}`, sub: relaySub(r), tone: relayBoxTone(r), online: r.totals.connections > 0, dashed: !r.enabled || r.status !== 'ready', selectable: true }, i)
  })
  t.outbounds.forEach((o, i) => {
    const via = chain.get(o.ref)
    const title = o.kind === 'relay' ? `中转机出网：${o.label}` : via ? `${o.label}（经中转机 ${relayBoxes.find(r => `relay:${r.id}` === via)?.name ?? ''}）` : o.label
    add({ id: `out:${o.ref}`, col: 'outbound', kind: 'outbound', label: truncate(o.label), title, sub: outboundSub(o, t.relays ?? []), tone: outboundTone(o), online: o.totals.connections > 0, dashed: o.missing || ((o.kind === 'node' || o.kind === 'relay') && !o.enabled), selectable: true }, i)
  })
  if (!compact) {
    const live = t.summary.totals.connections
    add({ id: 'internet', col: 'internet', kind: 'internet', label: '互联网', title: '互联网', sub: live ? `${live} 连接` : '', tone: 'internet', online: live > 0, dashed: false, selectable: false }, 0)
  }

  // ---- edges ----
  const edges: TopoEdge[] = []
  const edgeIds = new Set<string>()
  const link = (from: string, to: string, width: number, tone: TopoEdgeTone, animated: boolean) => {
    const id = `${from}>${to}`
    const a = byId.get(from)
    const b = byId.get(to)
    if (!a || !b || edgeIds.has(id))
      return
    edgeIds.add(id)
    edges.push({ id, from, to, d: bezier(a.x + a.w, a.y + a.h / 2, b.x, b.y + b.h / 2), width, tone, animated, dim: false, overlay: false })
  }
  // client → inbound
  for (const c of visible) {
    for (const inb of c.inbounds) {
      const conns = viaConnections(c, inb)
      const active = inbounds.get(inb)?.active ?? false
      const tone: TopoEdgeTone = !c.enabled || !active ? 'off' : conns > 0 ? 'live' : 'idle'
      link(c.id, `in:${inb}`, edgeWidth(conns), tone, tone === 'live')
    }
  }
  // inbound → layer (static, all clients including collapsed ones)
  for (const inb of t.inbounds) {
    for (const l of layers) {
      if (t.clients.some(c => c.inbounds.includes(inb.id) && c.routes.some(r => r.layer === l)))
        link(`in:${inb.id}`, `layer:${l}`, 1.5, 'idle', false)
    }
  }
  // layer → outbound (static union); chained nodes go layer → relay → node
  for (const l of layers) {
    for (const o of t.outbounds) {
      if (t.clients.some(c => c.routes.some(r => r.layer === l && r.outbound === o.ref))) {
        const via = chain.get(o.ref)
        link(`layer:${l}`, via ?? `out:${o.ref}`, 1.5, o.ref === 'block' ? 'block' : 'idle', false)
      }
    }
  }
  // relay → each chained node outbound drawn
  for (const r of relayBoxes) {
    for (const id of r.nodeIds) {
      const o = t.outbounds.find(x => x.ref === `node:${id}`)
      const n = o?.totals.connections ?? 0
      link(`relay:${r.id}`, `out:node:${id}`, edgeWidth(n), n > 0 ? 'live' : 'idle', n > 0)
    }
  }
  // outbound → internet
  if (!compact) {
    for (const o of t.outbounds) {
      if (o.ref === 'block')
        continue
      const n = o.totals.connections
      link(`out:${o.ref}`, 'internet', edgeWidth(n), n > 0 ? 'live' : 'idle', n > 0)
    }
  }

  // ---- selection ----
  if (selected && byId.has(selected) && byId.get(selected)!.selectable) {
    const segs: PathSeg[] = []
    for (const c of visible) {
      const ins: (string | null)[] = c.inbounds.length ? c.inbounds : [null]
      for (const inb of ins) {
        for (const r of c.routes) segs.push({ client: c.id, inbound: inb, layer: r.layer, outbound: r.outbound })
      }
    }
    let keepSegs: PathSeg[]
    const keepBoxes = new Set<string>([selected])
    const keepEdges = new Set<string>()
    const sel = selected
    const selClient = visible.find(c => c.id === sel)
    if (selClient) {
      keepSegs = segs.filter(s => s.client === sel)
      for (const inb of selClient.inbounds) {
        keepBoxes.add(`in:${inb}`)
        keepEdges.add(`${sel}>in:${inb}`)
      }
      for (const f of selClient.live) keepBoxes.add(`out:${f.outbound}`)
    }
    else if (sel.startsWith('out:')) {
      const ref = sel.slice(4)
      keepSegs = segs.filter(s => s.outbound === ref)
      for (const c of visible) {
        for (const f of c.live) {
          if (f.outbound !== ref)
            continue
          keepBoxes.add(c.id)
          keepBoxes.add(`in:${f.via}`)
          keepEdges.add(`${c.id}>in:${f.via}`)
        }
      }
    }
    else if (sel.startsWith('in:')) {
      const id = sel.slice(3)
      keepSegs = segs.filter(s => s.inbound === id)
      for (const c of visible) {
        if (c.inbounds.includes(id as TopoVia)) {
          keepBoxes.add(c.id)
          keepEdges.add(`${c.id}>${sel}`)
        }
      }
    }
    else if (sel.startsWith('layer:')) {
      keepSegs = segs.filter(s => `layer:${s.layer}` === sel)
    }
    else if (sel.startsWith('relay:')) {
      keepSegs = segs.filter(s => chain.get(s.outbound) === sel)
      for (const [ref, via] of chain) {
        if (via !== sel)
          continue
        keepBoxes.add(`out:${ref}`)
        keepEdges.add(`${sel}>out:${ref}`)
        for (const c of visible) {
          for (const f of c.live) {
            if (f.outbound !== ref)
              continue
            keepBoxes.add(c.id)
            keepBoxes.add(`in:${f.via}`)
            keepEdges.add(`${c.id}>in:${f.via}`)
          }
        }
      }
    }
    else {
      keepSegs = []
    }
    for (const s of keepSegs) {
      const inb = s.inbound ? `in:${s.inbound}` : null
      keepBoxes.add(s.client)
      if (inb) {
        keepBoxes.add(inb)
        keepEdges.add(`${s.client}>${inb}`)
        keepEdges.add(`${inb}>layer:${s.layer}`)
      }
      keepBoxes.add(`layer:${s.layer}`)
      keepBoxes.add(`out:${s.outbound}`)
      const via = chain.get(s.outbound)
      if (via) {
        keepBoxes.add(via)
        keepEdges.add(`layer:${s.layer}>${via}`)
        keepEdges.add(`${via}>out:${s.outbound}`)
      }
      else {
        keepEdges.add(`layer:${s.layer}>out:${s.outbound}`)
      }
    }
    // a selected client's live flows through chained nodes also light up their relay
    if (selClient) {
      for (const f of selClient.live) {
        const via = chain.get(f.outbound)
        if (via)
          keepBoxes.add(via)
      }
    }
    // internet for every selection except an outbound one (which shows who uses it)
    if (!compact && !sel.startsWith('out:')) {
      for (const b of keepBoxes) {
        if (b.startsWith('out:') && b !== 'out:block') {
          keepBoxes.add('internet')
          keepEdges.add(`${b}>internet`)
        }
      }
    }
    for (const b of boxes) b.dim = !keepBoxes.has(b.id)
    for (const e of edges) {
      if (keepEdges.has(e.id)) {
        if (e.tone !== 'off' && e.tone !== 'block')
          e.tone = 'focus'
        // relay → outbound → internet lines are shared: show only the selected client's own traffic on them
        if (selClient && (e.to === 'internet' || e.from.startsWith('relay:'))) {
          const ref = (e.to === 'internet' ? e.from : e.to).slice(4)
          const own = selClient.live.reduce((n, f) => f.outbound === ref ? n + f.connections : n, 0)
          e.width = edgeWidth(own)
          e.animated = own > 0
        }
      }
      else {
        e.dim = true
      }
    }
    // live overlay: selected client straight to each outbound it is talking to
    if (selClient) {
      const from = byId.get(selClient.id)!
      for (const f of selClient.live) {
        const to = byId.get(`out:${f.outbound}`)
        if (!to)
          continue
        const x1 = from.x + from.w
        const y1 = from.y + from.h / 2
        const x2 = to.x
        const y2 = to.y + to.h / 2
        edges.push({
          id: `live:${selClient.id}>${f.outbound}>${f.via}`,
          from: selClient.id,
          to: to.id,
          d: bezier(x1, y1, x2, y2),
          width: edgeWidth(f.connections),
          tone: 'focus',
          animated: f.connections > 0,
          label: formatFlow(f),
          lx: r5((x1 + x2) / 2),
          ly: r5((y1 + y2) / 2 - 6),
          dim: false,
          overlay: true,
        })
      }
    }
  }
  return { width, height, boxes, edges }
}

// ---------------------------------------------------------------------------
// text alternative (list view, screen readers)
// ---------------------------------------------------------------------------

export interface TopoListStep {
  layer: TopoRouteLayer
  outbound: OutboundRef
  label: string
  /** v0.7: name of the relay a chained node goes through ("" = none) */
  via: string
  rules: number
  /** "设备规则 2 条 → 香港-01" / "其余 → 直连" */
  text: string
}

export interface TopoListFlow extends TopoFlow {
  label: string
  /** v0.7: relay name for chained nodes ("" = none) */
  relay: string
  /** "香港-01 · 代理 · 3 连接 · ↓12 KB/s" */
  text: string
}

export interface TopoListItem {
  id: string
  name: string
  kind: TopoClient['kind']
  modeLabel: string
  online: boolean
  enabled: boolean
  /** 其他设备 policy: shown instead of 在线/离线 ("" = a real device) */
  stateText: string
  steps: TopoListStep[]
  live: TopoListFlow[]
}

export function topologyText(t: TopologyResponse): TopoListItem[] {
  return t.clients.map((c) => {
    const steps = c.routes.map((r): TopoListStep => {
      const label = outboundLabelOf(t, r.outbound)
      const via = chainedRelayOf(t, r.outbound)?.name ?? ''
      const target = via ? `经 ${via} → ${label}` : label
      const text = r.layer === 'default' ? `其余 → ${target}` : `${LAYER_META[r.layer].name} ${r.rules} 条 → ${target}`
      return { layer: r.layer, outbound: r.outbound, label, via, rules: r.rules, text }
    })
    const live = c.live.map((f): TopoListFlow => {
      const label = outboundLabelOf(t, f.outbound)
      const via = chainedRelayOf(t, f.outbound)?.name ?? ''
      return { ...f, label, relay: via, text: `${via ? `经 ${via} → ` : ''}${label} · ${viaLabel(f.via)} · ${formatFlow(f)}` }
    })
    return { id: c.id, name: c.name, kind: c.kind, modeLabel: modeLabel(c.mode), online: c.online, enabled: c.enabled, stateText: c.kind === 'unknown' ? unknownState(c, t.live.available).text : '', steps, live }
  })
}

/** One-line summary used as the SVG aria-label. */
export function topologySummaryText(t: TopologyResponse): string {
  const s = t.summary
  const parts = [`${s.devices} 台设备（${s.online} 台在线）`, `${t.outbounds.length} 个出口`]
  if (s.relays)
    parts.push(`${s.relays} 台中转机`)
  if (s.discovered)
    parts.push(`${s.discovered} 台未登记设备`)
  if (t.live.available)
    parts.push(`当前 ${s.totals.connections} 个连接`)
  return `路由拓扑：${parts.join('，')}`
}
