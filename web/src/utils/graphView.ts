// Graph canvas (AntV X6) — the pure half: scene description, markup conversion and viewport math.
// No X6, no Vue, no DOM (unit-tested with node:test in tests/graphView.test.ts).
//
// Every diagram (配置拓扑 · 线路 / 规则走向 / 模拟请求) keeps its own deterministic layout
// (utils/topology.ts, utils/configGraph.ts, utils/simFlow.ts); graphScenes.ts turns a layout into
// a GraphScene, and components/graph/GraphCanvas.vue hands the scene to X6 and adds pan / zoom.

/** a static SVG element inside a node (rect / text / circle / g …) */
export interface GraphEl {
  tag: 'rect' | 'text' | 'circle' | 'g' | 'path'
  cls?: string
  attrs?: Readonly<Record<string, string | number>>
  text?: string
  children?: readonly GraphEl[]
}

export interface GraphNode {
  id: string
  x: number
  y: number
  w: number
  h: number
  /** dynamic classes of the node's root group (updated in place, no re-render) */
  cls: string
  /** hover tip (<title>) */
  title?: string
  /** accessible name; defaults to title */
  aria?: string
  /** clickable / focusable (role=button) */
  button?: boolean
  /** aria-pressed for toggle buttons */
  pressed?: boolean
  /** decoration only: ignores the pointer, hidden from assistive tech */
  inert?: boolean
  z?: number
  body: readonly GraphEl[]
}

export interface GraphEdge {
  id: string
  /** SVG path data in content coordinates (the layout already routed it) */
  d: string
  cls: string
  width?: number
  z?: number
}

export interface GraphScene {
  /** content size (the layout's width / height) */
  width: number
  height: number
  nodes: readonly GraphNode[]
  edges: readonly GraphEdge[]
}

// ---------------------------------------------------------------------------
// markup (X6 JSON markup, typed loosely here so this file stays X6-free)
// ---------------------------------------------------------------------------

export interface JsonMarkup {
  tagName: string
  selector?: string
  attrs?: Record<string, string | number>
  textContent?: string
  children?: JsonMarkup[]
}

function elMarkup(el: GraphEl): JsonMarkup {
  const m: JsonMarkup = { tagName: el.tag }
  const attrs: Record<string, string | number> = { ...el.attrs }
  if (el.cls)
    attrs.class = el.cls
  if (Object.keys(attrs).length)
    m.attrs = attrs
  if (el.text !== undefined)
    m.textContent = el.text
  if (el.children?.length)
    m.children = el.children.map(elMarkup)
  return m
}

/**
 * A node's static markup: a root <g selector="body"> (focusable when it is a button) holding the
 * <title> tip and the body elements. Classes / aria-pressed are dynamic: see nodeAttrs.
 */
export function nodeMarkup(n: GraphNode): JsonMarkup[] {
  const attrs: Record<string, string | number> = {}
  if (n.button) {
    attrs.tabindex = 0
    attrs.role = 'button'
  }
  if (n.inert)
    attrs['aria-hidden'] = 'true'
  else if (n.aria ?? n.title)
    attrs['aria-label'] = (n.aria ?? n.title)!
  const children: JsonMarkup[] = []
  if (n.title && !n.inert)
    children.push({ tagName: 'title', textContent: n.title })
  children.push(...n.body.map(elMarkup))
  return [{ tagName: 'g', selector: 'body', attrs, children }]
}

/** the attributes updated in place on every scene change (selection, hover, dimming) */
export function nodeAttrs(n: GraphNode): { body: Record<string, string | null> } {
  return {
    body: {
      'class': `sy-gnode${n.button ? ' is-button' : ''}${n.inert ? ' is-inert' : ''}${n.cls ? ` ${n.cls}` : ''}`,
      'aria-pressed': n.pressed === undefined ? null : String(n.pressed),
    },
  }
}

/** a stable key of everything that needs the node view re-rendered (text, shape, size …) */
export function nodeSignature(n: GraphNode): string {
  return JSON.stringify([n.w, n.h, n.title, n.aria, n.button, n.inert, n.body])
}

