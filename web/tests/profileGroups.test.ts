import type { ProfileGroup } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  badGroupNameStart,
  buildTemplate,
  groupReachesProxy,
  groupTargetLabel,
  groupUsers,
  hasCycle,
  isReservedGroupName,
  keywordMatches,
  keywordPreviewText,
  matchesKeywords,
  memberLabel,
  memberPickerTree,
  memberSummary,
  nextGroupId,
  normalizeKeywords,
  parseMember,
  previewPool,
  removeGroup,
  uniqueGroupName,
  validateGroup,
  wouldCycle,
} from '../src/utils/profileGroups.ts'
import { isSubTarget, subTargetLabel, subTargetOptions } from '../src/utils/subscriptions.ts'

const g = (id: number, name: string, members: string[] = [], include: string[] = []): ProfileGroup =>
  ({ id, name, kind: 'select', members, include, exclude: [] })

const nodes = [
  { id: 1, name: '东京 vless', serverId: 1, serverName: '东京VPS' },
  { id: 2, name: '美国 LA 01', enabled: true, extSubId: 7 },
  { id: 3, name: 'US Seattle', enabled: true, extSubId: 7 },
  { id: 4, name: '美国 过期', enabled: true, extSubId: 7 },
  { id: 5, name: 'US off', enabled: false, extSubId: 7 },
  { id: 6, name: 'US other', enabled: true, extSubId: 8 },
  { id: 7, name: 'US gone', enabled: true, extSubId: 7, extRemoved: true },
]
const look = {
  server: (id: number) => (id === 1 ? '东京VPS' : undefined),
  ext: (id: number) => (id === 7 ? '机场' : undefined),
  node: (id: number) => nodes.find(n => n.id === id),
  group: (id: number) => (id === 1 ? 'AI' : undefined),
}

test('parseMember', () => {
  assert.deepEqual(parseMember('proxy'), { kind: 'builtin', id: 0, ref: 'proxy' })
  assert.deepEqual(parseMember('server:3'), { kind: 'server', id: 3, ref: 'server:3' })
  assert.equal(parseMember('group:0'), null)
  assert.equal(parseMember('drop'), null)
  assert.equal(parseMember('nope:1'), null)
})

test('memberLabel incl. deleted', () => {
  assert.equal(memberLabel('direct').label, '直连 DIRECT')
  assert.equal(memberLabel('server:1', look).label, '服务器：东京VPS')
  assert.deepEqual(memberLabel('node:1', look), { label: '节点：东京 vless', kind: 'node', missing: false, hint: '东京VPS' })
  assert.equal(memberLabel('node:2', look).hint, '机场')
  assert.equal(memberLabel('ext:9', look).missing, true)
  assert.equal(memberLabel('group:2', look).label, '已删除的分组')
})

test('keyword matching', () => {
  assert.equal(matchesKeywords('US Seattle', ['us'], []), true)
  assert.equal(matchesKeywords('美国 过期', ['美国'], [' 过期 ']), false)
  assert.equal(matchesKeywords('anything', [], []), false)
  assert.deepEqual(normalizeKeywords([' US ', 'us', '', '美国']), ['US', '美国'])
  const pool = previewPool(nodes, id => id === 7)
  assert.deepEqual(pool.map(n => n.id), [1, 2, 3, 4])
  assert.deepEqual(keywordMatches(pool, ['美国', 'US'], ['过期']).map(n => n.id), [2, 3])
  assert.equal(keywordPreviewText([]), '目前没有名字符合的节点')
  assert.equal(keywordPreviewText(['a', 'b']), '将加入 2 个节点：a、b')
  assert.equal(keywordPreviewText(['a', 'b', 'c'], 2), '将加入 3 个节点：a、b 等')
})

test('memberSummary', () => {
  assert.equal(memberSummary({ members: [], include: [], exclude: [] }), '还没有成员')
  assert.equal(
    memberSummary({ members: ['node:1', 'node:2', 'node:3'], include: ['美国', 'US'], exclude: [] }, look),
    '3 个节点 · 自动加入名字含 美国/US',
  )
  assert.equal(
    memberSummary({ members: ['proxy', 'direct', 'server:1', 'group:1', 'ext:9'], include: ['HK'], exclude: ['过期'] }, look),
    '节点选择、直连 · 1 台服务器 · 分组 AI · 自动加入名字含 HK（不含 过期） · 1 个成员已删除',
  )
})

