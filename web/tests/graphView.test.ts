import type { GraphNode } from '../src/utils/graphView.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  axisBounds,
  canvasHeight,
  clampView,
  clampZoom,
  fitView,
  homeView,
  nodeAttrs,
  nodeMarkup,
  nodeSignature,
  pathEnds,
  pinchView,
  READABLE_ZOOM,
  readableScale,
  revealView,
  sameView,
  VIEW_PAD,
  wheelPan,
  wheelZoomFactor,
  ZOOM_MAX,
  ZOOM_MIN,
  zoomAt,
  zoomText,
} from '../src/utils/graphView.ts'

const near = (a: number, b: number, eps = 1e-6) => assert.ok(Math.abs(a - b) < eps, `${a} ≈ ${b}`)
const node = (extra: Partial<GraphNode> = {}): GraphNode => ({
  id: 'n',
  x: 10,
  y: 20,
  w: 100,
  h: 40,
  cls: 'box tone-ok',
  title: '香港 01，3 台设备',
  button: true,
  pressed: false,
  body: [{ tag: 'rect', cls: 'r', attrs: { width: 100, height: 40, rx: 8 } }, { tag: 'text', attrs: { x: 12, y: 17 }, text: '香港 01' }],
  ...extra,
})

test('nodeMarkup: focusable button group with a <title> tip and the body', () => {
  const [root] = nodeMarkup(node())
  assert.equal(root!.tagName, 'g')
  assert.equal(root!.selector, 'body')
  assert.deepEqual(root!.attrs, { 'tabindex': 0, 'role': 'button', 'aria-label': '香港 01，3 台设备' })
  assert.deepEqual(root!.children![0], { tagName: 'title', textContent: '香港 01，3 台设备' })
  assert.deepEqual(root!.children![1], { tagName: 'rect', attrs: { width: 100, height: 40, rx: 8, class: 'r' } })
  assert.deepEqual(root!.children![2], { tagName: 'text', attrs: { x: 12, y: 17 }, textContent: '香港 01' })
  // aria overrides the tip as accessible name
  assert.equal(nodeMarkup(node({ aria: '另一个名字' }))[0]!.attrs!['aria-label'], '另一个名字')
})

test('nodeMarkup: plain and decorative nodes are not focusable; decoration is hidden from AT', () => {
  const plain = nodeMarkup(node({ button: false }))[0]!
  assert.equal(plain.attrs!.tabindex, undefined)
  assert.equal(plain.attrs!.role, undefined)
  const inert = nodeMarkup(node({ button: false, inert: true }))[0]!
  assert.equal(inert.attrs!['aria-hidden'], 'true')
  assert.equal(inert.attrs!['aria-label'], undefined)
  assert.equal(inert.children!.some(c => c.tagName === 'title'), false)
})

test('nodeAttrs: classes and aria-pressed are the dynamic part; signature ignores them', () => {
  assert.deepEqual(nodeAttrs(node()), { body: { 'class': 'sy-gnode is-button box tone-ok', 'aria-pressed': 'false' } })
  assert.deepEqual(nodeAttrs(node({ pressed: undefined, button: false, inert: true, cls: '' })), { body: { 'class': 'sy-gnode is-inert', 'aria-pressed': null } })
  // a selection / dimming change re-classes the node without re-rendering it
  assert.equal(nodeSignature(node()), nodeSignature(node({ cls: 'box is-dim', pressed: true, x: 999 })))
  // new text does re-render it
  assert.notEqual(nodeSignature(node()), nodeSignature(node({ title: '香港 02' })))
  assert.notEqual(nodeSignature(node()), nodeSignature(node({ w: 120 })))
})

test('pathEnds: first and last point of a routed path', () => {
  assert.deepEqual(pathEnds('M200,36 C235,36 235,90 270,90'), { source: { x: 200, y: 36 }, target: { x: 270, y: 90 } })
  assert.deepEqual(pathEnds('M1.5,-2 C3,4 5,6 7.25,8 M7,8 C1,1 1,1 9e1,10'), { source: { x: 1.5, y: -2 }, target: { x: 90, y: 10 } })
  assert.deepEqual(pathEnds(''), { source: { x: 0, y: 0 }, target: { x: 0, y: 0 } })
})

test('clampZoom / zoomText', () => {
  assert.equal(clampZoom(0.01), ZOOM_MIN)
  assert.equal(clampZoom(9), ZOOM_MAX)
  assert.equal(clampZoom(Number.NaN), 1)
  assert.equal(clampZoom(0.5, 0.6, 1), 0.6)
  assert.equal(zoomText(0.756), '76%')
})

