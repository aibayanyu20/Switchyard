import type { ConfigGraphResponse, Finding, GraphExit, GraphRule } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  CG_BOX_H,
  CG_MAX_LEAVES,
  compactRuleLabel,
  dnsChip,
  dnsSentence,
  exitTone,
  findingsOfRule,
  graphQuery,
  graphStats,
  groupRulesByExit,
  guessExit,
  indexExits,
  layoutConfigGraph,
  leavesOf,
  lineOf,
  maxSeverity,
  parseSubject,
  ruleEditLink,
  ruleSentence,
  subjectKeyOf,
  truncateMiddle,
} from '../src/utils/configGraph.ts'
import { TOPO_LAYERS, topoLayers } from '../src/utils/topology.ts'

function exit(ref: string, extra: Partial<GraphExit> = {}): GraphExit {
  return { ...guessExit(ref), health: 'ok', ...extra }
}
function rule(n: number, exitRef: string, extra: Partial<GraphRule> = {}): GraphRule {
  return { n, layer: 'device', layerIndex: n - 1, label: `设备规则 #${n}`, summary: `访问 r${n}.com 时`, exit: exitRef, backups: [], findings: [], dead: false, ...extra }
}
function finding(id: string, severity: Finding['severity'], effective = 0): Finding {
  return { id, kind: 'k', severity, category: 'conflict', scope: { type: 'device', id: 1, name: 'd' }, rules: effective ? [{ layer: 'device', layerIndex: 0, effective }] : [], title: id, detail: '', fix: '' }
}

const nodeUS = exit('node:1', { label: '美国', server: { id: 7, name: '洛杉矶' }, chain: ['relay:2'] })
const nodeJP = exit('node:3', { label: '日本', extSub: { id: 4, name: '机场A' } })
const relay = exit('relay:2', { label: '香港中转' })
const fo = exit('fo-1', { kind: 'failover', label: '备用组', members: ['node:1', 'node:3'] })
// the API shape of a rule with 备用节点: exit = the failover of primary + backups, backups repeated
const FO3 = 'failover:node:3,node:1'
const fo3 = exit(FO3, { kind: 'failover', label: '日本 + 1 个备用', members: ['node:3', 'node:1'] })

function device(): ConfigGraphResponse {
  return {
    subject: { kind: 'device', id: 5, name: '我的电脑', via: ['proxy'] },
    rules: [
      rule(1, 'node:1', { dns: { kind: 'remote', label: '远端解析', leak: false }, findings: ['f1'] }),
      rule(2, 'direct', { dns: { kind: 'direct', label: '本地 223.5.5.5', leak: false } }),
      rule(3, FO3, { backups: ['node:1'], dead: true }),
      rule(4, 'fo-1', { layer: 'default', summary: '' }),
    ],
    exits: [nodeUS, nodeJP, relay, fo, fo3, exit('direct')],
    findings: [finding('f1', 'warn'), finding('f2', 'danger', 1), finding('f3', 'info', 3)],
  }
}

test('subject keys round-trip', () => {
  assert.equal(parseSubject('device:3'), 'device:3')
  assert.equal(parseSubject('profile:12'), 'profile:12')
  assert.equal(parseSubject('unknown'), 'unknown')
  assert.equal(parseSubject('device:0'), null)
  assert.equal(parseSubject('device:x'), null)
  assert.equal(parseSubject(['device:3']), null)
  assert.equal(subjectKeyOf({ kind: 'device', id: 3 }), 'device:3')
  assert.equal(subjectKeyOf({ kind: 'unknown' }), 'unknown')
  assert.equal(graphQuery('device:3'), 'device=3')
  assert.equal(graphQuery('profile:2'), 'profile=2')
  assert.equal(graphQuery('unknown'), 'unknown=1')
})

test('topology layers include 前置 and 外部订阅 (v0.19 fix)', () => {
  assert.deepEqual([...TOPO_LAYERS], ['pre', 'device', 'profile', 'node', 'global', 'external', 'default'])
  // only drawn when used
  assert.deepEqual(topoLayers({ clients: [] }), ['device', 'node', 'global', 'default'])
})

