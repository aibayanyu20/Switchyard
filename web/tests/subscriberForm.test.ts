import type { Subscriber } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  fastestNodeId,
  renewFormState,
  renewInput,
  renewValid,
  ipv6ProxyHint,
  subscriberFormDirty,
  subscriberFormInput,
  subscriberFormProblems,
  subscriberFormState,
} from '../src/utils/subscriberForm.ts'
import { gbToBytes, localDate } from '../src/utils/subscriptions.ts'

function sub(over: Partial<Subscriber> = {}): Subscriber {
  return {
    id: 7,
    name: '小王',
    note: '手机',
    ruleProfileId: 3,
    ruleProfileName: '默认',
    enabled: true,
    expiresAt: '2027-01-31T15:59:59.000Z',
    quotaBytes: gbToBytes(100),
    quotaResetDay: 5,
    periodStart: '',
    pausedReason: '',
    active: true,
    includeExternal: false,
    allServers: false,
    serverIds: [1, 2],
    periodUp: 0,
    periodDown: 0,
    serverCount: 2,
    externalNodeCount: 0,
    token: 't',
    lastFetchAt: null,
    lastFetchUa: '',
    lastFetchIp: '',
    createdAt: '',
    ...over,
  } as Subscriber
}

test('subscriber form: new user defaults', () => {
  const f = subscriberFormState(null)
  assert.equal(f.ruleProfileId, -1, 'no profile yet: let the server create one')
  assert.equal(subscriberFormState(null, 4).ruleProfileId, 4)
  assert.equal(f.scope, 'all')
  assert.deepEqual(f.nodeIds, [])
  assert.equal(f.quotaGb, null)
  assert.equal(f.quotaResetDay, 1)
  assert.equal(f.enabled, true)
  assert.deepEqual(subscriberFormProblems(f), ['请填写名字'])
  const body = subscriberFormInput({ ...f, name: ' 小李 ' })
  assert.equal(body.name, '小李')
  assert.equal('ruleProfileId' in body, false, '-1 is not sent')
  assert.equal(body.quotaBytes, 0)
  assert.equal(body.quotaResetDay, 0, 'no quota → no reset day')
  assert.equal(body.expiresAt, '')
  assert.equal(body.allServers, true)
  assert.equal(body.pickNodes, false)
  assert.deepEqual(body.serverIds, [])
  assert.deepEqual(body.nodeIds, [])
})

test('subscriber form: edit round-trips and dirty', () => {
  const s = sub()
  const f = subscriberFormState(s)
  assert.equal(f.quotaGb, 100)
  assert.equal(f.expiresAt, localDate(s.expiresAt))
  assert.deepEqual(subscriberFormProblems(f), [])
  assert.equal(subscriberFormDirty(f, s), false)
  const body = subscriberFormInput(f)
  assert.equal(body.ruleProfileId, 3)
  assert.deepEqual(body.serverIds, [1, 2])
  assert.equal(body.quotaBytes, gbToBytes(100))
  assert.equal(body.quotaResetDay, 5)
  assert.ok(body.expiresAt)
  f.note = '手机 '
  assert.equal(subscriberFormDirty(f, s), false, 'trimmed whitespace is not a change')
  f.serverIds = []
  assert.equal(subscriberFormDirty(f, s), true)
  assert.deepEqual(subscriberFormProblems(f), ['请至少选一台服务器，或选「全部服务器」'])
  f.scope = 'all'
  assert.deepEqual(subscriberFormInput(f).serverIds, [])
  assert.equal(subscriberFormState(sub({ ruleProfileId: null })).ruleProfileId, 0)
  assert.deepEqual(subscriberFormProblems({ ...f, name: 'x'.repeat(65) }), ['名字最多 64 个字'])
})

test('renew form', () => {
  assert.equal(renewFormState({ expiresAt: '2027-01-01T00:00:00Z' }).days, 30)
  assert.equal(renewFormState({ expiresAt: null }).days, null)
  const f = renewFormState(null)
  assert.equal(renewValid(f), false)
  assert.deepEqual(renewInput(f), {})
  assert.equal(renewValid({ ...f, resetUsage: true }), true)
  assert.deepEqual(renewInput({ days: 30, addGb: 10, resetUsage: true }), { days: 30, addBytes: gbToBytes(10), resetUsage: true })
  assert.deepEqual(renewInput({ days: 0, addGb: 0, resetUsage: false }), {})
  assert.equal(renewValid({ days: 0, addGb: 5, resetUsage: false }), true)
})

