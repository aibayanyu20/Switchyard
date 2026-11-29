import type { TopoClient, TopoFlow, TopologyResponse, TopoOutbound, TopoStats } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  bezier,
  edgeWidth,
  formatFlow,
  formatRate,
  layoutTopology,
  modeLabel,
  PAD,
  topologyText,
  truncate,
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
    { ...device(0), id: 'unknown', kind: 'unknown', deviceId: undefined, name: '未登记设备', mode: 'gateway', inbounds: ['gateway'] },
  ])
  t.summary.discoveredHidden = 5
  const l = layoutTopology(t, {})
  assert.deepEqual(ids(l.boxes.filter(b => b.col === 'client')), ['device:1', 'discovered:192.168.1.9', 'discovered-more', 'unknown'])
  assert.equal(l.boxes.find(b => b.id === 'discovered-more')!.label, '其他 5 台未登记')
  assert.ok(!l.edges.some(e => e.from === 'discovered-more' || e.to === 'discovered-more'))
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
  assert.equal(edgeWidth(1e6), 8)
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