test('templates', () => {
  assert.deepEqual(buildTemplate('ai', [1, 2]), { name: 'AI 服务', kind: 'select', members: ['proxy', 'server:1', 'server:2'], include: [], exclude: [] })
  const us = buildTemplate('us', [1], ['美国'])!
  assert.equal(us.name, '美国 2')
  assert.equal(us.kind, 'url-test')
  assert.deepEqual(us.members, [])
  assert.ok(us.include.includes('🇺🇸') && us.include.includes('洛杉矶'))
  assert.deepEqual(buildTemplate('fallback', [])!.members, ['auto'])
  assert.equal(buildTemplate('fallback', [3])!.kind, 'fallback')
  assert.equal(buildTemplate('nope', []), null)
  assert.equal(uniqueGroupName('节点选择', []), '节点选择 2')
})

test('cycles', () => {
  const gs = [g(1, 'A', ['group:2']), g(2, 'B', ['group:3']), g(3, 'C', ['proxy'])]
  assert.equal(hasCycle(gs), false)
  assert.equal(wouldCycle(gs, 3, 1), true)
  assert.equal(wouldCycle(gs, 1, 3), false)
  assert.equal(wouldCycle(gs, 2, 2), true)
  assert.equal(hasCycle([...gs.slice(0, 2), g(3, 'C', ['group:1'])]), true)
  assert.equal(hasCycle([g(1, 'A', ['group:1'])]), true)
})

test('nextGroupId', () => {
  assert.equal(nextGroupId([]), 1)
  assert.equal(nextGroupId([g(2, 'A'), g(5, 'B')]), 6)
  assert.equal(nextGroupId([g(2, 'A', ['group:9'])], ['group:12', 'proxy']), 13)
})

test('groupUsers / removeGroup', () => {
  const gs = [g(1, 'AI'), g(2, 'B', ['group:1', 'proxy']), g(3, 'C', ['group:1'])]
  const rules = [{ target: 'group:1', note: 'ChatGPT' }, { target: 'direct' }]
  const users = groupUsers(1, { rules, finalTarget: 'group:1', groups: gs })
  assert.deepEqual(users.map(u => u.label), ['规则 #1「ChatGPT」', '最后兜底', '分组「B」', '分组「C」'])
  assert.deepEqual(groupUsers(3, { rules, finalTarget: '', groups: gs }), [])
  const r = removeGroup(1, { rules, finalTarget: 'group:1', groups: gs })
  assert.deepEqual(r.rules.map(x => x.target), ['proxy', 'direct'])
  assert.equal(r.rules[0]!.note, 'ChatGPT')
  assert.equal(r.finalTarget, 'proxy')
  assert.deepEqual(r.groups.map(x => [x.id, x.members]), [[2, ['proxy']], [3, ['proxy']]])
})

test('validateGroup', () => {
  const others = [g(1, 'AI', ['group:2']), g(2, 'B', ['proxy'])]
  const base = { kind: 'select' as const, members: ['proxy'], include: [], exclude: [] }
  assert.deepEqual(validateGroup({ ...base, id: 3, name: '美国' }, others), {})
  assert.ok(validateGroup({ ...base, id: 3, name: '  ' }, others).name)
  assert.ok(validateGroup({ ...base, id: 3, name: 'a,b' }, others).name)
  assert.ok(validateGroup({ ...base, id: 3, name: 'REJECT' }, others).name)
  assert.ok(validateGroup({ ...base, id: 3, name: ' AI ' }, others).name)
  assert.deepEqual(validateGroup({ ...base, id: 1, name: 'AI', members: ['group:2'] }, others), {})
  assert.ok(validateGroup({ ...base, id: 3, name: 'x'.repeat(41) }, others).name)
  assert.equal(validateGroup({ ...base, id: 3, name: 'X', members: [] }, others).members, '分组至少要有一个成员或一个名字关键词')
  assert.deepEqual(validateGroup({ ...base, id: 3, name: 'X', members: [], include: ['US'] }, others), {})
  assert.equal(validateGroup({ ...base, id: 2, name: 'B', members: ['group:1'] }, others).members, '分组之间不能互相包含')
  assert.ok(validateGroup({ ...base, id: 3, name: 'X', include: Array.from({ length: 21 }, (_, i) => `k${i}`) }, others).include)
})

