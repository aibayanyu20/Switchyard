import type { ConfigGraphResponse, Finding, GraphExit, GraphRule, SimResult } from '../src/api/types.ts'
import type { GraphEl, GraphNode, GraphScene } from '../src/utils/graphView.ts'
import type { SimLookup } from '../src/utils/simFlow.ts'
import type { TopoBox, TopoEdge, TopoLayout } from '../src/utils/topology.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { guessExit, layoutConfigGraph } from '../src/utils/configGraph.ts'
import { exitNodeId, ruleAria, ruleFlowScene, ruleNodeId, simFlowScene, topoBoxAria, topologyScene } from '../src/utils/graphScenes.ts'
import { nodeAttrs, nodeMarkup } from '../src/utils/graphView.ts'
import { layoutSimFlow } from '../src/utils/simFlow.ts'

const byId = (s: GraphScene, id: string) => s.nodes.find(n => n.id === id)
const texts = (els: readonly GraphEl[]): string[] => els.flatMap(e => [...(e.text !== undefined ? [e.text] : []), ...texts(e.children ?? [])])
const classesOf = (els: readonly GraphEl[]): string[] => els.flatMap(e => [...(e.cls ? [e.cls] : []), ...classesOf(e.children ?? [])])
/** every scene must be renderable: unique ids, finite geometry, edges with a path */
function assertValid(s: GraphScene) {
  const ids = [...s.nodes.map(n => n.id), ...s.edges.map(e => e.id)]
  assert.equal(new Set(ids).size, ids.length, 'unique cell ids')
  for (const n of s.nodes) {
    for (const v of [n.x, n.y, n.w, n.h])
      assert.ok(Number.isFinite(v), `${n.id} geometry`)
    nodeMarkup(n)
    nodeAttrs(n)
  }
  for (const e of s.edges)
    assert.match(e.d, /^M/, `${e.id} path`)
  assert.ok(s.width > 0 && s.height > 0)
}

// ---------------------------------------------------------------------------
// 线路
// ---------------------------------------------------------------------------

function box(id: string, extra: Partial<TopoBox> = {}): TopoBox {
  return { id, col: 'client', x: 0, y: 16, w: 200, h: 40, kind: 'client', label: '我的电脑', title: '我的电脑', sub: '代理 · 在线', tone: 'proxy', dim: false, active: false, online: true, dashed: false, selectable: true, ...extra }
}
function edge(id: string, extra: Partial<TopoEdge> = {}): TopoEdge {
  return { id, from: 'a', to: 'b', d: 'M200,36 C235,36 235,90 270,90', width: 2, tone: 'idle', animated: false, dim: false, overlay: false, ...extra }
}
const topo: TopoLayout = {
  width: 1070,
  height: 300,
  boxes: [
    box('device:1', { active: true }),
    box('device:2', { tone: 'both', online: false, sub: '代理 + 旁路由 · 离线', dim: true }),
    box('collapsed', { kind: 'collapsed', selectable: false, label: '另有 70 台离线设备', title: '另有 70 台离线设备', sub: '点击展开', tone: 'faint', online: false }),
    box('layer:device', { col: 'layer', kind: 'layer', tone: 'device', x: 490, label: '设备规则', title: '设备规则', sub: '', online: false, selectable: false }),
    box('out:node:1', { col: 'outbound', kind: 'outbound', tone: 'node', x: 700, label: '香港 01', title: '香港 01', sub: '3 台 · 12 连接', dashed: true }),
  ],
  edges: [
    edge('a', { dim: true }),
    edge('b', { tone: 'live', animated: true, width: 3 }),
    edge('ov', { overlay: true, tone: 'focus', animated: true, width: 4, label: '1.2 MB/s', lx: 500, ly: 80 }),
  ],
}

test('topologyScene: boxes keep their geometry, text, classes and tips', () => {
  const s = topologyScene(topo)
  assertValid(s)
  assert.equal(s.width, 1070)
  const d1 = byId(s, 'device:1')!
  assert.deepEqual([d1.x, d1.y, d1.w, d1.h], [0, 16, 200, 40])
  assert.equal(d1.cls, 'topo-box kind-client tone-proxy is-active')
  assert.equal(d1.title, '我的电脑，代理 · 在线')
  assert.equal(d1.button, true)
  assert.equal(d1.pressed, true)
  assert.deepEqual(texts(d1.body), ['我的电脑', '代理 · 在线'])
  assert.ok(classesOf(d1.body).includes('online-dot'))
  assert.ok(classesOf(d1.body).includes('stripe stripe-proxy'))
  // 代理 + 旁路由: two half stripes; offline: no dot, is-off
  const d2 = byId(s, 'device:2')!
  assert.match(d2.cls, /is-dim/)
  assert.match(d2.cls, /is-off/)
  assert.deepEqual(classesOf(d2.body).filter(c => c.startsWith('stripe')), ['stripe stripe-proxy', 'stripe stripe-gateway'])
  assert.ok(!classesOf(d2.body).includes('online-dot'))
  // the collapsed box is a button without a pressed state; layers are not buttons
  assert.equal(byId(s, 'collapsed')!.button, true)
  assert.equal(byId(s, 'collapsed')!.pressed, undefined)
  assert.equal(byId(s, 'layer:device')!.button, false)
  assert.deepEqual(texts(byId(s, 'layer:device')!.body), ['设备规则'])
  assert.match(byId(s, 'out:node:1')!.cls, /is-dashed/)
  assert.equal(topoBoxAria({ title: 'x', sub: '' }), 'x')
})