test('readableScale: as wide as the canvas, never enlarged, never below the readable floor', () => {
  assert.equal(READABLE_ZOOM, 0.85)
  // 13 px labels stay at least 11 px
  assert.ok(13 * READABLE_ZOOM >= 11)
  assert.equal(readableScale(1270, 360), READABLE_ZOOM)
  near(readableScale(1100, 1000), (1000 - 2 * VIEW_PAD) / 1100)
  assert.equal(readableScale(400, 1000), 1)
  assert.equal(readableScale(0, 100), 1)
})

test('homeView: the whole graph when that is readable, otherwise the floor with the start in view', () => {
  // fits at 1: centred both ways
  assert.deepEqual(homeView({ w: 400, h: 200 }, { w: 1000, h: 400 }), { s: 1, tx: 300, ty: 100 })
  // fits at 0.9 (≥ floor): exactly 适应画布
  const nine = homeView({ w: 1000, h: 300 }, { w: 900 + 2 * VIEW_PAD, h: 400 })
  assert.deepEqual(nine, fitView({ w: 1000, h: 300 }, { w: 900 + 2 * VIEW_PAD, h: 400 }))
  near(nine.s, 0.9)
  // 适应画布 would be 64 %: open at the floor instead, left column and top in view
  const big = homeView({ w: 1270, h: 900 }, { w: 820, h: 600 })
  assert.deepEqual(big, { s: READABLE_ZOOM, tx: VIEW_PAD, ty: VIEW_PAD })
  assert.ok(fitView({ w: 1270, h: 900 }, { w: 820, h: 600 }).s < READABLE_ZOOM)
  // a phone: floor, left edge, top
  assert.deepEqual(homeView({ w: 1270, h: 900 }, { w: 360, h: 500 }), { s: READABLE_ZOOM, tx: VIEW_PAD, ty: VIEW_PAD })
  // narrow but tall: centred horizontally at the floor
  const tall = homeView({ w: 300, h: 3000 }, { w: 1000, h: 500 })
  assert.equal(tall.s, READABLE_ZOOM)
  near(tall.tx, (1000 - 300 * READABLE_ZOOM) / 2)
  assert.equal(tall.ty, VIEW_PAD)
  // custom floor
  assert.equal(homeView({ w: 4000, h: 100 }, { w: 400, h: 300 }, 0.5).s, 0.5)
})

test('homeView: an entry box below the fold is centred vertically (within the graph)', () => {
  const c = { w: 1270, h: 2000 }
  const vp = { w: 820, h: 600 }
  // entry in the middle of a tall graph: centred on it
  const mid = homeView(c, vp, READABLE_ZOOM, VIEW_PAD, { y: 980, h: 40 })
  near((1000 * READABLE_ZOOM) + mid.ty, 300)
  assert.equal(mid.tx, VIEW_PAD)
  // entry already visible at the top: stays top-aligned
  assert.equal(homeView(c, vp, READABLE_ZOOM, VIEW_PAD, { y: 100, h: 40 }).ty, VIEW_PAD)
  // entry near the bottom: clamped so the graph's bottom edge meets the canvas
  const low = homeView(c, vp, READABLE_ZOOM, VIEW_PAD, { y: 1980, h: 20 })
  near(low.ty, 600 - 2000 * READABLE_ZOOM - VIEW_PAD)
  // a graph that fits keeps the full fit, anchor or not
  assert.deepEqual(homeView({ w: 400, h: 200 }, { w: 1000, h: 400 }, READABLE_ZOOM, VIEW_PAD, { y: 100, h: 40 }), { s: 1, tx: 300, ty: 100 })
})

test('canvasHeight: the graph height at its opening scale, within bounds', () => {
  assert.equal(canvasHeight({ w: 500, h: 300 }, 1000, { min: 200, max: 700 }), 300 + 2 * VIEW_PAD)
  assert.equal(canvasHeight({ w: 500, h: 3000 }, 1000, { min: 200, max: 700 }), 700)
  assert.equal(canvasHeight({ w: 500, h: 40 }, 1000, { min: 200, max: 700 }), 200)
  // scaled down to the readable floor on a narrow canvas: 0.85 × 500
  assert.equal(canvasHeight({ w: 2000, h: 500 }, 360, { min: 100, max: 900 }), Math.ceil(500 * READABLE_ZOOM + 2 * VIEW_PAD))
  assert.equal(canvasHeight({ w: 2000, h: 500 }, 360, { min: 100, max: 900, readable: 0.6 }), 300 + 2 * VIEW_PAD)
})

