import type { TopoClient, TopoFlow, TopologyResponse, TopoOutbound, TopoRelay, TopoStats } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  bezier,
  COL,
  COL_RELAY,
  edgeWidth,
  formatFlow,
  formatRate,
  layoutTopology,
  modeLabel,
  outboundLabelOf,
  PAD,
  topologyText,
  truncate,
  unknownState,
} from '../src/utils/topology.ts'

const zero: TopoStats = { connections: 0, upload: 0, download: 0, upRate: 0, downRate: 0 }

function stats(connections: number, downRate = 0): TopoStats {
  return { ...zero, connections, downRate }
}

function out(ref: TopoOutbound['ref'], label: string, extra: Partial<TopoOutbound> = {}): TopoOutbound {
  const kind = ref === 'direct' ? 'direct' : ref === 'block' ? 'block' : 'node'
  return { ref, kind, label, enabled: true, missing: false, latencyMs: null, clients: 0, totals: zero, ...extra }
}

function device(id: number, extra: Partial<TopoClient> = {}): TopoClient {
  return {
    id: `device:${id}`,
    kind: 'device',
    deviceId: id,
    name: `设备${id}`,
    username: `d${id}`,
    mode: 'proxy',
    enabled: true,
    online: true,
    inbounds: ['proxy'],
    routes: [{ outbound: 'direct', layer: 'default', rules: 0, first: -1 }],
    live: [],
    totals: zero,
    ...extra,
  }
}

function topo(clients: TopoClient[], extra: Partial<TopologyResponse> = {}): TopologyResponse {
  return {
    live: { available: true, polledAt: '2026-11-28T11:40:02Z', intervalSec: 10, unmapped: 0 },
    inbounds: [{ id: 'proxy', label: '代理端口', listen: '0.0.0.0', port: 1080, enabled: true, active: true, error: '' }],
    clients,
    outbounds: [out('direct', '直连')],
    summary: { devices: clients.length, online: 0, discovered: 0, discoveredHidden: 0, nodes: 0, unusedNodes: 0, totals: zero },
    ...extra,
  }
}

const flow = (outbound: TopoFlow['outbound'], via: TopoFlow['via'], connections: number, downRate = 0): TopoFlow => ({ outbound, via, ...stats(connections, downRate) })

/** A richer fixture: 3 devices, node 3 + block, gateway inbound. */
function rich(): TopologyResponse {
  const a = device(1, {
    name: 'laptop',
    routes: [
      { outbound: 'node:3', layer: 'device', rules: 2, first: 0 },
      { outbound: 'block', layer: 'global', rules: 1, first: 2 },
      { outbound: 'direct', layer: 'default', rules: 0, first: -1 },
    ],
    live: [flow('direct', 'proxy', 1, 100), flow('node:3', 'proxy', 3, 12_700)],
    totals: stats(4, 12_800),
  })
  const b = device(2, { name: 'tv', mode: 'gateway', inbounds: ['gateway'], routes: [{ outbound: 'direct', layer: 'default', rules: 0, first: -1 }] })
  const c = device(4, { name: 'off', enabled: false, routes: [], online: false })
  return topo([a, b, c], {
    inbounds: [
      { id: 'proxy', label: '代理端口', listen: '0.0.0.0', port: 1080, enabled: true, active: true, error: '' },
      { id: 'gateway', label: '旁路由', listen: '', enabled: true, active: false, error: '预检未通过' },
    ],
    outbounds: [out('direct', '直连', { clients: 2, totals: stats(1) }), out('node:3', '香港-01', { nodeId: 3, clients: 1, totals: stats(3) }), out('block', '拦截', { clients: 1 })],
  })
}

const ids = (xs: { id: string }[]) => xs.map(x => x.id)

test('layoutTopology is deterministic', () => {
  const t = rich()
  assert.deepEqual(layoutTopology(t, { selected: 'device:1' }), layoutTopology(t, { selected: 'device:1' }))
  assert.deepEqual(layoutTopology(t, {}), layoutTopology(t, {}))
})

