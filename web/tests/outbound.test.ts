import type { Node, Relay } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { buildOutboundOptions, outboundLabel, RELAY_GROUP_LABEL, refNodeId } from '../src/utils/outbound.ts'

function node(id: number, name: string, source = ''): Node {
  return { id, name, source, protocol: 'socks', server: 'h', port: 1, transport: '', security: '', outbound: { type: 'socks' }, shareLink: '', enabled: true, latencyMs: null, latencyAt: null, relayId: null, createdAt: '', updatedAt: '' }
}
function relay(id: number, name: string, extra: Partial<Relay> = {}): Relay {
  return {
    id, name, host: '1.2.3.4', sshPort: 22, sshUser: 'root', authType: 'password', hasCredentials: false, hostKeyFingerprint: '', serverAddress: '',
    protocol: 'ss2022', method: '2022-blake3-aes-128-gcm', listenPort: 30000, hasKey: true, status: 'ready', statusMessage: '', arch: '', os: '',
    singBoxVersion: '', upgradeAvailable: false, deployedAt: null, lastCheckAt: null, lastDelayMs: 182, enabled: true, nodeCount: 0, activeJobId: null,
    createdAt: '', updatedAt: '', ...extra,
  }
}

test('buildOutboundOptions without relays is unchanged (no relay group)', () => {
  const g = buildOutboundOptions([node(1, 'a', 'S')])
  assert.deepEqual(g.map(x => x.label), ['内置', 'S'])
  assert.deepEqual(buildOutboundOptions([node(1, 'a', 'S')], []), g)
})

test('buildOutboundOptions appends the relay group', () => {
  const g = buildOutboundOptions([node(1, 'a')], [relay(3, '东京'), relay(4, '旧的', { enabled: false, status: 'failed' })])
  const last = g.at(-1)!
  assert.equal(last.label, RELAY_GROUP_LABEL)
  assert.deepEqual(last.options.map(o => o.value), ['relay:3', 'relay:4'])
  assert.equal(last.options[0]!.label, '东京')
  assert.equal(last.options[0]!.disabled, false)
  assert.equal(last.options[0]!.latencyMs, 182)
  assert.equal(last.options[1]!.disabled, true)
  assert.match(last.options[1]!.title!, /部署失败/)
  assert.match(last.options[1]!.title!, /已停用/)
})

test('outboundLabel handles relay refs', () => {
  assert.equal(outboundLabel('relay:3', [], [relay(3, '东京')]), '东京')
  assert.equal(outboundLabel('relay:5', [], [relay(3, '东京')]), '中转机 #5（已删除）')
  assert.equal(outboundLabel('relay:5', []), '中转机 #5（已删除）')
  assert.equal(outboundLabel('node:1', [node(1, 'a')]), 'a')
  assert.equal(outboundLabel('node:2', []), '节点 #2（已删除）')
  assert.equal(outboundLabel('direct', []), '直连')
  assert.equal(refNodeId('relay:3'), null)
})

test('v0.8: dead flag and pickFastestHealthy', async () => {
  const { pickFastestHealthy, nodePickRank, isDead } = await import('../src/utils/outbound.ts')
  const a = { ...node(1, 'a', 'S'), latencyMs: -1 }
  const b = { ...node(2, 'b', 'S'), latencyMs: 420 }
  const c = { ...node(3, 'c', 'S'), latencyMs: 90 }
  const d = { ...node(4, 'd', 'S'), latencyMs: null }
  const off = { ...node(5, 'e', 'S'), latencyMs: 10, enabled: false }
  const opts = buildOutboundOptions([a, b])[1]!.options
  assert.equal(opts[0]!.dead, true)
  assert.equal(opts[1]!.dead, false)
  assert.equal(isDead(d), false)
  assert.equal(pickFastestHealthy([a, b, c, off])?.id, 3)
  assert.equal(pickFastestHealthy([a, d])?.id, 4)
  assert.equal(pickFastestHealthy([a])?.id, 1)
  assert.equal(pickFastestHealthy([off]), undefined)
  assert.ok(nodePickRank(c) < nodePickRank(d) && nodePickRank(d) < nodePickRank(a))
})

test('v0.9: drop option, 我的服务器 group, exit-only servers are not relay exits', async () => {
  const { SERVER_GROUP_LABEL, isRejectRef } = await import('../src/utils/outbound.ts')
  const gen = { ...node(7, '东京VPS · VLESS', 'S'), serverId: 3 }
  const g = buildOutboundOptions([node(1, 'a', 'S'), gen], [relay(3, '东京', { roleRelay: false }), relay(4, '中转')])
  assert.deepEqual(g.map(x => x.label), ['内置', SERVER_GROUP_LABEL, 'S', RELAY_GROUP_LABEL])
  assert.deepEqual(g[0]!.options.map(o => o.value), ['direct', 'block', 'drop'])
  assert.deepEqual(g[1]!.options.map(o => o.value), ['node:7'])
  assert.deepEqual(g[2]!.options.map(o => o.value), ['node:1'])
  assert.deepEqual(g.at(-1)!.options.map(o => o.value), ['relay:4'])
  assert.equal(outboundLabel('drop', []), '拦截·静默')
  assert.ok(isRejectRef('drop') && isRejectRef('block') && !isRejectRef('direct'))
})