test('topologyScene: dimmed edges under live ones under boxes under the overlay and its label', () => {
  const s = topologyScene(topo)
  const z = (id: string) => (s.edges.find(e => e.id === id) ?? byId(s, id))!.z!
  assert.ok(z('e:a') < z('e:b'))
  assert.ok(z('e:b') < z('device:1'))
  assert.ok(z('device:1') < z('e:ov'))
  assert.ok(z('e:ov') < z('lbl:ov'))
  assert.equal(s.edges.find(e => e.id === 'e:a')!.cls, 'topo-edge tone-idle is-dim')
  assert.equal(s.edges.find(e => e.id === 'e:b')!.cls, 'topo-edge tone-live is-flow')
  assert.equal(s.edges.find(e => e.id === 'e:b')!.width, 3)
  const ov = s.edges.find(e => e.id === 'e:ov')!
  assert.equal(ov.cls, 'topo-edge tone-focus is-overlay is-flow')
  assert.equal(ov.width, 3)
  // the 「约 …」 label: decoration centred on (lx, ly) with its baseline at ly
  const lbl = byId(s, 'lbl:ov')!
  assert.equal(lbl.inert, true)
  assert.deepEqual(texts(lbl.body), ['约 1.2 MB/s'])
  assert.equal(lbl.x + Number(lbl.body[0]!.attrs!.x), 500)
  assert.equal(lbl.y + Number(lbl.body[0]!.attrs!.y), 80)
})

test('topologyScene: 300 devices stay one node each (no per-frame work in the scene)', () => {
  const boxes = Array.from({ length: 300 }, (_, i) => box(`device:${i}`, { y: 16 + i * 48 }))
  const s = topologyScene({ width: 1070, height: 16 + 300 * 48, boxes, edges: boxes.map(b => edge(b.id)) })
  assertValid(s)
  assert.equal(s.nodes.length, 300)
  assert.equal(s.edges.length, 300)
})

// ---------------------------------------------------------------------------
// 规则走向
// ---------------------------------------------------------------------------

function exit(ref: string, extra: Partial<GraphExit> = {}): GraphExit {
  return { ...guessExit(ref), health: 'ok', ...extra }
}
function rule(n: number, exitRef: string, extra: Partial<GraphRule> = {}): GraphRule {
  return { n, layer: 'device', layerIndex: n - 1, label: `设备规则 #${n}`, summary: `访问 r${n}.com 时`, exit: exitRef, backups: [], findings: [], dead: false, ...extra }
}
const finding: Finding = { id: 'f1', kind: 'k', severity: 'warn', category: 'conflict', scope: { type: 'device', id: 1, name: 'd' }, rules: [], title: 'f1', detail: '', fix: '' }
const graph: ConfigGraphResponse = {
  subject: { kind: 'device', id: 5, name: '我的电脑', via: ['proxy'] },
  rules: [
    rule(1, 'node:1', { dns: { kind: 'remote', label: '远端解析', leak: false }, findings: ['f1'] }),
    rule(2, 'direct', { dns: { kind: 'direct', label: '本地', leak: true } }),
    rule(3, 'block', { dead: true }),
    rule(4, 'node:1', { layer: 'default', summary: '' }),
  ],
  exits: [exit('node:1', { label: '美国', server: { id: 7, name: '洛杉矶' } }), exit('direct'), exit('block', { health: 'down' })],
  findings: [finding],
}

test('ruleFlowScene: rules and exits are buttons, lines carry a tip, heads are decoration', () => {
  const l = layoutConfigGraph(graph)
  const s = ruleFlowScene(l)
  assertValid(s)
  assert.deepEqual(s.nodes.filter(n => n.inert).map(n => texts(n.body)[0]), l.heads.map(h => h.text))
  const r1 = byId(s, ruleNodeId(1))!
  const b1 = l.rules[0]!
  assert.deepEqual([r1.x, r1.y, r1.w, r1.h], [b1.x, b1.y, b1.w, b1.h])
  assert.equal(r1.button, true)
  assert.equal(r1.title, ruleAria(b1))
  assert.match(r1.title!, /有警告问题/)
  // n, tag, label, the severity glyph and the DNS chip, as the SVG had them
  assert.deepEqual(texts(r1.body), ['!', '1', b1.tag, b1.label, b1.dns!.text])
  assert.ok(classesOf(r1.body).includes('cg-sev sev-warn'))
  assert.ok(classesOf(byId(s, ruleNodeId(2))!.body).includes('cg-dns is-leak'))
  assert.match(byId(s, ruleNodeId(3))!.cls, /is-dead/)
  assert.match(byId(s, ruleNodeId(3))!.title!, /不会生效/)
  for (const e of l.exits) {
    const n = byId(s, exitNodeId(e.ref))!
    assert.equal(n.button, true)
    assert.match(n.cls, new RegExp(`tone-${e.tone} health-${e.health}`))
  }
  for (const ln of l.lines) {
    const n = byId(s, `line:${ln.id}`)!
    assert.equal(n.button, undefined)
    assert.equal(n.title, ln.title)
  }
  assert.equal(s.edges.length, l.edges.length)
})