test('box counts per column', () => {
  const empty = layoutTopology(topo([]), {})
  assert.deepEqual(ids(empty.boxes), ['in:proxy', 'layer:device', 'layer:node', 'layer:global', 'layer:default', 'out:direct', 'internet'])
  assert.equal(empty.edges.length, 1) // direct → internet
  assert.equal(empty.width, 1070 + 2 * PAD)

  const one = layoutTopology(topo([device(1)]), {})
  assert.equal(one.boxes.filter(b => b.col === 'client').length, 1)

  const many = Array.from({ length: 50 }, (_, i) => device(i + 1))
  const l = layoutTopology(topo(many), {})
  assert.equal(l.boxes.filter(b => b.col === 'client').length, 50)
  assert.equal(l.height, 50 * 48 - 8 + 2 * PAD)
  // shorter columns are centred
  const layers = l.boxes.filter(b => b.col === 'layer')
  const top = layers[0]!.y
  const bottom = layers[3]!.y + 40
  assert.equal(top - PAD, l.height - PAD - bottom)

  const compact = layoutTopology(topo([device(1)]), { compact: true })
  assert.ok(!compact.boxes.some(b => b.col === 'internet'))
  assert.equal(compact.width, 900 + 2 * PAD)
})

test('collapse offline devices', () => {
  const cs = Array.from({ length: 70 }, (_, i) => device(i + 1, { online: i < 10 }))
  const l = layoutTopology(topo(cs), {})
  const clients = l.boxes.filter(b => b.col === 'client')
  assert.equal(clients.length, 11)
  const col = clients.find(b => b.id === 'collapsed')!
  assert.equal(col.label, '离线设备 60 台')
  assert.equal(clients.at(-1)!.id, 'collapsed')
  assert.equal(layoutTopology(topo(cs), { collapseOfflineOver: Infinity }).boxes.filter(b => b.col === 'client').length, 70)
  // under the threshold nothing collapses
  assert.equal(layoutTopology(topo(cs.slice(0, 60)), {}).boxes.filter(b => b.col === 'client').length, 60)
})

test('hidden discovered clients get a "more" box with no edges', () => {
  const t = topo([
    device(1),
    { ...device(0), id: 'discovered:192.168.1.9', kind: 'discovered', deviceId: undefined, name: '192.168.1.9', mode: 'gateway', inbounds: ['gateway'], routes: [] },
    { ...device(0), id: 'unknown', kind: 'unknown', deviceId: undefined, name: '其他设备（默认策略）', mode: 'gateway', inbounds: ['gateway'] },
  ])
  t.summary.discoveredHidden = 5
  const l = layoutTopology(t, {})
  assert.deepEqual(ids(l.boxes.filter(b => b.col === 'client')), ['device:1', 'discovered:192.168.1.9', 'discovered-more', 'unknown'])
  assert.equal(l.boxes.find(b => b.id === 'discovered-more')!.label, '其他 5 台未登记')
  assert.ok(!l.edges.some(e => e.from === 'discovered-more' || e.to === 'discovered-more'))
})

/** An iPad with live traffic and the idle 其他设备 policy, both going direct by default. */
function withPolicy(policy: Partial<TopoClient> = {}): TopologyResponse {
  const ipad = device(1, { name: 'iPad', mode: 'gateway', inbounds: ['gateway'], live: [flow('direct', 'gateway', 2), flow('node:3', 'gateway', 1)], totals: stats(3) })
  const unknown: TopoClient = { ...device(0), id: 'unknown', kind: 'unknown', deviceId: undefined, name: '其他设备（默认策略）', mode: 'gateway', online: false, inbounds: ['gateway'], ...policy }
  return topo([ipad, unknown], {
    inbounds: [{ id: 'gateway', label: '旁路由', listen: '10.0.0.2', enabled: true, active: true, error: '' }],
    outbounds: [out('direct', '直连', { totals: stats(2) }), out('node:3', '香港-01', { nodeId: 3, totals: stats(1) })],
  })
}

test('其他设备 policy box: pale and not counted while nobody uses it', () => {
  const box = (t: TopologyResponse, id: string) => layoutTopology(t).boxes.find(b => b.id === id)!
  const idle = withPolicy()
  assert.equal(box(idle, 'unknown').label, '其他设备（默认策略）')
  assert.equal(box(idle, 'unknown').sub, '目前没有设备在用')
  assert.equal(box(idle, 'unknown').idle, true)
  assert.equal(box(idle, 'layer:default').sub, '1 台在用')
  assert.ok(!box(idle, 'device:1').idle)
  assert.equal(topologyText(idle)[1]!.stateText, '目前没有设备在用')
  assert.equal(topologyText(idle)[0]!.stateText, '')

  const used = withPolicy({ online: true, live: [flow('direct', 'gateway', 2)], totals: stats(2) })
  assert.equal(box(used, 'unknown').sub, '未登记的设备 · 2 连接')
  assert.equal(box(used, 'unknown').idle, false)
  assert.equal(box(used, 'layer:default').sub, '2 台在用')

  // no live data or a blocking policy: never claim that nobody uses it
  assert.deepEqual(unknownState(idle.clients[1]!, false), { text: '未登记的设备走这里', idle: false })
  const block = withPolicy({ routes: [{ outbound: 'block', layer: 'default', rules: 0, first: -1 }] })
  assert.deepEqual(unknownState(block.clients[1]!, true), { text: '未登记的设备一律拦截', idle: false })
})

