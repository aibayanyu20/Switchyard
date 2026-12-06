// The three diagrams of 配置拓扑 as X6 scenes (see graphView.ts). Pure: the layouts stay the single
// source of geometry, these functions only describe what to draw (unit-tested in tests/graphScenes.test.ts).

import type { CgLayout, CgRuleBox } from './configGraph.ts'
import type { GraphEdge, GraphEl, GraphNode, GraphScene } from './graphView.ts'
import type { SimFlow } from './simFlow.ts'
import type { TopoBox, TopoLayout } from './topology.ts'
import { SEVERITY_LABEL } from './configGraph.ts'

const cls = (...xs: (string | false | null | undefined)[]) => xs.filter(Boolean).join(' ')

/** a text-only decoration node (column heads, flow labels) */
function textNode(id: string, x: number, y: number, w: number, text: string, textCls: string, anchor: 'start' | 'middle' = 'start', z = 1): GraphNode {
  // y is the text baseline in content coordinates (as the hand-written SVG had it)
  return {
    id,
    x: anchor === 'middle' ? x - w / 2 : x,
    y: y - 14,
    w,
    h: 18,
    cls: '',
    inert: true,
    z,
    body: [{ tag: 'text', cls: textCls, attrs: { 'x': anchor === 'middle' ? w / 2 : 0, 'y': 14, ...(anchor === 'middle' ? { 'text-anchor': 'middle' } : {}) }, text }],
  }
}

// ---------------------------------------------------------------------------
// 配置拓扑 · 线路 (utils/topology.ts)
// ---------------------------------------------------------------------------

export function topoBoxAria(b: Pick<TopoBox, 'title' | 'sub'>): string {
  return b.sub ? `${b.title}，${b.sub}` : b.title
}

export function topoBoxIsButton(b: Pick<TopoBox, 'selectable' | 'kind'>): boolean {
  return b.selectable || b.kind === 'collapsed'
}

function topoBody(b: TopoBox): GraphEl[] {
  const els: GraphEl[] = [{ tag: 'rect', cls: 'topo-rect', attrs: { width: b.w, height: b.h, rx: 8 } }]
  if (b.kind === 'client') {
    if (b.tone === 'both') {
      els.push({ tag: 'rect', cls: 'stripe stripe-proxy', attrs: { x: 0, y: 6, width: 4, height: (b.h - 12) / 2, rx: 2 } })
      els.push({ tag: 'rect', cls: 'stripe stripe-gateway', attrs: { x: 0, y: b.h / 2, width: 4, height: (b.h - 12) / 2, rx: 2 } })
    }
    else {
      els.push({ tag: 'rect', cls: `stripe stripe-${b.tone}`, attrs: { x: 0, y: 6, width: 4, height: b.h - 12, rx: 2 } })
    }
    if (b.online)
      els.push({ tag: 'circle', cls: 'online-dot', attrs: { cx: b.w - 12, cy: 12, r: 3.5 } })
  }
  els.push({ tag: 'text', cls: 'topo-label', attrs: { x: 12, y: 17 }, text: b.label })
  if (b.sub)
    els.push({ tag: 'text', cls: 'topo-sub', attrs: { x: 12, y: 32 }, text: b.sub })
  return els
}

/**
 * Edges first (dimmed under the rest), boxes, then the selected client's live overlay with its
 * 「约 1.2 MB/s」 labels on top — the draw order of the old hand-written SVG.
 */