test('ruleFlowScene: focus marks the active box, dims the rest, raises the hot edges', () => {
  const s = ruleFlowScene(layoutConfigGraph(graph, { focus: { rule: 2 } }))
  const r2 = byId(s, ruleNodeId(2))!
  assert.match(r2.cls, /is-active/)
  assert.equal(r2.pressed, true)
  assert.equal(byId(s, ruleNodeId(1))!.pressed, false)
  assert.match(byId(s, ruleNodeId(1))!.cls, /is-dim/)
  const hot = s.edges.filter(e => e.cls.includes('is-hot'))
  assert.ok(hot.length > 0)
  assert.ok(hot.every(e => e.z === 2))
  assert.ok(s.edges.filter(e => !e.cls.includes('is-hot')).every(e => e.z === 1))
})

// ---------------------------------------------------------------------------
// 模拟请求
// ---------------------------------------------------------------------------

const look: SimLookup = {
  outboundLabel: ref => ({ 'direct': '直连', 'block': '拦截', 'node:1': '香港 01' } as Record<string, string>)[ref] ?? ref,
  node: id => (id === 1 ? { name: '香港 01', server: 'hk.example.com', protocol: 'vless' } : undefined),
  relay: () => undefined,
}
function res(p: Partial<SimResult>): SimResult {
  return { target: 'x', via: 'proxy', host: 'x', port: 443, isIp: false, ruleIndex: -1, outbound: 'direct', reason: '无规则命中，使用默认出口', uncertain: [], layer: 'default', layerIndex: -1, effectiveIndex: -1, uncertainEffective: [], ...p } as SimResult
}
const flow = layoutSimFlow([
  res({ target: 'chatgpt.com', host: 'chatgpt.com', outbound: 'node:1', layer: 'global', layerIndex: 0, effectiveIndex: 3, reason: '命中全局规则 #1：域名后缀 "chatgpt.com"' }),
  res({ target: 'ads.example', host: 'ads.example', outbound: 'block', layer: 'device', layerIndex: 0, effectiveIndex: 0, reason: '命中规则 #1：geosite:ads' }),
  res({ target: 'example.org', host: 'example.org', uncertainEffective: [2] }),
], '我的电脑', 'proxy', look)

test('simFlowScene: one coloured path per target, target boxes are buttons with a swatch', () => {
  const s = simFlowScene(flow, null)
  assertValid(s)
  assert.deepEqual(s.edges.map(e => e.cls), ['sim-path slot-0', 'sim-path slot-1', 'sim-path slot-2 is-unc'])
  assert.deepEqual(s.nodes.filter(n => n.inert).map(n => texts(n.body)[0]), flow.cols.map(c => c.title))
  const t0 = byId(s, 't:0')!
  assert.equal(t0.button, true)
  assert.equal(t0.pressed, false)
  assert.ok(classesOf(t0.body).includes('sim-swatch slot-0'))
  assert.equal(byId(s, 'entry')!.button, false)
  assert.match(byId(s, 'out:block')!.cls, /tone-bad/)
  assert.match(byId(s, 't:2')!.cls, /tone-warn/)
})

test('simFlowScene: an active target dims the others, a pinned one is pressed', () => {
  const s = simFlowScene(flow, 1, 1)
  assert.deepEqual(s.edges.map(e => e.cls), ['sim-path slot-0 is-dim', 'sim-path slot-1 is-active', 'sim-path slot-2 is-dim is-unc'])
  assert.equal(s.edges[1]!.z, 2)
  assert.match(byId(s, 't:1')!.cls, /is-active/)
  assert.equal(byId(s, 't:1')!.pressed, true)
  assert.match(byId(s, 't:0')!.cls, /is-dim/)
  // the shared entry box carries every target: never dimmed
  assert.doesNotMatch(byId(s, 'entry')!.cls, /is-dim/)
  // hover alone (nothing pinned) previews without pressing
  assert.equal(byId(simFlowScene(flow, 1, null), 't:1')!.pressed, false)
})

test('every scene node is a GraphNode the canvas can render', () => {
  const all: GraphNode[] = [...topologyScene(topo).nodes, ...ruleFlowScene(layoutConfigGraph(graph)).nodes, ...simFlowScene(flow, null).nodes]
  for (const n of all) {
    const root = nodeMarkup(n)[0]!
    assert.equal(root.selector, 'body')
    assert.equal(root.attrs!.tabindex === 0, !!n.button, n.id)
  }
})