test('a selected client does not light up other clients\' traffic on shared lines', () => {
  const edge = (selected: string | null) => layoutTopology(withPolicy(), { selected }).edges.find(e => e.id === 'out:direct>internet')!
  assert.equal(edge(null).animated, true)
  // on the path, but the traffic there is the iPad's
  assert.equal(edge('unknown').tone, 'focus')
  assert.equal(edge('unknown').animated, false)
  assert.equal(edge('unknown').width, edgeWidth(0))
  assert.equal(edge('device:1').animated, true)
  assert.equal(edge('device:1').width, edgeWidth(2))
})

test('selecting a device dims the rest and overlays its live flows', () => {
  const l = layoutTopology(rich(), { selected: 'device:1' })
  const dimmed = ids(l.boxes.filter(b => b.dim)).sort()
  assert.deepEqual(dimmed, ['device:2', 'device:4', 'in:gateway', 'layer:node'].sort())
  assert.ok(l.boxes.find(b => b.id === 'device:1')!.active)
  const overlay = l.edges.filter(e => e.overlay)
  assert.equal(overlay.length, 2)
  assert.deepEqual(overlay.map(e => e.label), [formatFlow(stats(1, 100)), formatFlow(stats(3, 12_700))])
  assert.deepEqual(overlay.map(e => e.to), ['out:direct', 'out:node:3'])
  assert.ok(overlay.every(e => e.tone === 'focus'))
  const focus = l.edges.filter(e => !e.overlay && e.tone === 'focus').map(e => e.id)
  assert.ok(focus.includes('device:1>in:proxy'))
  assert.ok(focus.includes('layer:device>out:node:3'))
  assert.ok(focus.includes('out:node:3>internet'))
  // the block route stays red, and is on the path (not dimmed)
  const blockEdge = l.edges.find(e => e.id === 'layer:global>out:block')!
  assert.equal(blockEdge.tone, 'block')
  assert.equal(blockEdge.dim, false)
  // tv's edge is dimmed
  assert.ok(l.edges.find(e => e.id === 'device:2>in:gateway')!.dim)
})

test('selecting an outbound keeps only clients that route or flow to it', () => {
  const t = rich()
  // device 2 has no route to node 3 but a live flow
  t.clients[1]!.live = [flow('node:3', 'gateway', 1)]
  const l = layoutTopology(t, { selected: 'out:node:3' })
  const kept = ids(l.boxes.filter(b => !b.dim && b.col === 'client'))
  assert.deepEqual(kept, ['device:1', 'device:2'])
  assert.ok(l.boxes.find(b => b.id === 'out:direct')!.dim)
  assert.ok(!l.boxes.find(b => b.id === 'layer:device')!.dim)
  assert.ok(l.boxes.find(b => b.id === 'layer:default')!.dim)

  const only = layoutTopology(rich(), { selected: 'out:node:3' })
  assert.deepEqual(ids(only.boxes.filter(b => !b.dim && b.col === 'client')), ['device:1'])
})

test('selecting an inbound or a layer', () => {
  const l = layoutTopology(rich(), { selected: 'in:gateway' })
  assert.deepEqual(ids(l.boxes.filter(b => !b.dim && b.col === 'client')), ['device:2'])
  const g = layoutTopology(rich(), { selected: 'layer:global' })
  assert.deepEqual(ids(g.boxes.filter(b => !b.dim && b.col === 'client')), ['device:1'])
  assert.ok(!g.boxes.find(b => b.id === 'out:block')!.dim)
  assert.ok(g.boxes.find(b => b.id === 'out:node:3')!.dim)
  // unknown ids select nothing
  assert.ok(layoutTopology(rich(), { selected: 'nope' }).boxes.every(b => !b.dim))
})

test('edgeWidth', () => {
  assert.equal(edgeWidth(0), 1.5)
  assert.equal(edgeWidth(-1), 1.5)
  let prev = edgeWidth(0)
  for (const n of [1, 2, 5, 10, 50, 100, 1000]) {
    const w = edgeWidth(n)
    assert.ok(n <= 10 ? w > prev : w >= prev, `edgeWidth(${n})`)
    prev = w
  }
  assert.equal(edgeWidth(1e6), 3.5)
})