test('dns chips and sentences', () => {
  assert.equal(dnsChip(undefined), null)
  assert.deepEqual(dnsChip({ kind: 'remote', label: '远端', leak: false })?.text, 'DNS 远端')
  assert.equal(dnsChip({ kind: 'direct', label: '本地 223.5.5.5', leak: true })?.leak, true)
  // a leak reads differently, not only by colour
  assert.equal(dnsChip({ kind: 'direct', label: '本地 223.5.5.5', leak: true })?.text, 'DNS 泄露')
  assert.equal(dnsChip({ kind: 'direct', label: '本地 223.5.5.5', leak: false })?.text, 'DNS 本地')
  assert.equal(dnsChip({ kind: 'node', label: '经节点 1.1.1.1', leak: false })?.text, 'DNS 经节点')
  assert.match(dnsSentence({ kind: 'direct', label: '本地 223.5.5.5', leak: true }), /运营商/)
  assert.match(dnsSentence({ kind: 'client', label: '客户端本地 DNS', leak: true }), /客户端/)
  assert.equal(dnsSentence(undefined), '')
})

test('exit tones are three categories, not per exit', () => {
  assert.equal(exitTone('direct'), 'direct')
  assert.equal(exitTone('block'), 'block')
  for (const k of ['node', 'relay', 'failover', 'group', 'server', 'ext', 'builtin'] as const)
    assert.equal(exitTone(k), 'proxy')
})

test('guessExit for refs the server did not describe', () => {
  assert.equal(guessExit('drop').kind, 'block')
  assert.equal(guessExit('proxy').label, '节点选择')
  assert.equal(guessExit('group:3').kind, 'group')
  assert.equal(guessExit('fo-abc').kind, 'failover')
  assert.equal(guessExit('node:9').health, 'unknown')
})

test('leaves expand groups recursively, cycle-safe, empty group = 直连', () => {
  const idx = indexExits({ exits: [
    nodeUS,
    nodeJP,
    exit('group:1', { kind: 'group', label: 'A', members: ['group:2', 'node:1'] }),
    exit('group:2', { kind: 'group', label: 'B', members: ['node:3', 'group:1'] }),
    exit('group:9', { kind: 'group', label: '空', members: [] }),
  ] })
  assert.deepEqual(leavesOf(idx, 'group:1').map(e => e.ref), ['node:3', 'node:1'])
  assert.deepEqual(leavesOf(idx, 'node:1').map(e => e.ref), ['node:1'])
  assert.deepEqual(leavesOf(idx, 'group:9').map(e => e.ref), ['direct'])
  // members added by name only: the group itself, never 直连 / nothing
  const auto = indexExits({ exits: [exit('group:4', { kind: 'group', label: 'HK', members: [], auto: true }), exit('group:5', { kind: 'group', label: 'X', members: ['group:4'] })] })
  assert.deepEqual(leavesOf(auto, 'group:4').map(e => e.ref), ['group:4'])
  assert.deepEqual(leavesOf(auto, 'group:5').map(e => e.ref), ['group:4'])
})

test('lines name the route', () => {
  const idx = indexExits(device())
  assert.equal(lineOf(idx, nodeUS).route, '中转 香港中转 → 服务器 洛杉矶 → 互联网')
  assert.equal(lineOf(idx, nodeJP).label, '外部订阅 机场A')
  assert.equal(lineOf(idx, exit('direct')).key, 'line:direct')
  assert.equal(lineOf(idx, exit('block')).tone, 'block')
})

test('rule sentence covers backups and the default row', () => {
  const g = device()
  const idx = indexExits(g)
  // failover exit: members[0] is the primary, the rest are the backups
  assert.equal(ruleSentence(idx, g.rules![2]!), '访问 r3.com 时，走「日本」；它不可用时依次改走「美国」。')
  assert.equal(ruleSentence(idx, g.rules![1]!), '访问 r2.com 时，直连上网。')
  assert.equal(ruleSentence(idx, g.rules![3]!), '上面的规则都没命中时，走「美国」；它不可用时依次改走「日本」。')
  // a plain exit with backups (older servers)
  assert.equal(ruleSentence(idx, rule(9, 'node:3', { backups: ['node:1'] })), '访问 r9.com 时，走「日本」；它不可用时依次改走「美国」。')
})

test('findings of a rule: by id and by effective position, most severe first', () => {
  const g = device()
  assert.deepEqual(findingsOfRule(g, g.rules![0]!).map(f => f.id), ['f2', 'f1'])
  assert.deepEqual(findingsOfRule(g, g.rules![1]!), [])
  assert.equal(maxSeverity(findingsOfRule(g, g.rules![0]!)), 'danger')
  assert.equal(maxSeverity([]), null)
})

