// v0.31 订阅用户「选择节点」: the node picker of SubscriberEditForm. Pure helpers, no Vue / API imports
// (tests/subscriberNodes.test.ts). Tree keys: `s<serverId>` for a server, `n<nodeId>` for a node.

import type { Node, Relay } from '../api/types.ts'
import { orderTwins } from '../components/nodes/nodeUtils.ts'
import { isExitServer } from './servers.ts'

export interface NodePickChild {
  /** `n<nodeId>` */
  key: string
  title: string
  /** a chosen node that is gone or cannot be given to a subscriber: shown so it can be unticked */
  missing?: boolean
}

export interface NodePickServer {
  /** `s<serverId>`; MISSING_KEY for the 「已删除」 group */
  key: string
  title: string
  children: NodePickChild[]
}

/** the key of the group that lists chosen nodes that are not in the tree */
export const MISSING_KEY = 'missing'

/** not multi-user: never in a subscription */
const NOT_PICKABLE = new Set(['shadowsocks', 'snell'])

export const nodeKey = (id: number): string => `n${id}`

type PickRelay = Pick<Relay, 'id' | 'name' | 'inbounds'>
type PickNode = Pick<Node, 'id' | 'name' | 'serverId' | 'serverInbound' | 'directTwin'> & Partial<Pick<Node, 'viaTwin'>>

/**
 * Exit servers (isExitServer) in the given order, each with its pickable nodes: generated nodes of the
 * server whose inbound exists and is not Shadowsocks / Snell; ordered by inbound, then node,
 * 「· 经 X」 (by id), 「· 直连」. Servers without any are left out.
 */
export function nodePickTree(relays: readonly PickRelay[], nodes: readonly PickNode[]): NodePickServer[] {
  const out: NodePickServer[] = []
  for (const r of relays) {
    if (!isExitServer(r))
      continue
    const inbounds = r.inbounds ?? []
    const idx = (n: PickNode) => inbounds.findIndex(i => i.key === n.serverInbound)
    const mine = nodes.filter((n) => {
      if (n.serverId !== r.id)
        return false
      const i = idx(n)
      return i >= 0 && !NOT_PICKABLE.has(inbounds[i]!.protocol)
    })
    // stable sort by inbound, then the node / 经 X / 直连 order inside each inbound
    const byInbound = [...mine].sort((a, b) => idx(a) - idx(b) || a.id - b.id)
    const ordered = orderTwins(byInbound)
    if (!ordered.length)
      continue
    out.push({ key: `s${r.id}`, title: r.name, children: ordered.map(n => ({ key: nodeKey(n.id), title: n.name })) })
  }
  return out
}

/** node ids of the checked tree keys: only `n<id>` (server keys ignored), ascending, unique */
export function checkedToNodeIds(keys: readonly (string | number)[]): number[] {
  const ids = new Set<number>()
  for (const k of keys) {
    const m = /^n(\d+)$/.exec(String(k))
    if (m)
      ids.add(Number(m[1]))
  }
  return [...ids].sort((a, b) => a - b)
}

export function nodeIdsToChecked(ids: readonly number[]): string[] {
  return ids.map(nodeKey)
}

/** every node in the tree under these servers ('all' = every server): the prefill when switching to 选择节点 */
export function nodeIdsOfServers(tree: readonly NodePickServer[], servers: readonly number[] | 'all'): number[] {
  const keys = servers === 'all' ? null : new Set(servers.map(id => `s${id}`))
  return checkedToNodeIds(tree.filter(s => s.key !== MISSING_KEY && (!keys || keys.has(s.key))).flatMap(s => s.children.map(c => c.key)))
}

/**
 * The chosen nodes that are not in the tree, as one 「已删除」 group (null when none): a node that no
 * longer exists, or one that cannot be given to a subscriber (Shadowsocks / Snell, not 我的服务器).
 * Ticked so the user sees them and can untick them before saving.
 */
export function missingNodeGroup(tree: readonly NodePickServer[], ids: readonly number[], nodes: readonly Pick<Node, 'id' | 'name'>[]): NodePickServer | null {
  const inTree = new Set(tree.flatMap(s => s.children.map(c => c.key)))
  const children: NodePickChild[] = []
  for (const id of [...new Set(ids)].sort((a, b) => a - b)) {
    if (inTree.has(nodeKey(id)))
      continue
    const n = nodes.find(x => x.id === id)
    children.push({ key: nodeKey(id), title: n ? `${n.name}（不能给订阅用户）` : `节点 #${id}（已删除）`, missing: true })
  }
  return children.length ? { key: MISSING_KEY, title: '已删除或不能用的节点（取消勾选后保存）', children } : null
}

/** the tree filtered by a search text: a server whose name matches keeps all its nodes; empty text = all */
export function filterNodePickTree(tree: readonly NodePickServer[], q: string): NodePickServer[] {
  const t = q.trim().toLowerCase()
  if (!t)
    return [...tree]
  const out: NodePickServer[] = []
  for (const s of tree) {
    if (s.key !== MISSING_KEY && s.title.toLowerCase().includes(t)) {
      out.push(s)
      continue
    }
    const children = s.children.filter(c => c.title.toLowerCase().includes(t))
    if (children.length)
      out.push({ ...s, children })
  }
  return out
}

/**
 * The new choice after the tree (showing only `shown`, e.g. while searching) reports `checkedKeys`:
 * the nodes that are not shown keep their state, the shown ones take the tree's.
 */
export function mergeCheckedNodes(prev: readonly number[], shown: readonly NodePickServer[], checkedKeys: readonly (string | number)[]): number[] {
  const visible = new Set(checkedToNodeIds(shown.flatMap(s => s.children.map(c => c.key))))
  const hidden = prev.filter(id => !visible.has(id))
  return checkedToNodeIds([...nodeIdsToChecked(hidden), ...checkedToNodeIds(checkedKeys).filter(id => visible.has(id)).map(nodeKey)])
}

/** total pickable nodes in the tree (the 「已删除」 group not counted) */
export function nodePickCount(tree: readonly NodePickServer[]): number {
  return tree.filter(s => s.key !== MISSING_KEY).reduce((n, s) => n + s.children.length, 0)
}