test('fitView: whole graph in view, centred, not enlarged', () => {
  const v = fitView({ w: 2000, h: 1000 }, { w: 1000, h: 600 })
  near(v.s, (1000 - 2 * VIEW_PAD) / 2000)
  near(v.tx, (1000 - 2000 * v.s) / 2)
  near(v.ty, (600 - 1000 * v.s) / 2)
  assert.equal(fitView({ w: 100, h: 50 }, { w: 1000, h: 600 }).s, 1)
  assert.equal(fitView({ w: 100, h: 50 }, { w: 1000, h: 600 }, VIEW_PAD, 1.5).s, 1.5)
  assert.equal(fitView({ w: 1000, h: 50 }, { w: 1000 + 2 * VIEW_PAD, h: 600 }, VIEW_PAD, 1.5).s, 1)
  // a huge graph never fits below ZOOM_MIN
  assert.equal(fitView({ w: 100000, h: 100 }, { w: 300, h: 300 }).s, ZOOM_MIN)
  assert.deepEqual(fitView({ w: 0, h: 0 }, { w: 300, h: 300 }), { s: 1, tx: VIEW_PAD, ty: VIEW_PAD })
})

test('clampView: the graph can be panned to its edges but never out of sight', () => {
  assert.deepEqual(axisBounds(1000, 1, 500), [500 - 1000 - VIEW_PAD, VIEW_PAD])
  assert.deepEqual(axisBounds(100, 1, 500), [VIEW_PAD, 500 - 100 - VIEW_PAD])
  const c = { w: 1000, h: 800 }
  const vp = { w: 500, h: 400 }
  assert.deepEqual(clampView({ s: 1, tx: 300, ty: 300 }, c, vp), { s: 1, tx: VIEW_PAD, ty: VIEW_PAD })
  assert.deepEqual(clampView({ s: 1, tx: -5000, ty: -5000 }, c, vp), { s: 1, tx: 500 - 1000 - VIEW_PAD, ty: 400 - 800 - VIEW_PAD })
  // a small graph moves freely inside the canvas
  assert.deepEqual(clampView({ s: 1, tx: 50, ty: 60 }, { w: 100, h: 100 }, vp), { s: 1, tx: 50, ty: 60 })
})

test('zoomAt: the point under the cursor stays put', () => {
  const v = { s: 1, tx: 20, ty: 30 }
  const z = zoomAt(v, 2, 220, 130)
  assert.equal(z.s, 2)
  // content point under (220,130) before: (200,100); after: 200*2+tx = 220
  near(200 * z.s + z.tx, 220)
  near(100 * z.s + z.ty, 130)
  assert.equal(zoomAt(v, 100, 0, 0).s, ZOOM_MAX)
})

test('wheelZoomFactor: up zooms in, down out, lines and pages normalised, bounded per event', () => {
  assert.ok(wheelZoomFactor(-100) > 1)
  assert.ok(wheelZoomFactor(100) < 1)
  near(wheelZoomFactor(-3, 1), wheelZoomFactor(-48, 0))
  near(wheelZoomFactor(-1, 2, 800), wheelZoomFactor(-5000))
  near(wheelZoomFactor(0), 1)
})

test('wheelPan: scrolls an overflowing graph, hands the wheel back at its edge or when it fits', () => {
  const c = { w: 1000, h: 1000 }
  const vp = { w: 500, h: 400 }
  const v = { s: 1, tx: VIEW_PAD, ty: VIEW_PAD }
  assert.deepEqual(wheelPan(v, 0, 100, c, vp), { s: 1, tx: VIEW_PAD, ty: VIEW_PAD - 100 })
  // already at the top: scrolling up goes to the page
  assert.equal(wheelPan(v, 0, -100, c, vp), null)
  // a graph that fits never swallows the page scroll
  assert.equal(wheelPan({ s: 1, tx: 100, ty: 100 }, 0, 100, { w: 200, h: 200 }, vp), null)
})

test('pinchView: scale by finger distance, content follows the midpoint', () => {
  const start = { s: 1, tx: 0, ty: 0 }
  const v = pinchView(start, 100, 200, { x: 50, y: 50 }, { x: 80, y: 60 })
  assert.equal(v.s, 2)
  near(50 * v.s + v.tx, 80)
  near(50 * v.s + v.ty, 60)
  assert.equal(pinchView(start, 0, 50, { x: 0, y: 0 }, { x: 0, y: 0 }).s, 1)
})

test('revealView: minimal pan to bring a box in, none when it is visible', () => {
  const vp = { w: 400, h: 300 }
  const v = { s: 1, tx: 0, ty: 0 }
  assert.ok(sameView(revealView(v, { x: 100, y: 100, w: 50, h: 40 }, vp), v))
  const below = revealView(v, { x: 100, y: 600, w: 50, h: 40 }, vp, 24)
  near(below.ty, -(640 - (300 - 24)))
  near(below.tx, 0)
  const left = revealView({ s: 2, tx: 0, ty: 0 }, { x: -50, y: 10, w: 20, h: 20 }, vp, 10)
  near(-50 * 2 + left.tx, 10)
  // taller than the viewport: its top edge goes to the margin
  const tall = revealView(v, { x: 0, y: 500, w: 10, h: 900 }, vp, 24)
  near(500 + tall.ty, 24)
})
