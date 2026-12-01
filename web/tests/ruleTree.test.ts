import type { RuleMatch } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { parseRulesJson, rulesSnapshot, uncertainNotes } from '../src/utils/layers.ts'
import {
  COND_META,
  COND_TYPES,
  conditionPhrase,
  disableCombination,
  emptyGroupIds,
  enableCombination,
  isClassicMatch,
  isClientOnlyKey,
  matchToTree,
  MSG_CLIENT_ONLY,
  MSG_RULE_SET_MIXED,
  newGroup,
  newRow,
  ruleWarnings,
  treeToMatch,
  typesInBox,
  uncertainCategories,
  usesSniff,
} from '../src/utils/ruleTree.ts'
import { describeCondition, describeOutbound, describeRule, ruleChips } from '../src/utils/rules.ts'

const round = (m: RuleMatch, opts = {}) => treeToMatch(matchToTree(m), opts)

test('flat matches stay flat through the tree', () => {
  const cases: RuleMatch[] = [
    { domainSuffix: ['openai.com'] },
    { domainSuffix: ['a.com', 'b.com'], port: [443], network: 'tcp' },
    { ipCidr: ['10.0.0.0/8'], ipIsPrivate: true, portRange: ['1000:2000'] },
    { sourceIpCidr: ['192.168.1.50'], sourcePort: [5000], ipVersion: 6, protocol: ['bittorrent'], client: ['chromium'] },
    { geosite: ['netflix'], invert: true },
    { ruleSet: ['ads'] },
    { network: 'icmp' },
  ]
  for (const m of cases) {
    const r = round(m)
    assert.deepEqual(r.problems, [], JSON.stringify(m))
    assert.deepEqual(r.match, m)
    assert.equal(r.match!.logical, undefined)
  }
})

test('nested logical round-trips; invert at each level', () => {
  const m: RuleMatch = {
    invert: true,
    logical: {
      mode: 'or',
      rules: [
        { domainSuffix: ['a.com'], port: [443] },
        { logical: { mode: 'and', rules: [{ geoip: ['cn'] }, { network: 'udp', invert: true }] } },
      ],
    },
  }
  const r = round(m)
  assert.deepEqual(r.problems, [])
  assert.deepEqual(r.match, m)
})

test('same-type rows merge and dedupe; boxes give one flat match', () => {
  const g = newGroup([
    newRow('domainSuffix', ['a.com', ' b.com ']),
    newRow('domainSuffix', ['b.com', 'c.com']),
    newRow('port', ['443', '80']),
    newRow('port', ['443']),
  ])
  const r = treeToMatch(g)
  assert.deepEqual(r.match, { domainSuffix: ['a.com', 'b.com', 'c.com'], port: [443, 80] })
})

test('combination with one child reduces to that child (keeping invert)', () => {
  const g = newGroup()
  g.groups = [newGroup([newRow('domain', ['x.com'])])]
  assert.deepEqual(treeToMatch(g).match, { domain: ['x.com'] })
  g.invert = true
  assert.deepEqual(treeToMatch(g).match, { domain: ['x.com'], invert: true })
  g.groups[0]!.invert = true
  assert.deepEqual(treeToMatch(g).match, { invert: true, logical: { mode: 'and', rules: [{ domain: ['x.com'], invert: true }] } })
})

test('enable / disable combination', () => {
  const g = newGroup([newRow('domainSuffix', ['a.com'])])
  enableCombination(g)
  assert.equal(g.rows.length, 0)
  assert.equal(g.groups.length, 2)
  g.groups[1]!.rows.push(newRow('port', ['22']))
  g.mode = 'or'
  assert.deepEqual(treeToMatch(g).match, { logical: { mode: 'or', rules: [{ domainSuffix: ['a.com'] }, { port: [22] }] } })
  assert.equal(disableCombination(g), false, 'two groups cannot be flattened')
  g.groups.pop()
  assert.equal(disableCombination(g), true)
  assert.deepEqual(treeToMatch(g).match, { domainSuffix: ['a.com'] })
})