/** first and last point of a path (the edge's source / target terminals) */
export function pathEnds(d: string): { source: { x: number, y: number }, target: { x: number, y: number } } {
  const nums = (d.match(/-?\d+(?:\.\d+)?(?:e[-+]?\d+)?/gi) ?? []).map(Number)
  if (nums.length < 2)
    return { source: { x: 0, y: 0 }, target: { x: 0, y: 0 } }
  return {
    source: { x: nums[0]!, y: nums[1]! },
    target: { x: nums[nums.length - 2]!, y: nums[nums.length - 1]! },
  }
}

// ---------------------------------------------------------------------------
// viewport math: content point p shows at  p * s + t  in the canvas
// ---------------------------------------------------------------------------

export interface View {
  s: number
  tx: number
  ty: number
}

export interface Size {
  w: number
  h: number
}

export const ZOOM_MIN = 0.1
export const ZOOM_MAX = 2
/** padding kept around the content when it is fitted / panned to an edge */
export const VIEW_PAD = 12

export function clampZoom(s: number, min = ZOOM_MIN, max = ZOOM_MAX): number {
  if (!Number.isFinite(s))
    return 1
  return Math.min(max, Math.max(min, s))
}

/**
 * Translation bounds on one axis: content larger than the viewport may move until its edge (plus
 * the padding) meets the viewport edge; smaller content may move anywhere inside the viewport.
 */
export function axisBounds(content: number, s: number, viewport: number, pad = VIEW_PAD): [number, number] {
  const a = pad
  const b = viewport - content * s - pad
  return a <= b ? [a, b] : [b, a]
}

/** keep the content reachable: never pan it out of sight */
export function clampView(v: View, content: Size, vp: Size, pad = VIEW_PAD): View {
  const [x0, x1] = axisBounds(content.w, v.s, vp.w, pad)
  const [y0, y1] = axisBounds(content.h, v.s, vp.h, pad)
  return { s: v.s, tx: Math.min(x1, Math.max(x0, v.tx)), ty: Math.min(y1, Math.max(y0, v.ty)) }
}

/** the whole graph in view, centred, never enlarged past `maxScale` (1: actual size) */
export function fitView(content: Size, vp: Size, pad = VIEW_PAD, maxScale = 1): View {
  if (content.w <= 0 || content.h <= 0 || vp.w <= 0 || vp.h <= 0)
    return { s: 1, tx: pad, ty: pad }
  const s = clampZoom(Math.min((vp.w - 2 * pad) / content.w, (vp.h - 2 * pad) / content.h, maxScale))
  return { s, tx: (vp.w - content.w * s) / 2, ty: (vp.h - content.h * s) / 2 }
}

/**
 * The lowest zoom a diagram opens at: 13 px labels stay ≥ 11 px and 11 px subtitles ≈ 9.4 px.
 * Below it (适应画布 can go lower, by choice) the boxes are too small to read.
 */
export const READABLE_ZOOM = 0.85

/**
 * The scale used to size the canvas: as wide as the canvas, never enlarged, never below `readable`
 * (labels become unreadable; pan instead).
 */
export function readableScale(contentW: number, vpW: number, readable = READABLE_ZOOM, pad = VIEW_PAD): number {
  if (contentW <= 0 || vpW <= 0)
    return 1
  return clampZoom(Math.min(1, Math.max(readable, (vpW - 2 * pad) / contentW)))
}

/**
 * 重置: the opening view. The whole graph (as 适应画布) when that is still readable; otherwise the
 * readable floor with the start of the flow in view — the left column (centred when the width fits),
 * the top of the graph; if the entry box (`anchor`, e.g. 代理端口) would then be below the fold, the
 * view is centred on it vertically instead (kept within the graph).
 */
export function homeView(content: Size, vp: Size, readable = READABLE_ZOOM, pad = VIEW_PAD, anchor?: { y: number, h: number } | null): View {
  const fit = fitView(content, vp, pad)
  if (fit.s >= readable - 1e-9)
    return fit
  const s = clampZoom(readable)
  const cw = content.w * s
  const ch = content.h * s
  const tx = cw + 2 * pad <= vp.w ? (vp.w - cw) / 2 : pad
  let ty = ch + 2 * pad <= vp.h ? (vp.h - ch) / 2 : pad
  if (anchor && ch + 2 * pad > vp.h && (anchor.y + anchor.h) * s + ty > vp.h - pad) {
    const [y0, y1] = axisBounds(content.h, s, vp.h, pad)
    ty = Math.min(y1, Math.max(y0, vp.h / 2 - (anchor.y + anchor.h / 2) * s))
  }
  return { s, tx, ty }
}