test('fastestNodeId', () => {
  const nodes = [{ id: 1, latencyMs: 120 }, { id: 2, latencyMs: 40 }, { id: 3, latencyMs: -1 }, { id: 4, latencyMs: null }]
  assert.equal(fastestNodeId([1, 2, 3], nodes), 2)
  assert.equal(fastestNodeId([3, 4], nodes), 3, 'all failed / untested → first known')
  assert.equal(fastestNodeId([9, 1], nodes), 1, 'unknown ids skipped')
  assert.equal(fastestNodeId([9], nodes), 9, 'nothing known → first id')
  assert.equal(fastestNodeId([], nodes), undefined)
})

test('subscriber form: 我的网络有 IPv6', () => {
  const f = subscriberFormState(null)
  assert.equal(f.ipv6Proxy, false, 'off for a new user')
  assert.equal(subscriberFormInput(f).ipv6Proxy, false)
  const s = sub()
  assert.equal(subscriberFormState(s).ipv6Proxy, false, 'absent (older server) = off')
  const on = subscriberFormState(sub({ ipv6Proxy: true }))
  assert.equal(on.ipv6Proxy, true)
  assert.equal(subscriberFormDirty(on, sub({ ipv6Proxy: true })), false)
  on.ipv6Proxy = false
  assert.equal(subscriberFormDirty(on, sub({ ipv6Proxy: true })), true)
  assert.equal(subscriberFormInput(on).ipv6Proxy, false)
  const off = ipv6ProxyHint(false)
  assert.equal(off.type, 'info')
  assert.match(off.text, /默认关闭/)
  assert.match(off.text, /IPv4/)
  assert.doesNotMatch(off.text, /不受影响/, 'not true for every client')
  assert.match(off.text, /Clash、Shadowrocket 或 Quantumult X/, 'names the clients that may go around the proxy')
  assert.match(off.text, /sing-box 不会绕过代理/)
  assert.match(off.text, /服务器地址是 IPv6，Shadowrocket 就会自己打开 IPv6/)
  const warn = ipv6ProxyHint(true)
  assert.equal(warn.type, 'warning')
  assert.match(warn.text, /真的有 IPv6/)
  assert.match(warn.text, /服务器也能上 IPv6/)
  assert.match(warn.text, /微信/)
  assert.match(warn.text, /sing-box/)
})

test('subscriber form: v0.31 three scopes (全部服务器 / 选择服务器 / 选择节点)', () => {
  // the body always carries all four fields (an omitted one keeps the stored value)
  const keys = (b: object) => ['allServers', 'pickNodes', 'serverIds', 'nodeIds'].map(k => k in b)
  const servers = subscriberFormState(sub())
  assert.equal(servers.scope, 'servers')
  const sb = subscriberFormInput(servers)
  assert.deepEqual(keys(sb), [true, true, true, true])
  assert.deepEqual([sb.allServers, sb.pickNodes, sb.serverIds, sb.nodeIds], [false, false, [1, 2], []])

  // node mode: serverIds are the derived servers (kept so 选择服务器 preselects them), nodes sent sorted / unique
  const s = sub({ pickNodes: true, nodeIds: [5, 9], serverIds: [1] })
  const f = subscriberFormState(s)
  assert.equal(f.scope, 'nodes')
  assert.deepEqual(f.nodeIds, [5, 9])
  assert.deepEqual(f.serverIds, [1])
  assert.equal(subscriberFormDirty(f, s), false)
  f.nodeIds = [9, 3, 9]
  const nb = subscriberFormInput(f)
  assert.deepEqual([nb.allServers, nb.pickNodes, nb.serverIds, nb.nodeIds], [false, true, [], [3, 9]])
  assert.equal(subscriberFormDirty(f, s), true)
  f.nodeIds = []
  assert.deepEqual(subscriberFormProblems(f), ['请至少选一个节点，或选「全部服务器」'])
  f.scope = 'servers'
  assert.deepEqual(subscriberFormProblems(f), [])
  assert.deepEqual(subscriberFormInput(f).serverIds, [1])
  assert.equal(subscriberFormDirty(f, s), true, 'nodes → servers is a change')

  // allServers wins over a stray pickNodes
  assert.equal(subscriberFormState(sub({ allServers: true, pickNodes: true, nodeIds: [5] })).scope, 'all')
  const ab = subscriberFormInput({ ...f, scope: 'all', nodeIds: [5] })
  assert.deepEqual([ab.allServers, ab.pickNodes, ab.serverIds, ab.nodeIds], [true, false, [], []])

  // a node-mode user whose nodes are all gone: still node mode, and saving needs a choice
  const gone = subscriberFormState(sub({ pickNodes: true, nodeIds: [], serverIds: [] }))
  assert.equal(gone.scope, 'nodes')
  assert.deepEqual(subscriberFormProblems(gone), ['请至少选一个节点，或选「全部服务器」'])
})