test('problems: empty, invalid values, rule-set mixing, depth, headless', () => {
  assert.deepEqual(treeToMatch(newGroup()).problems, ['至少填写一个匹配条件'])
  const bad = treeToMatch(newGroup([newRow('port', ['70000']), newRow('ipCidr', ['1.2.3.4/40', 'x']), newRow('sourcePortRange', ['9:1'])]))
  assert.equal(bad.match, undefined)
  assert.ok(bad.problems.some(p => p.startsWith('端口 “70000”')))
  assert.ok(bad.problems.some(p => p.includes('掩码')))
  assert.ok(bad.problems.some(p => p.startsWith('IP 段 “x”')))
  assert.ok(bad.problems.some(p => p.startsWith('来源端口范围 “9:1”')))

  const mixed = treeToMatch(newGroup([newRow('ruleSet', ['ads']), newRow('domainSuffix', ['a.com'])]))
  assert.ok(mixed.problems.includes(MSG_RULE_SET_MIXED))
  assert.ok(treeToMatch(newGroup([newRow('ruleSet', ['nope'])]), { ruleSets: ['ads'] }).problems.includes('规则集「nope」不存在'))

  const emptyChild = newGroup()
  emptyChild.groups = [newGroup([newRow('domain', ['a.com'])]), newGroup()]
  assert.ok(treeToMatch(emptyChild).problems.includes('组合里的第 2 组没有任何条件'))
  // nested: path labels, and the empty group's id is reported for highlighting
  const nested = newGroup()
  const inner = newGroup()
  inner.groups = [newGroup([newRow('domain', ['b.com'])]), newGroup()]
  nested.groups = [inner, newGroup([newRow('geosite', ['netflix'])])]
  assert.ok(treeToMatch(nested).problems.includes('组合里的第 1 组 › 第 2 组没有任何条件'))
  assert.deepEqual(emptyGroupIds(nested), [inner.groups[1]!.id])
  // inverted OR: no doubled corner brackets; geosite reads 访问 Netflix
  assert.equal(
    conditionPhrase({ invert: true, logical: { mode: 'or', rules: [{ domainKeyword: ['google'] }, { geosite: ['netflix'] }] } } as RuleMatch),
    '不满足（「访问域名含“google”的网站」 或者 「访问 Netflix」）',
  )
  // RE2: look-around / back-references / broken syntax are caught before saving
  assert.match(COND_META.domainRegex.validate('^(?=ads).*$')!, /RE2 不支持/)
  assert.match(COND_META.domainRegex.validate('(a)\\1')!, /反向引用/)
  assert.ok(COND_META.domainRegex.validate('([a-z'))
  assert.equal(COND_META.domainRegex.validate('(?i)^stun\\..+'), null)
  assert.equal(COND_META.domainRegex.validate('(?P<x>a+)\\.com$'), null)

  // depth: logical nested 4 times is refused
  let deep: RuleMatch = { domain: ['a.com'] }
  for (let i = 0; i < 4; i++)
    deep = { logical: { mode: 'and', rules: [deep, { port: [1] }] } }
  assert.ok(round(deep).problems.some(p => p.includes('最多嵌套 3 层')))

  const hl = treeToMatch(newGroup([newRow('geosite', ['cn']), newRow('network', ['icmp'])]), { headless: true })
  assert.ok(hl.problems.some(p => p.includes('网站分类')))
  assert.ok(hl.problems.some(p => p.includes('TCP 或 UDP')))
  assert.ok(typesInBox('target', true).every(t => COND_META[t].headless))
  assert.ok(!typesInBox('target', true).includes('ruleSet'))
})

test('COND_META covers every type with copy and a validator', () => {
  for (const t of COND_TYPES) {
    const m = COND_META[t]
    assert.ok(m.label && m.example !== undefined && m.describe, t)
    assert.equal(typeof m.validate(''), m.value === 'bool' ? 'object' : m.validate('') === null ? 'object' : 'string')
  }
  assert.equal(COND_META.domainSuffix.label, '网站及其子域名')
  assert.equal(COND_META.domainSuffix.normalize!('https://*.OpenAI.com/chat'), 'openai.com')
  assert.equal(COND_META.portRange.normalize!('8000-9000'), '8000:9000')
  assert.equal(COND_META.protocol.uncertainInTester, 'sniff')
})

test('client-only keys', () => {
  for (const k of ['processName', 'process_path', 'packageName', 'user', 'user_id', 'wifiSsid', 'network_type', 'clashMode', 'sourceMacAddress', 'sourceHostname'])
    assert.ok(isClientOnlyKey(k), k)
  for (const k of ['domain', 'network', 'sourceIpCidr'])
    assert.ok(!isClientOnlyKey(k), k)
})