test('bezier', () => {
  assert.equal(bezier(0, 10, 100, 50), 'M 0 10 C 50 10, 50 50, 100 50')
  assert.equal(bezier(216.2, 36.26, 286, 100.74), 'M 216 36.5 C 251 36.5, 251 100.5, 286 100.5')
})

test('edge tones: disabled client / inactive inbound off, block route, no block → internet', () => {
  const l = layoutTopology(rich(), {})
  assert.equal(l.edges.find(e => e.id === 'device:4>in:proxy')!.tone, 'off')
  assert.equal(l.edges.find(e => e.id === 'device:2>in:gateway')!.tone, 'off')
  const live = l.edges.find(e => e.id === 'device:1>in:proxy')!
  assert.equal(live.tone, 'live')
  assert.ok(live.animated)
  assert.equal(live.width, edgeWidth(4))
  assert.equal(l.edges.find(e => e.id === 'layer:global>out:block')!.tone, 'block')
  assert.ok(!l.edges.some(e => e.id === 'out:block>internet'))
  const net = l.edges.find(e => e.id === 'out:node:3>internet')!
  assert.ok(net.animated)
  assert.equal(net.width, edgeWidth(3))
  // a disabled device has no routes, so it adds no layer edges
  assert.ok(!l.edges.some(e => e.id === 'in:proxy>layer:node'))
})

test('topologyText follows the route order and ends with the default step', () => {
  const items = topologyText(rich())
  assert.deepEqual(items.map(i => i.id), ['device:1', 'device:2', 'device:4'])
  const a = items[0]!
  assert.deepEqual(a.steps.map(s => s.layer), ['device', 'global', 'default'])
  assert.deepEqual(a.steps.map(s => s.text), ['设备规则 2 条 → 香港-01', '全局规则 1 条 → 拦截', '其余 → 直连'])
  assert.equal(a.steps.at(-1)!.layer, 'default')
  assert.equal(a.modeLabel, '代理')
  assert.equal(a.live[1]!.text, `香港-01 · 代理 · ${formatFlow(stats(3, 12_700))}`)
  assert.equal(items[1]!.modeLabel, '旁路由')
  assert.deepEqual(items[2]!.steps, [])
})

test('labels and formatters', () => {
  assert.equal(modeLabel('proxy'), '代理')
  assert.equal(modeLabel('gateway'), '旁路由')
  assert.equal(modeLabel('both'), '代理+旁路由')
  assert.equal(formatRate(0), '0 B/s')
  assert.equal(formatRate(12_700), '12 KB/s')
  assert.equal(formatRate(2048), '2.0 KB/s')
  assert.equal(formatFlow(stats(3, 2048)), '3 连接 · ↓2.0 KB/s')
  assert.equal(truncate('short'), 'short')
  assert.equal(truncate('一二三四五六七八九十一二三四'), '一二三四五六七八九十一二三四')
  assert.equal(truncate('一二三四五六七八九十一二三四五'), '一二三四五六七八九十一二三…')
  const long = 'a'.repeat(40)
  assert.equal(truncate(long), `${'a'.repeat(27)}…`)
})

// ---- v0.7 relay column ----

function withRelays(): TopologyResponse {
  const t = rich()
  const r: TopoRelay = { id: 5, ref: 'relay:5', name: '东京中转', host: '203.0.113.7', status: 'ready', enabled: true, nodeIds: [3], asOutbound: false, latencyMs: 182, totals: stats(3) }
  return {
    ...t,
    outbounds: t.outbounds.map(o => (o.ref === 'node:3' ? { ...o, relayId: 5 } : o)),
    relays: [r],
    summary: { ...t.summary, relays: 1 },
  }
}

test('no relays (or relays without chained nodes): v0.6 layout unchanged', () => {
  const base = layoutTopology(rich())
  const empty = layoutTopology({ ...rich(), relays: [] })
  assert.deepEqual(empty, base)
  const exitOnly = rich()
  exitOnly.relays = [{ id: 5, ref: 'relay:5', name: 'x', host: 'h', status: 'ready', enabled: true, nodeIds: [], asOutbound: true, latencyMs: null, totals: zero }]
  const l = layoutTopology(exitOnly)
  assert.equal(l.width, base.width)
  assert.ok(!l.boxes.some(b => b.col === 'relay'))
  assert.equal(base.width, COL.internet.x + COL.internet.w + 2 * PAD)
})