test('layout: three columns, no overlaps, deterministic', () => {
  const g = device()
  const l = layoutConfigGraph(g)
  assert.equal(l.rules.length, 4)
  // exits by first use: node:1, direct, the rule-3 failover, fo-1. Rule 3's backup node:1 is a
  // member of its failover box: no second box / edge for it
  assert.deepEqual(l.exits.map(e => e.ref), ['node:1', 'direct', FO3, 'fo-1'])
  // lines: US, direct, JP (failover leaves reuse them)
  assert.deepEqual(l.lines.map(x => x.id), ['line:node:1', 'line:direct', 'line:node:3'])
  for (const col of [l.exits, l.lines]) {
    for (let i = 1; i < col.length; i++)
      assert.ok(col[i]!.y >= col[i - 1]!.y + CG_BOX_H, 'boxes do not overlap')
  }
  assert.ok(l.rules.every(r => r.x + r.w < l.exits[0]!.x))
  assert.ok(l.exits.every(e => e.x + e.w < l.lines[0]!.x))
  assert.ok(l.height > l.rules.at(-1)!.y)
  assert.deepEqual(layoutConfigGraph(g), l)
  // edge tones: dead rule grey, backups dashed, failover second member is a backup line
  const tone = (id: string) => l.edges.find(e => e.id === id)?.tone
  assert.equal(tone('e:1:node:1'), 'proxy')
  assert.equal(tone('e:2:direct'), 'direct')
  assert.equal(tone(`e:3:${FO3}`), 'dead')
  assert.equal(tone('e:3:node:1:backup'), undefined)
  assert.equal(tone(`e:${FO3}:line:node:3`), 'proxy')
  assert.equal(tone(`e:${FO3}:line:node:1`), 'backup')
  assert.equal(tone('e:fo-1:line:node:1'), 'proxy')
  assert.equal(tone('e:fo-1:line:node:3'), 'backup')
  // severity dot + DNS chip on the rule rows
  assert.equal(l.rules[0]!.severity, 'danger')
  assert.equal(l.rules[0]!.dns?.text, 'DNS 远端')
  assert.equal(l.rules[2]!.dead, true)
})

test('layout: focus on a rule dims everything off its path', () => {
  const l = layoutConfigGraph(device(), { focus: { rule: 3 } })
  assert.deepEqual(l.rules.filter(r => !r.dim).map(r => r.n), [3])
  assert.deepEqual(l.exits.filter(e => !e.dim).map(e => e.ref), [FO3])
  assert.deepEqual(l.lines.filter(x => !x.dim).map(x => x.id).sort(), ['line:node:1', 'line:node:3'])
  assert.ok(l.edges.filter(e => e.hot).every(e => !e.dim))
  assert.ok(l.edges.at(-1)!.hot, 'hot edges draw last')
  assert.equal(l.rules.find(r => r.n === 3)!.active, true)
})

test('layout: focus on an exit lights up every rule using it', () => {
  const l = layoutConfigGraph(device(), { focus: { exit: 'node:1' } })
  assert.deepEqual(l.rules.filter(r => !r.dim).map(r => r.n), [1])
  assert.equal(l.exits.find(e => e.ref === 'node:1')!.active, true)
  // unknown focus = no dimming
  const none = layoutConfigGraph(device(), { focus: { rule: 99 } })
  assert.ok(none.rules.every(r => !r.dim))
})

test('layout: big groups collapse into 「另有 N 条线路」', () => {
  const members = Array.from({ length: CG_MAX_LEAVES + 3 }, (_, i) => `server:${i + 1}`)
  const g: ConfigGraphResponse = {
    subject: { kind: 'profile', id: 2, name: '默认方案', via: [] },
    rules: [rule(1, 'proxy', { layer: 'final', summary: '' })],
    exits: [exit('proxy', { members }), ...members.map(m => exit(m, { label: m }))],
    findings: null,
  }
  const l = layoutConfigGraph(g)
  assert.equal(l.lines.length, CG_MAX_LEAVES + 1)
  const more = l.lines.at(-1)!
  assert.equal(more.more, true)
  assert.equal(more.label, '另有 3 条线路')
})

test('layout tolerates nulls and unknown refs', () => {
  const g: ConfigGraphResponse = { subject: { kind: 'unknown', name: '其他设备（默认策略）', via: null }, rules: [rule(1, 'node:42', { backups: null, findings: null })], exits: null, findings: null }
  const l = layoutConfigGraph(g)
  assert.equal(l.exits[0]!.label, 'node:42')
  assert.equal(l.exits[0]!.health, 'unknown')
  const empty = layoutConfigGraph({ ...g, rules: null })
  assert.equal(empty.rules.length, 0)
  assert.ok(empty.height > 0)
})