export function topologyScene(layout: TopoLayout): GraphScene {
  const edges: GraphEdge[] = []
  const nodes: GraphNode[] = []
  for (const e of layout.edges) {
    if (e.overlay) {
      edges.push({ id: `e:${e.id}`, d: e.d, cls: cls('topo-edge tone-focus is-overlay', e.animated && 'is-flow'), width: Math.max(1.5, e.width - 1), z: 4 })
      if (e.label && e.lx !== undefined && e.ly !== undefined)
        nodes.push(textNode(`lbl:${e.id}`, e.lx, e.ly, 140, `约 ${e.label}`, 'topo-flow-label', 'middle', 5))
    }
    else {
      edges.push({ id: `e:${e.id}`, d: e.d, cls: cls(`topo-edge tone-${e.tone}`, e.animated && 'is-flow', e.dim && 'is-dim'), width: e.width, z: e.dim ? 1 : 2 })
    }
  }
  for (const b of layout.boxes) {
    const button = topoBoxIsButton(b)
    nodes.push({
      id: b.id,
      x: b.x,
      y: b.y,
      w: b.w,
      h: b.h,
      cls: cls('topo-box', `kind-${b.kind}`, `tone-${b.tone}`, b.dim && 'is-dim', b.active && 'is-active', b.dashed && 'is-dashed', b.idle && 'is-idle', b.kind === 'client' && !b.online && 'is-off'),
      title: topoBoxAria(b),
      button,
      pressed: b.selectable ? b.active : undefined,
      z: 3,
      body: topoBody(b),
    })
  }
  return { width: layout.width, height: layout.height, nodes, edges }
}

// ---------------------------------------------------------------------------
// 配置拓扑 · 规则走向 (utils/configGraph.ts)
// ---------------------------------------------------------------------------

/** DNS chip geometry (right edge of the rule row) */
export const CG_CHIP_W = 72
/** severity glyph inside the dot, so it is not told by colour alone */
export const SEV_GLYPH = { danger: '×', warn: '!', info: 'i' } as const

export function ruleAria(b: Pick<CgRuleBox, 'title' | 'dead' | 'dns' | 'severity'>): string {
  const parts = [b.title]
  if (b.dead)
    parts.push('不会生效')
  if (b.dns)
    parts.push(b.dns.title)
  if (b.severity)
    parts.push(`有${SEVERITY_LABEL[b.severity]}问题`)
  return parts.join('，')
}

function ruleBody(b: CgRuleBox): GraphEl[] {
  const mid = b.h / 2
  const els: GraphEl[] = [{ tag: 'rect', cls: 'cg-rect', attrs: { width: b.w, height: b.h, rx: 8 } }]
  if (b.severity) {
    els.push({
      tag: 'g',
      cls: `cg-sev sev-${b.severity}`,
      attrs: { 'aria-hidden': 'true' },
      children: [
        { tag: 'circle', attrs: { cx: 9, cy: mid, r: 6 } },
        { tag: 'text', attrs: { 'x': 9, 'y': mid + 3, 'text-anchor': 'middle' }, text: SEV_GLYPH[b.severity] },
      ],
    })
  }
  els.push({ tag: 'text', cls: 'cg-n', attrs: { x: 20, y: mid + 4 }, text: String(b.n) })
  els.push({ tag: 'text', cls: 'cg-tag', attrs: { x: 42, y: mid + 4 }, text: b.tag })
  els.push({ tag: 'text', cls: 'cg-label', attrs: { x: 74, y: mid + 4.5 }, text: b.label })
  if (b.dns) {
    els.push({
      tag: 'g',
      cls: cls('cg-dns', b.dns.leak && 'is-leak'),
      attrs: { transform: `translate(${b.w - CG_CHIP_W - 6},${(b.h - 20) / 2})` },
      children: [
        { tag: 'rect', attrs: { width: CG_CHIP_W, height: 20, rx: 10 } },
        { tag: 'text', attrs: { 'x': CG_CHIP_W / 2, 'y': 14, 'text-anchor': 'middle' }, text: b.dns.text },
      ],
    })
  }
  return els
}

function boxBody(b: { w: number, h: number, label: string, sub: string }): GraphEl[] {
  const els: GraphEl[] = [
    { tag: 'rect', cls: 'cg-rect', attrs: { width: b.w, height: b.h, rx: 8 } },
    { tag: 'text', cls: 'cg-label', attrs: { x: 12, y: b.sub ? 18 : 27 }, text: b.label },
  ]
  if (b.sub)
    els.push({ tag: 'text', cls: 'cg-sub', attrs: { x: 12, y: 34 }, text: b.sub })
  return els
}

/** the node id of rule n / exit ref in ruleFlowScene */
export const ruleNodeId = (n: number) => `rule:${n}`
export const exitNodeId = (ref: string) => `exit:${ref}`