test('parseRulesJson: v0.9 keys, nested logical, drop; rejects processName', () => {
  const ok = parseRulesJson(JSON.stringify([
    { match: { logical: { mode: 'or', rules: [{ domainSuffix: ['a.com'] }, { protocol: ['bittorrent'], invert: true }] } }, outbound: 'drop' },
    // a rule set may sit next to network / ipVersion (not port / source: server rule)
    { match: { network: 'tcp', ipVersion: 4, ruleSet: ['ads'] }, outbound: 'block' },
  ]), undefined, undefined, ['ads'])
  assert.deepEqual(ok.problems, [])
  assert.equal(ok.rules[0]!.outbound, 'drop')
  assert.equal(ok.rules[0]!.match.logical!.rules[1]!.invert, true)
  assert.deepEqual(ok.rules[1]!.match, { ruleSet: ['ads'], network: 'tcp', ipVersion: 4 })

  const bad = parseRulesJson(JSON.stringify([
    { match: { processName: ['chrome'] }, outbound: 'direct' },
    { match: { logical: { mode: 'xor', rules: [] } }, outbound: 'direct' },
    { match: { domain: ['a.com'], logical: { mode: 'and', rules: [{ port: [1] }] } }, outbound: 'direct' },
    { match: { logical: { mode: 'and', rules: [{ wifiSsid: ['home'] }] } }, outbound: 'direct' },
  ]))
  const has = (re: RegExp) => assert.ok(bad.problems.some(p => re.test(p)), `${re} in ${bad.problems.join(' | ')}`)
  has(new RegExp(`^#1: "processName"：${MSG_CLIENT_ONLY.slice(0, 10)}`))
  has(/^#2: 组合方式只能是/)
  has(/^#2: 组合条件里至少要有一个条件/)
  has(/^#3: 使用了组合条件时/)
  has(/^#4: "wifiSsid"/)
})

test('rulesSnapshot is order-independent inside logical children', () => {
  const a = { id: 1, enabled: true, outbound: 'direct' as const, note: '', match: { logical: { mode: 'and' as const, rules: [{ port: [1], domain: ['a.com'] }] } } }
  const b = { ...a, match: { logical: { rules: [{ domain: ['a.com'], port: [1] }], mode: 'and' as const } } }
  assert.equal(rulesSnapshot([a]), rulesSnapshot([b]))
})

test('describe: classic wording unchanged, v0.9 sentences', () => {
  const label = (r: string) => (r === 'node:1' ? '香港-01' : r)
  assert.equal(describeRule({ match: { domainSuffix: ['openai.com'] }, outbound: 'node:1' }, label), '访问 openai.com 时 → 走 香港-01')
  assert.equal(describeCondition({ domainSuffix: ['openai.com'], port: [443], sourceIpCidr: ['192.168.1.5'] }), '访问 openai.com 及子域名 并且 端口是 443 并且 来源是 192.168.1.5时')
  assert.equal(describeCondition({ domainSuffix: ['openai.com'], invert: true }), '不满足「访问 openai.com 及子域名」时')
  assert.equal(
    describeCondition({ logical: { mode: 'or', rules: [{ geosite: ['cn'] }, { protocol: ['bittorrent'] }] } }),
    '「访问国内网站」 或者 「流量是 BT 下载」时',
  )
  assert.equal(describeCondition({ ruleSet: ['ads'] }, n => `广告列表(${n})`), '访问规则集 广告列表(ads) 里的目标时')
  assert.equal(describeOutbound('drop', label), '静默拦截（丢弃连接，对方等到超时）')
  // every COND_META type has a sentence
  for (const t of COND_TYPES) {
    const meta = COND_META[t]
    const v = meta.value === 'bool' ? ['true'] : meta.options ? [meta.options[0]!.value] : [meta.value === 'ints' ? '443' : t === 'portRange' || t === 'sourcePortRange' ? '1:2' : t === 'ruleSet' ? 'ads' : t.includes('Cidr') ? '1.1.1.1' : 'x.com']
    const g = newGroup([newRow(t, v)])
    const m = treeToMatch(g).match!
    assert.ok(m, t)
    const s = describeCondition(m)
    assert.ok(s.length > 2 && !s.includes('undefined'), `${t}: ${s}`)
  }
})

test('chips for v0.9 fields and logical leaves', () => {
  assert.deepEqual(ruleChips({ domainSuffix: ['a.com'] }).map(c => c.label), ['后缀'])
  const c = ruleChips({ logical: { mode: 'and', rules: [{ ipIsPrivate: true }, { protocol: ['dns'], ipVersion: 6 }] } })
  assert.deepEqual(c.map(x => `${x.label}:${x.value}`), ['内网地址:是', 'IP版本:IPv6', '流量类型:dns'])
  assert.ok(isClassicMatch({ domain: ['a.com'], network: 'udp' }))
  assert.ok(!isClassicMatch({ domain: ['a.com'], network: 'icmp' }))
})

test('warnings, sniff and uncertain categories', () => {
  assert.deepEqual(ruleWarnings({ network: 'icmp' }, { context: 'device', gateway: false, proxy: true }).map(w => w.level), ['error'])
  assert.deepEqual(ruleWarnings({ network: 'icmp' }, { context: 'device', gateway: true }), [])
  assert.ok(ruleWarnings({ sourcePort: [1] }, { context: 'device', proxy: true, gateway: false }).some(w => w.text === '来源条件通常用于旁路由模式'))
  assert.ok(usesSniff({ logical: { mode: 'and', rules: [{ client: ['safari'] }] } }))
  assert.ok(ruleWarnings({ protocol: ['tls'] }, { context: 'global' }).some(w => w.text.includes('0.3 秒')))
  const sets = [{ name: 'mine', kind: 'inline' as const }, { name: 'web', kind: 'remote' as const }]
  assert.deepEqual(uncertainCategories({ ruleSet: ['mine'] }, sets), [])
  assert.deepEqual(uncertainCategories({ ruleSet: ['web'], sourceIpCidr: ['1.1.1.1'], protocol: ['tls'], geoip: ['cn'] }, sets).sort(), ['geo', 'remote-set', 'sniff', 'source'])
  assert.deepEqual(uncertainNotes('无规则命中，使用默认出口；设备规则 #2 含来源条件：取决于是哪台设备/哪个端口发起的连接，按未命中处理'), ['设备规则 #2 含来源条件：取决于是哪台设备/哪个端口发起的连接，按未命中处理'])
  assert.deepEqual(uncertainNotes('命中规则 #1：域名'), [])
})