test('relay column sits between layers and outbounds, chained edges go through it', () => {
  const base = layoutTopology(rich())
  const l = layoutTopology(withRelays())
  const relayBox = l.boxes.find(b => b.id === 'relay:5')!
  assert.equal(relayBox.kind, 'relay')
  assert.equal(relayBox.col, 'relay')
  assert.equal(relayBox.tone, 'ok')
  assert.equal(relayBox.dashed, false)
  assert.equal(relayBox.x, PAD + COL_RELAY.relay.x)
  const layer = l.boxes.find(b => b.id === 'layer:device')!
  const outNode = l.boxes.find(b => b.id === 'out:node:3')!
  assert.ok(layer.x + layer.w < relayBox.x && relayBox.x + relayBox.w < outNode.x)
  // width grows by at most one narrow column
  assert.ok(l.width <= base.width + COL_RELAY.relay.w + 70)
  const ids = l.edges.map(e => e.id)
  assert.ok(ids.includes('layer:device>relay:5'))
  assert.ok(ids.includes('relay:5>out:node:3'))
  assert.ok(!ids.includes('layer:device>out:node:3'))
  // unchained outbounds keep their direct layer edge
  assert.ok(ids.includes('layer:default>out:direct'))
  assert.equal(l.edges.find(e => e.id === 'relay:5>out:node:3')!.tone, 'live')
})

test('relay box tone and dashing follow status', () => {
  const t = withRelays()
  t.relays![0] = { ...t.relays![0]!, status: 'unreachable' }
  const b = layoutTopology(t).boxes.find(x => x.id === 'relay:5')!
  assert.equal(b.tone, 'warn')
  assert.equal(b.dashed, true)
  t.relays![0] = { ...t.relays![0]!, status: 'ready', enabled: false }
  assert.equal(layoutTopology(t).boxes.find(x => x.id === 'relay:5')!.tone, 'off')
})

test('selecting a relay or a chained node keeps the relay hop', () => {
  const l = layoutTopology(withRelays(), { selected: 'relay:5' })
  const keep = (id: string) => !l.boxes.find(b => b.id === id)!.dim
  assert.ok(keep('relay:5') && keep('out:node:3') && keep('device:1') && keep('layer:device'))
  assert.ok(!keep('out:direct'))
  const e = (id: string) => l.edges.find(x => x.id === id)!
  assert.equal(e('relay:5>out:node:3').tone, 'focus')
  assert.equal(e('layer:device>relay:5').tone, 'focus')
  const n = layoutTopology(withRelays(), { selected: 'out:node:3' })
  assert.ok(!n.boxes.find(b => b.id === 'relay:5')!.dim)
  const d = layoutTopology(withRelays(), { selected: 'device:1' })
  assert.ok(!d.boxes.find(b => b.id === 'relay:5')!.dim)
  assert.ok(!d.edges.find(x => x.id === 'relay:5>out:node:3')!.dim)
})

test('a relay used as an exit is an outbound box with an internet edge', () => {
  const t = withRelays()
  t.outbounds = [...t.outbounds, out('relay:5', '东京中转', { kind: 'relay', relayId: 5, latencyMs: 182 })]
  t.clients[0]!.routes = [{ outbound: 'relay:5', layer: 'device', rules: 1, first: 0 }, ...t.clients[0]!.routes]
  const l = layoutTopology(t)
  const b = l.boxes.find(x => x.id === 'out:relay:5')!
  assert.equal(b.col, 'outbound')
  assert.equal(b.tone, 'relay')
  assert.ok(l.edges.some(e => e.id === 'out:relay:5>internet'))
  assert.ok(l.edges.some(e => e.id === 'layer:device>out:relay:5'))
})

test('topologyText shows 经 {relay} → before chained nodes', () => {
  const items = topologyText(withRelays())
  const laptop = items.find(i => i.name === 'laptop')!
  const s = laptop.steps.find(x => x.outbound === 'node:3')!
  assert.equal(s.via, '东京中转')
  assert.equal(s.text, '设备规则 2 条 → 经 东京中转 → 香港-01')
  assert.equal(laptop.steps.find(x => x.outbound === 'direct')!.via, '')
  assert.match(laptop.live.find(f => f.outbound === 'node:3')!.text, /^经 东京中转 → 香港-01/)
  assert.equal(outboundLabelOf(withRelays(), 'relay:5'), '东京中转')
  assert.equal(outboundLabelOf(withRelays(), 'relay:9'), '中转机 #9（已删除）')
})