/** 规则（按顺序） → 出口 → 线路. Rules and exits are buttons; lines only carry a tip. */
export function ruleFlowScene(layout: CgLayout): GraphScene {
  const nodes: GraphNode[] = layout.heads.map(h => textNode(`head:${h.text}`, h.x, 28, 220, h.text, 'cg-head'))
  const edges: GraphEdge[] = layout.edges.map(e => ({
    id: `e:${e.id}`,
    d: e.d,
    cls: cls('cg-edge', `tone-${e.tone}`, e.dim && 'is-dim', e.hot && 'is-hot'),
    z: e.hot ? 2 : 1,
  }))
  for (const b of layout.rules) {
    nodes.push({
      id: ruleNodeId(b.n),
      x: b.x,
      y: b.y,
      w: b.w,
      h: b.h,
      cls: cls('cg-box cg-rule', b.dim && 'is-dim', b.active && 'is-active', b.dead && 'is-dead'),
      title: ruleAria(b),
      button: true,
      pressed: b.active,
      z: 3,
      body: ruleBody(b),
    })
  }
  for (const b of layout.exits) {
    nodes.push({
      id: exitNodeId(b.ref),
      x: b.x,
      y: b.y,
      w: b.w,
      h: b.h,
      cls: cls('cg-box cg-exit', `tone-${b.tone}`, `health-${b.health}`, b.dim && 'is-dim', b.active && 'is-active'),
      title: b.title,
      button: true,
      pressed: b.active,
      z: 3,
      body: boxBody(b),
    })
  }
  for (const b of layout.lines) {
    nodes.push({
      id: `line:${b.id}`,
      x: b.x,
      y: b.y,
      w: b.w,
      h: b.h,
      cls: cls('cg-box cg-line', `tone-${b.tone}`, b.dim && 'is-dim', b.more && 'is-more'),
      title: b.title,
      z: 3,
      body: boxBody(b),
    })
  }
  return { width: layout.width, height: layout.height, nodes, edges }
}

// ---------------------------------------------------------------------------
// 模拟请求 (utils/simFlow.ts)
// ---------------------------------------------------------------------------

/**
 * Target boxes are buttons (pin a path); the others carry a tip.
 * `active`: the hovered or pinned target (the rest dims); `pinned`: the pinned one (aria-pressed).
 */
export function simFlowScene(flow: SimFlow, active: number | null, pinned: number | null = null): GraphScene {
  const nodes: GraphNode[] = flow.cols.map(c => textNode(`head:${c.col}`, c.x + c.w / 2, 16, c.w, c.title, 'sim-head', 'middle'))
  const edges: GraphEdge[] = flow.paths.map(p => ({
    id: `p:${p.target}`,
    d: p.d,
    cls: cls('sim-path', `slot-${p.slot}`, active !== null && active !== p.target && 'is-dim', p.uncertain && 'is-unc', active === p.target && 'is-active'),
    z: active === p.target ? 2 : 1,
  }))
  for (const b of flow.boxes) {
    const target = b.col === 'target'
    const body: GraphEl[] = [{ tag: 'rect', cls: 'sim-rect', attrs: { width: b.w, height: b.h, rx: 8 } }]
    if (target)
      body.push({ tag: 'rect', cls: `sim-swatch slot-${b.targets[0]}`, attrs: { x: 0, y: 6, width: 4, height: b.h - 12, rx: 2 } })
    body.push({ tag: 'text', cls: 'sim-label', attrs: { x: 12, y: 19 }, text: b.label })
    if (b.sub)
      body.push({ tag: 'text', cls: 'sim-sub', attrs: { x: 12, y: 35 }, text: b.sub })
    nodes.push({
      id: b.id,
      x: b.x,
      y: b.y,
      w: b.w,
      h: b.h,
      cls: cls('sim-box', `tone-${b.tone}`, active !== null && !b.targets.includes(active) && 'is-dim', target && 'is-target', target && active === b.targets[0] && 'is-active'),
      title: b.title,
      button: target,
      pressed: target ? pinned === b.targets[0] : undefined,
      z: 3,
      body,
    })
  }
  return { width: flow.width, height: flow.height, nodes, edges }
}