test('phone list groups rules by exit', () => {
  const gs = groupRulesByExit(device())
  assert.deepEqual(gs.map(x => [x.ref, x.rules.map(r => r.n)]), [['node:1', [1]], ['direct', [2]], [FO3, [3]], ['fo-1', [4]]])
  assert.equal(gs[0]!.route, '中转 香港中转 → 服务器 洛杉矶 → 互联网')
  assert.equal(gs[3]!.route, '2 条线路')
  assert.deepEqual(graphStats(device()), { rules: 4, dead: 1, leaks: 0 })
})

test('edit links: the server link first, else a guess from the layer', () => {
  const g = device()
  // server truth (node rules → that node's page, external → 外部订阅)
  assert.deepEqual(ruleEditLink(g, { layer: 'node', ruleId: 3, link: '/nodes/7/rules?rule=3' }), { to: '/nodes/7/rules?rule=3', text: '去节点规则里修改' })
  assert.deepEqual(ruleEditLink(g, { layer: 'external', link: '/subscriptions?tab=external' }), { to: '/subscriptions?tab=external', text: '去看外部订阅' })
  assert.deepEqual(ruleEditLink(g, { layer: 'device', link: 'https://evil.example/' })?.to, ruleEditLink(g, { layer: 'device' })?.to)
  // fallbacks
  assert.deepEqual(ruleEditLink(g, { layer: 'device', ruleId: 12 }), { to: { name: 'device', params: { id: 5 }, query: { tab: 'rules', rule: '12' } }, text: '去设备规则里修改' })
  assert.deepEqual(ruleEditLink(g, { layer: 'pre', ruleId: 4 }), { to: { name: 'rules', query: { rule: '4' } }, text: '去全局规则里修改' })
  assert.equal(ruleEditLink(g, { layer: 'node', ruleId: 3 }), null)
  assert.deepEqual(ruleEditLink(g, { layer: 'external' }), { to: '/subscriptions?tab=external', text: '去看外部订阅' })
  const unknown: ConfigGraphResponse = { ...g, subject: { kind: 'unknown', name: 'x', via: ['gateway'] } }
  assert.deepEqual(ruleEditLink(unknown, { layer: 'default' }), { to: { name: 'gateway', query: { tab: 'devices' } }, text: '去旁路由设置里修改' })
  assert.deepEqual(ruleEditLink(unknown, { layer: 'global', ruleId: 1 })?.to, { name: 'rules', query: { rule: '1' } })
  const profile: ConfigGraphResponse = { ...g, subject: { kind: 'profile', id: 2, name: 'p', via: [] } }
  assert.deepEqual(ruleEditLink(profile, { layer: 'profile', ruleId: 8 }), { to: { name: 'rule-profile', params: { id: 2 }, query: { rule: '8' } }, text: '去规则方案里修改' })
  assert.deepEqual(ruleEditLink(profile, { layer: 'final' })?.to, { name: 'rule-profile', params: { id: 2 }, query: {} })
})

test('canvas labels drop the boilerplate and keep the tail', () => {
  assert.equal(compactRuleLabel('访问 openai.com 时'), 'openai.com')
  assert.equal(compactRuleLabel('目标 IP 属于 geoip:telegram 时'), 'geoip:telegram')
  assert.equal(compactRuleLabel('访问 geosite:cn 里的网站时'), 'geosite:cn')
  assert.equal(compactRuleLabel('访问 google.com（端口 443）时'), 'google.com（端口 443）')
  assert.equal(truncateMiddle('short', 10), 'short')
  const a = truncateMiddle('目标 IP 属于 geoip:cn、geoip:telegram', 10)
  assert.ok(a.endsWith('telegram') || a.endsWith('egram'), a)
  // different rules stay different on the canvas
  const g: ConfigGraphResponse = {
    subject: { kind: 'device', id: 1, name: 'd', via: ['gateway'] },
    rules: [
      rule(1, 'direct', { summary: '目标 IP 属于 geoip:cn 时' }),
      rule(2, 'node:1', { summary: '目标 IP 属于 geoip:telegram 时' }),
      rule(3, 'node:1', { summary: '访问 www.example-long-domain.com（端口 443）时', dns: { kind: 'node', label: 'x', leak: false } }),
      rule(4, 'node:1', { summary: '访问 www.example-long-domain.com 时', dns: { kind: 'node', label: 'x', leak: false } }),
    ],
    exits: [nodeUS, exit('direct')],
    findings: null,
  }
  const labels = layoutConfigGraph(g).rules.map(r => r.label)
  assert.equal(new Set(labels).size, labels.length, labels.join(' | '))
})