test('memberPickerTree', () => {
  const gs = [g(1, 'AI', ['group:2']), g(2, 'B', ['proxy'])]
  const t = memberPickerTree({ servers: [{ id: 1, name: '东京VPS' }], exts: [{ id: 7, name: '机场' }], nodes, groups: gs, selfId: 2, selected: ['proxy'] })
  assert.deepEqual(t.map(s => s.title), ['内置', '服务器', '外部订阅', '其他分组'])
  assert.equal(t[0]!.selectable, false)
  assert.equal(t[0]!.children!.find(c => c.value === 'proxy')!.disabled, true)
  assert.equal(t[1]!.children![0]!.title, '东京VPS（整台，1 个节点）')
  assert.deepEqual(t[2]!.children![0]!.children!.map(c => c.value), ['node:2', 'node:3', 'node:4', 'node:5'])
  // AI already contains B → adding AI into B would cycle
  assert.equal(t[3]!.children![0]!.disabled, true)
  assert.equal(memberPickerTree({ servers: [], exts: [], nodes: [], groups: [], selfId: 1, selected: [] }).length, 1)
})

test('group targets', () => {
  assert.equal(groupTargetLabel('group:1', [{ id: 1, name: 'AI' }]), '分组：AI')
  assert.equal(groupTargetLabel('group:2', [{ id: 1, name: 'AI' }]), '已删除的分组')
  assert.equal(groupTargetLabel('proxy', []), null)
  assert.equal(subTargetLabel('group:1', { group: id => (id === 1 ? 'AI' : undefined) }), '分组：AI')
  assert.equal(subTargetLabel('group:5'), '已删除的分组')
  assert.ok(isSubTarget('group:3'))
  const opts = subTargetOptions([], [], { groups: [{ id: 4, name: 'AI' }] })
  assert.deepEqual(opts.map(o => o.label), ['内置', '自定义分组', '直连 / 拦截'])
  assert.deepEqual(opts[0]!.options.map(o => o.value), ['proxy', 'auto'])
  assert.deepEqual(opts[1]!.options, [{ label: '分组 · AI', value: 'group:4' }])
  assert.equal(subTargetOptions([], []).length, 1)
})

test('v0.17 review: reserved names in any case, bad first characters', () => {
  for (const n of ['direct', 'Reject', 'REJECT-DROP', 'PASS', 'compatible', 'proxy', 'Reject-TinyGif', '节点选择'])
    assert.equal(isReservedGroupName(n), true, n)
  assert.equal(isReservedGroupName('美国'), false)
  const base = { kind: 'select' as const, members: ['proxy'], include: [], exclude: [] }
  for (const name of ['direct', 'Reject', 'PASS', 'Proxy'])
    assert.ok(validateGroup({ ...base, id: 3, name }, []).name, name)
  for (const name of ['#1 美国', ';x', '[HK]', '//y'])
    assert.ok(badGroupNameStart(name) && validateGroup({ ...base, id: 3, name }, []).name, name)
  assert.equal(badGroupNameStart('美国 #1'), false)
  assert.equal(badGroupNameStart('a/b'), false)
  assert.equal(uniqueGroupName('direct', []), 'direct 2')
  assert.equal(uniqueGroupName('Pass', ['Pass 2']), 'Pass 3')
})

test('v0.17 review: node removed from its external subscription is 已删除', () => {
  const l = memberLabel('node:7', look)
  assert.equal(l.missing, true)
  assert.equal(l.label, '节点：US gone（外部订阅已移除）')
  assert.equal(memberLabel('node:5', look).missing, false)
  assert.equal(memberSummary({ members: ['node:7', 'node:2'], include: [], exclude: [] }, look), '1 个节点 · 1 个成员已删除')
})

