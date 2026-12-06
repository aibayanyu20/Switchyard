import type { Node, Relay } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  checkedToNodeIds,
  filterNodePickTree,
  mergeCheckedNodes,
  MISSING_KEY,
  missingNodeGroup,
  nodeIdsOfServers,
  nodeIdsToChecked,
  nodePickCount,
  nodePickTree,
} from '../src/utils/subscriberNodes.ts'

type R = Pick<Relay, 'id' | 'name' | 'inbounds'>
const ib = (key: string, protocol: string) => ({ key, protocol }) as NonNullable<Relay['inbounds']>[number]

const relays: R[] = [
  { id: 1, name: '东京', inbounds: [ib('vless', 'vless'), ib('hy2', 'hysteria2'), ib('ss', 'shadowsocks'), ib('snell', 'snell')] },
  { id: 2, name: '只当中转', inbounds: [] },
  { id: 3, name: '洛杉矶', inbounds: [ib('trojan', 'trojan')] },
  { id: 4, name: '只有 SS', inbounds: [ib('ss', 'shadowsocks')] },
]

function n(id: number, name: string, over: Partial<Node> = {}): Node {
  return { id, name, relayId: null, directTwin: false, viaTwin: false, ...over } as Node
}

const nodes: Node[] = [
  // the hy2 node first in the list: the tree orders by inbound, not by list order
  n(10, '东京 hy2', { serverId: 1, serverInbound: 'hy2' }),
  n(12, '东京 vless · 直连', { serverId: 1, serverInbound: 'vless', directTwin: true }),
  n(13, '东京 vless · 经 B', { serverId: 1, serverInbound: 'vless', viaTwin: true, relayId: 6 }),
  n(11, '东京 vless', { serverId: 1, serverInbound: 'vless', relayId: 5 }),
  n(14, '东京 vless · 经 A', { serverId: 1, serverInbound: 'vless', viaTwin: true, relayId: 7 }),
  n(15, '东京 ss', { serverId: 1, serverInbound: 'ss' }),
  n(16, '东京 snell', { serverId: 1, serverInbound: 'snell' }),
  n(17, '东京 旧协议', { serverId: 1, serverInbound: 'gone' }),
  n(20, '洛杉矶 trojan', { serverId: 3, serverInbound: 'trojan' }),
  n(30, 'SS', { serverId: 4, serverInbound: 'ss' }),
  n(40, '手动节点', {}),
  n(41, '导入节点', { serverId: null, extSubId: 2 }),
]

test('nodePickTree: grouping, order, what can be picked', () => {
  const tree = nodePickTree(relays, nodes)
  assert.deepEqual(tree.map(s => [s.key, s.title]), [['s1', '东京'], ['s3', '洛杉矶']], 'relay-only and SS-only servers left out')
  assert.deepEqual(
    tree[0]!.children.map(c => c.key),
    ['n11', 'n13', 'n14', 'n12', 'n10'],
    'by inbound; node, 经 X by id, 直连; SS / Snell / unknown inbound left out',
  )
  assert.equal(tree[0]!.children[0]!.title, '东京 vless')
  assert.deepEqual(tree[1]!.children.map(c => c.key), ['n20'])
  assert.equal(nodePickCount(tree), 6)
  assert.deepEqual(nodePickTree([], nodes), [])
  assert.deepEqual(nodePickTree(relays, []), [])
})

test('checked keys ↔ node ids', () => {
  assert.deepEqual(checkedToNodeIds(['s1', 'n20', 'n3', 'n20', 'x9', 7, 'n']), [3, 20], 'server keys ignored, dedupe, sorted')
  assert.deepEqual(nodeIdsToChecked([3, 20]), ['n3', 'n20'])
  assert.deepEqual(checkedToNodeIds(nodeIdsToChecked([5, 1])), [1, 5])
})

test('nodeIdsOfServers: the prefill when switching to 选择节点', () => {
  const tree = nodePickTree(relays, nodes)
  assert.deepEqual(nodeIdsOfServers(tree, 'all'), [10, 11, 12, 13, 14, 20])
  assert.deepEqual(nodeIdsOfServers(tree, [3]), [20])
  assert.deepEqual(nodeIdsOfServers(tree, [3, 99]), [20], 'unknown servers ignored')
  assert.deepEqual(nodeIdsOfServers(tree, []), [])
  const withMissing = [...tree, { key: MISSING_KEY, title: 'x', children: [{ key: 'n99', title: 'gone', missing: true }] }]
  assert.deepEqual(nodeIdsOfServers(withMissing, 'all'), [10, 11, 12, 13, 14, 20], 'the 已删除 group never prefills')
})

test('missingNodeGroup: chosen nodes that are not in the tree', () => {
  const tree = nodePickTree(relays, nodes)
  assert.equal(missingNodeGroup(tree, [11, 20], nodes), null)
  const g = missingNodeGroup(tree, [99, 11, 15, 99], nodes)!
  assert.equal(g.key, MISSING_KEY)
  assert.deepEqual(g.children.map(c => [c.key, c.title, c.missing]), [
    ['n15', '东京 ss（不能给订阅用户）', true],
    ['n99', '节点 #99（已删除）', true],
  ])
})

test('filterNodePickTree: server name keeps all its nodes; node names filter', () => {
  const tree = nodePickTree(relays, nodes)
  assert.equal(filterNodePickTree(tree, '  ').length, 2)
  assert.deepEqual(filterNodePickTree(tree, '洛杉').map(s => s.key), ['s3'])
  assert.equal(filterNodePickTree(tree, '洛杉')[0]!.children.length, 1)
  const via = filterNodePickTree(tree, '经 a')
  assert.deepEqual(via.map(s => [s.key, s.children.map(c => c.key)]), [['s1', ['n14']]], 'case-insensitive')
  assert.equal(tree[0]!.children.length, 5, 'the tree itself is not changed')
  assert.deepEqual(filterNodePickTree(tree, '没有这个'), [])
})

test('mergeCheckedNodes: nodes hidden by the search keep their state', () => {
  const tree = nodePickTree(relays, nodes)
  const shown = filterNodePickTree(tree, '经')
  // shown: 13, 14. Before: 11, 13, 20. The tree now reports 14 checked (13 unticked).
  assert.deepEqual(mergeCheckedNodes([11, 13, 20], shown, ['n14']), [11, 14, 20])
  // a server key while everything is shown: its nodes come with it (the tree sends both)
  assert.deepEqual(mergeCheckedNodes([], tree, ['s3', 'n20']), [20])
  // unticking a 已删除 node removes it; keys that are not shown are ignored
  const withMissing = [...tree, missingNodeGroup(tree, [99, 20], nodes)!]
  assert.deepEqual(mergeCheckedNodes([20, 99], withMissing, ['n20']), [20])
  assert.deepEqual(mergeCheckedNodes([20], shown, ['n13', 'n77']), [13, 20])
})