/** the canvas height for a diagram: its height at the opening scale, within [min, max] */
export function canvasHeight(content: Size, vpW: number, opts: { min: number, max: number, readable?: number, pad?: number }): number {
  const pad = opts.pad ?? VIEW_PAD
  const s = readableScale(content.w, vpW, opts.readable ?? READABLE_ZOOM, pad)
  const want = Math.ceil(content.h * s + 2 * pad)
  return Math.max(opts.min, Math.min(opts.max, want))
}

/** zoom to scale `next`, keeping the content point under canvas point (cx, cy) in place */
export function zoomAt(v: View, next: number, cx: number, cy: number, min = ZOOM_MIN, max = ZOOM_MAX): View {
  const s = clampZoom(next, min, max)
  const px = (cx - v.tx) / v.s
  const py = (cy - v.ty) / v.s
  return { s, tx: cx - px * s, ty: cy - py * s }
}

/** wheel delta → zoom factor (pixels, lines or pages; trackpad pinch arrives as ctrl+wheel) */
export function wheelZoomFactor(deltaY: number, deltaMode = 0, pageH = 800): number {
  const px = deltaMode === 1 ? deltaY * 16 : deltaMode === 2 ? deltaY * pageH : deltaY
  const step = Math.max(-120, Math.min(120, px))
  return Math.exp(-step * 0.0025)
}

/**
 * Plain wheel / trackpad scroll pans the graph like a scroll box. Returns the panned view, or null
 * when the graph cannot move that way (the page scrolls instead, as it would past a scroll box).
 */
export function wheelPan(v: View, dx: number, dy: number, content: Size, vp: Size, pad = VIEW_PAD): View | null {
  const next = clampView({ s: v.s, tx: v.tx - dx, ty: v.ty - dy }, content, vp, pad)
  // only scroll when the content overflows on that axis (a small graph does not swallow the page scroll)
  const overX = content.w * v.s + 2 * pad > vp.w
  const overY = content.h * v.s + 2 * pad > vp.h
  const moved = {
    s: v.s,
    tx: overX ? next.tx : v.tx,
    ty: overY ? next.ty : v.ty,
  }
  if (Math.abs(moved.tx - v.tx) < 0.5 && Math.abs(moved.ty - v.ty) < 0.5)
    return null
  return moved
}

/** pinch: scale by the finger-distance ratio and keep the content under the first midpoint under the current one */
export function pinchView(start: View, d0: number, d1: number, m0: { x: number, y: number }, m1: { x: number, y: number }, min = ZOOM_MIN, max = ZOOM_MAX): View {
  const s = clampZoom(start.s * (d0 > 0 ? d1 / d0 : 1), min, max)
  const px = (m0.x - start.tx) / start.s
  const py = (m0.y - start.ty) / start.s
  return { s, tx: m1.x - px * s, ty: m1.y - py * s }
}

/** pan the least so the content rect r is inside the viewport (with a margin); unchanged when it already is */
export function revealView(v: View, r: { x: number, y: number, w: number, h: number }, vp: Size, margin = 24): View {
  const left = r.x * v.s + v.tx
  const top = r.y * v.s + v.ty
  const right = left + r.w * v.s
  const bottom = top + r.h * v.s
  let { tx, ty } = v
  if (right - left + 2 * margin > vp.w)
    tx += margin - left
  else if (left < margin)
    tx += margin - left
  else if (right > vp.w - margin)
    tx -= right - (vp.w - margin)
  if (bottom - top + 2 * margin > vp.h)
    ty += margin - top
  else if (top < margin)
    ty += margin - top
  else if (bottom > vp.h - margin)
    ty -= bottom - (vp.h - margin)
  return { s: v.s, tx, ty }
}

export function sameView(a: View, b: View): boolean {
  return Math.abs(a.s - b.s) < 1e-4 && Math.abs(a.tx - b.tx) < 0.5 && Math.abs(a.ty - b.ty) < 0.5
}

/** "75%" */
export function zoomText(s: number): string {
  return `${Math.round(s * 100)}%`
}