test('v0.17 review: preview only counts nodes of live servers', () => {
  const ns = [...nodes, { id: 8, name: '大阪 off', serverId: 2 }]
  assert.deepEqual(previewPool(ns, id => id === 7, id => id === 1).map(n => n.id), [1, 2, 3, 4])
  assert.deepEqual(previewPool(ns, id => id === 7).map(n => n.id), [1, 8, 2, 3, 4])
})

test('v0.30: 直连 twins are in the preview of select groups only', () => {
  const ns = [...nodes, { id: 9, name: '东京 · 直连', serverId: 1, directTwin: true }]
  assert.deepEqual(previewPool(ns, id => id === 7).map(n => n.id), [1, 2, 3, 4])
  assert.deepEqual(previewPool(ns, id => id === 7, undefined, true).map(n => n.id), [1, 9, 2, 3, 4])
})

test('v0.30: 整台 counts the nodes behind the relay, twins are marked', () => {
  const ns = [...nodes, { id: 9, name: '东京 · 直连', serverId: 1, directTwin: true }]
  const t = memberPickerTree({ servers: [{ id: 1, name: '东京VPS' }], exts: [], nodes: ns, groups: [], selfId: 1, selected: [] })
  assert.equal(t[1]!.children![0]!.title, '东京VPS（整台，1 个节点）')
  assert.deepEqual(t[1]!.children![0]!.children!.map(c => c.title), [ns[0]!.name, '东京 · 直连（不经中转，「整台」不含它）'])
})

test('v0.17 review: groupReachesProxy', () => {
  const gs = [g(1, 'AI', ['proxy', 'server:1']), g(2, 'B', ['group:1']), g(3, 'C', ['server:1']), g(4, 'D', ['group:3', 'group:4'])]
  assert.equal(groupReachesProxy(gs, 1), true)
  assert.equal(groupReachesProxy(gs, 2), true)
  assert.equal(groupReachesProxy(gs, 3), false)
  assert.equal(groupReachesProxy(gs, 4), false)
  assert.equal(groupReachesProxy(gs, 9), false)
  assert.equal(groupReachesProxy([g(1, 'A', ['group:2']), g(2, 'B', ['group:1'])], 1), false)
})

test('v0.17 English keywords match whole words only (US is not Russia)', () => {
  assert.equal(matchesKeywords('🇺🇸 US 01', ['US'], []), true)
  assert.equal(matchesKeywords('lisa-us-600g', ['US'], []), true)
  assert.equal(matchesKeywords('US01', ['us'], []), true)
  assert.equal(matchesKeywords('Russia 01', ['US'], []), false)
  assert.equal(matchesKeywords('Australia', ['US'], []), false)
  assert.equal(matchesKeywords('Thailand', ['LA'], []), false)
  assert.equal(matchesKeywords('LA 02', ['LA'], []), true)
  assert.equal(matchesKeywords('美国洛杉矶', ['洛杉矶'], []), true)
  assert.equal(matchesKeywords('US 家宽', ['US'], ['家宽']), false)
})

test('v0.31: 「· 经 X」 nodes are in the preview of select groups only, never in 整台', () => {
  const ns = [...nodes, { id: 9, name: '东京 · 经 丽萨美国', serverId: 1, viaTwin: true }, { id: 10, name: '东京 · 直连', serverId: 1, directTwin: true }]
  assert.deepEqual(previewPool(ns, id => id === 7).map(n => n.id), [1, 2, 3, 4])
  assert.deepEqual(previewPool(ns, id => id === 7, undefined, true).map(n => n.id), [1, 9, 10, 2, 3, 4])
  const t = memberPickerTree({ servers: [{ id: 1, name: '东京VPS' }], exts: [], nodes: ns, groups: [], selfId: 1, selected: [] })
  assert.equal(t[1]!.children![0]!.title, '东京VPS（整台，1 个节点）')
  assert.deepEqual(t[1]!.children![0]!.children!.map(c => c.title), [ns[0]!.name, '东京 · 经 丽萨美国（经额外中转，「整台」不含它）', '东京 · 直连（不经中转，「整台」不含它）'])
})
