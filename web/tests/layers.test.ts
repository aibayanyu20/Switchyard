import type { Rule } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  deviceHighlightIndex,
  devicesOnNode,
  inheritedCounts,
  globalCounts,
  inheritedTitle,
  isGlobalLayer,
  layeredNodeRefs,
  layerHitText,
  MAX_RULES,
  packTargetText,
  parseRulesJson,
  RULE_KEYS,
  validateRulesValue,
  resolvePackTarget,
  ruleCountWithInherited,
  rulesSnapshot,
  rulesToJson,
  smartInitialOutbound,
  toggleExcluded,
} from '../src/utils/layers.ts'
import { getPack } from '../src/utils/presets.ts'

const rule = (outbound: Rule['outbound'], match: Rule['match'] = { domain: ['x.com'] }, enabled = true, note = ''): Rule =>
  ({ id: 1, enabled, match, outbound, note })

test('resolvePackTarget per context', () => {
  const ai = getPack('ai')!
  const ads = getPack('ads')!
  const lan = getPack('lan')!
  assert.equal(resolvePackTarget(ads, 'node', 'node:3'), 'block')
  assert.equal(resolvePackTarget(lan, 'global'), 'direct')
  // proxy packs: node context → this node, others need a picker
  assert.equal(resolvePackTarget(ai, 'node', 'node:3'), 'node:3')
  assert.equal(resolvePackTarget(ai, 'device', 'node:3'), null)
  assert.equal(resolvePackTarget(ai, 'global', 'node:3'), null)
  assert.equal(resolvePackTarget(ai, 'node', null), null)
  assert.equal(resolvePackTarget(ai, 'node', 'direct'), null)
  assert.equal(packTargetText('proxy', 'node'), '走本节点')
  assert.equal(packTargetText('proxy', 'global'), '走代理')
  assert.equal(packTargetText('block', 'device'), '拦截')
})

test('rulesToJson round-trips through parseRulesJson without ids', () => {
  const rs = [rule('node:2', { geosite: ['netflix'], port: [443] }, false, 'N'), rule('direct', { ipCidr: ['10.0.0.0/8'], network: 'tcp' })]
  const text = rulesToJson(rs)
  assert.ok(!text.includes('"id"'))
  const back = parseRulesJson(text, new Set([2]))
  assert.deepEqual(back.problems, [])
  assert.deepEqual(back.rules, rs.map(r => ({ ...r, id: 0 })))
})

test('parseRulesJson accepts {rules}, defaults enabled/note, empty text', () => {
  assert.deepEqual(parseRulesJson('  '), { rules: [], problems: [] })
  assert.deepEqual(parseRulesJson('{"rules": null}'), { rules: [], problems: [] })
  const r = parseRulesJson('{"rules":[{"match":{"domainSuffix":["openai.com"]},"outbound":"block"}]}')
  assert.deepEqual(r.problems, [])
  assert.deepEqual(r.rules, [{ id: 0, enabled: true, match: { domainSuffix: ['openai.com'] }, outbound: 'block', note: '' }])
})

test('parseRulesJson reports problems with 1-based positions', () => {
  assert.match(parseRulesJson('[').problems[0]!, /JSON 格式错误/)
  assert.match(parseRulesJson('{"a":1}').problems[0]!, /最外层/)
  const r = parseRulesJson(JSON.stringify([
    { match: { domain: ['ok.com'] }, outbound: 'direct' },
    { match: { port: [70000] }, outbound: 'proxy' },
    { match: {}, outbound: 'node:9' },
    { match: { foo: ['x'] }, outbound: 'direct', enabled: 'yes' },
    { match: { network: 'sctp', geosite: ['Bad Name'] }, outbound: 'direct' },
    'nope',
  ]), new Set([1]))
  assert.equal(r.rules.length, 0, 'any problem → no rules')
  const has = (re: RegExp) => assert.ok(r.problems.some(p => re.test(p)), `${re} in ${r.problems.join(' | ')}`)
  has(/^#2: outbound/)
  has(/^#2: 端口 “70000”/)
  has(/^#3: 节点 #9 不存在/)
  has(/^#3: 至少填写一个匹配条件/)
  has(/^#4: 不认识的匹配条件 "foo"/)
  has(/^#4: enabled/)
  has(/^#5: network/)
  has(/^#5: geosite 名称/)
  has(/^#6: 每条规则/)
  assert.ok(!r.problems.some(p => p.startsWith('#1')))
  const many = JSON.stringify(Array.from({ length: MAX_RULES + 1 }, () => ({ match: { domain: ['a.com'] }, outbound: 'direct' })))
  assert.match(parseRulesJson(many).problems[0]!, /最多 1000 条/)
})

test('inherited counts and texts', () => {
  const nodes = [{ id: 1, rules: [rule('direct'), rule('block', undefined, false)] }, { id: 2, rules: null }]
  const global = [rule('direct'), rule('direct'), rule('direct', undefined, false)]
  const z = { pre: 0, excluded: 0 }
  assert.deepEqual(inheritedCounts({ defaultOutbound: 'node:1' }, nodes, global), { ...z, node: 1, global: 2 })
  assert.deepEqual(inheritedCounts({ defaultOutbound: 'node:1', inheritNodeRules: false, inheritGlobalRules: true }, nodes, global), { ...z, node: 0, global: 2 })
  assert.deepEqual(inheritedCounts({ defaultOutbound: 'direct', inheritGlobalRules: false }, nodes, global), { ...z, node: 0, global: 0 })
  assert.deepEqual(inheritedCounts({ defaultOutbound: 'node:7' }, nodes, null), { ...z, node: 0, global: 0 })
  assert.equal(ruleCountWithInherited(3, { node: 2, global: 3 }), '3 条 + 继承 5 条')
  assert.equal(ruleCountWithInherited(3, { node: 0, global: 0 }), '3 条')
  assert.equal(inheritedTitle({ node: 2, global: 3 }), '节点规则 2 条，全局规则 3 条')
  assert.equal(inheritedTitle({ node: 0, global: 1 }), '全局规则 1 条')
  assert.equal(inheritedTitle({ pre: 1, node: 0, global: 1, excluded: 2 }), '前置全局规则 1 条，全局规则 1 条，已排除 2 条')
  assert.equal(ruleCountWithInherited(0, { pre: 2, node: 0, global: 1 }), '0 条 + 继承 3 条')
})

test('v0.11: 前置 / 后置 counts and exclusions', () => {
  const g = (id: number, stage: Rule['stage'], enabled = true): Rule => ({ ...rule('direct', undefined, enabled), id, stage })
  const global = [g(1, 'pre'), g(2, 'pre'), g(3, 'pre', false), g(4, ''), g(5, undefined), g(6, '')]
  assert.deepEqual(globalCounts(global), { pre: 2, global: 3, excluded: 0 })
  // disabled rules are not counted as excluded; unknown ids are ignored
  assert.deepEqual(globalCounts(global, [2, 3, 6, 99]), { pre: 1, global: 2, excluded: 2 })
  assert.deepEqual(globalCounts(null, [1]), { pre: 0, global: 0, excluded: 0 })
  assert.deepEqual(inheritedCounts({ defaultOutbound: 'direct', excludedGlobalRules: [1, 4] }, [], global), { node: 0, pre: 1, global: 2, excluded: 2 })
  assert.deepEqual(inheritedCounts({ defaultOutbound: 'direct', inheritGlobalRules: false, excludedGlobalRules: [1] }, [], global), { node: 0, pre: 0, global: 0, excluded: 0 })
  assert.deepEqual(toggleExcluded([5, 2], 3, true), [2, 3, 5])
  assert.deepEqual(toggleExcluded([2, 3], 3, true), [2, 3])
  assert.deepEqual(toggleExcluded([2, 3], 3, false), [2])
  assert.deepEqual(toggleExcluded(undefined, 7, false), [])
  assert.ok(isGlobalLayer('pre') && isGlobalLayer('global'))
  assert.ok(!isGlobalLayer('device') && !isGlobalLayer('external'))
})

test('devicesOnNode splits by inheritNodeRules', () => {
  const ds = [
    { name: 'a', defaultOutbound: 'node:1' as const },
    { name: 'b', defaultOutbound: 'node:1' as const, inheritNodeRules: false },
    { name: 'c', defaultOutbound: 'node:2' as const },
    { name: 'd', defaultOutbound: 'direct' as const },
  ]
  const r = devicesOnNode(ds, 1)
  assert.deepEqual(r.inheriting.map(d => d.name), ['a'])
  assert.deepEqual(r.optedOut.map(d => d.name), ['b'])
})

test('layeredNodeRefs ignores self references', () => {
  const m = layeredNodeRefs([
    { id: 1, name: '香港-01', rules: [rule('node:1'), rule('node:2'), rule('node:2')] },
    { id: 2, name: '美国', rules: [rule('direct')] },
  ], [rule('node:2'), rule('node:1'), { ...rule('node:1'), stage: 'pre' }])
  assert.deepEqual(m.get(2), ['节点 香港-01 的规则', '全局规则'])
  assert.deepEqual(m.get(1), ['全局规则', '前置全局规则'])
  assert.equal(layeredNodeRefs([], null).size, 0)
})

test('layeredNodeRefs counts 备用节点 of node and global rules', () => {
  const m = layeredNodeRefs([
    { id: 1, name: '香港-01', rules: [{ ...rule('node:2'), backups: ['node:7', 'node:1'] }] },
  ], [{ ...rule('node:1'), backups: ['node:8'] }, { ...rule('direct'), stage: 'pre' }])
  assert.deepEqual(m.get(7), ['节点 香港-01 的规则'])
  assert.deepEqual(m.get(8), ['全局规则'])
  assert.deepEqual(m.get(1), ['全局规则']) // its own rule's backup does not count
})

test('layerHitText and deviceHighlightIndex', () => {
  assert.equal(layerHitText({ layer: 'device', layerIndex: 1, ruleIndex: 1, note: 'AI' }), '命中第 2 条设备规则「AI」')
  assert.equal(layerHitText({ layer: 'node', layerIndex: 0, ruleIndex: -1, source: { nodeId: 3, nodeName: '香港-01' } }), '命中节点「香港-01」的第 1 条规则')
  assert.equal(layerHitText({ layer: 'global', layerIndex: 2, ruleIndex: -1 }), '命中第 3 条全局规则')
  assert.equal(layerHitText({ layer: 'pre', layerIndex: 0, ruleIndex: -1 }), '命中第 1 条前置全局规则')
  assert.equal(deviceHighlightIndex({ layer: 'pre', ruleIndex: -1 }), null)
  assert.equal(layerHitText({ layer: 'default', layerIndex: -1, ruleIndex: -1 }), '没有命中任何规则，使用默认出口')
  assert.equal(layerHitText({ layer: 'builtin', layerIndex: -1, ruleIndex: -1 }), '由内置规则决定')
  // pre-v0.4 server
  assert.equal(layerHitText({ ruleIndex: 0 }), '命中第 1 条设备规则')
  assert.equal(layerHitText({ ruleIndex: -1 }), '没有命中任何规则，使用默认出口')
  assert.equal(deviceHighlightIndex({ ruleIndex: 2 }), 2)
  assert.equal(deviceHighlightIndex({ layer: 'device', ruleIndex: 0 }), 0)
  assert.equal(deviceHighlightIndex({ layer: 'default', ruleIndex: -1 }), -1)
  assert.equal(deviceHighlightIndex({ layer: 'global', ruleIndex: -1 }), null)
  assert.equal(deviceHighlightIndex({ layer: 'builtin', ruleIndex: -1 }), null)
})

test('rulesSnapshot ignores ids, key order and empty matchers', () => {
  const a: Rule = { id: 5, enabled: true, match: { port: [443], domain: ['a.com'], geoip: [] }, outbound: 'direct', note: 'x' }
  const b: Rule = { id: 0, enabled: true, match: { domain: ['a.com'], port: [443], network: '' }, outbound: 'direct', note: 'x' }
  assert.equal(rulesSnapshot([a]), rulesSnapshot([b]))
  assert.notEqual(rulesSnapshot([a]), rulesSnapshot([{ ...b, enabled: false }]))
  assert.notEqual(rulesSnapshot([a, b]), rulesSnapshot([a]))
})

test('smartInitialOutbound: node context keeps this node even when preferred() would pick another', () => {
  const preferred = () => 'node:9' as const
  assert.equal(smartInitialOutbound('node', 'node:3', preferred), 'node:3')
  assert.equal(smartInitialOutbound('device', 'node:3', preferred), 'node:9')
  assert.equal(smartInitialOutbound('global', undefined, preferred), 'node:9')
  assert.equal(smartInitialOutbound('node', 'direct', () => null), 'direct')
  assert.equal(smartInitialOutbound('device', undefined, () => null), 'direct')
})

test('v0.16 validateRulesValue: structured problems with paths; parseRulesJson stays the thin wrapper', () => {
  const data = { rules: [
    { match: { port: [70000] }, outbound: 'node:9', remark: 'x' },
    { match: { domainSuffix: ['a.com'] }, outbound: 'direct', backups: ['node:1'] },
  ] }
  const strict = validateRulesValue(data, { scope: 'device', nodeIds: new Set([1]) })
  assert.equal(strict.rules, null)
  const at = (re: RegExp) => strict.problems.find(p => re.test(p.message))!
  assert.deepEqual(at(/70000/).path, ['rules', 0, 'match', 'port', 0])
  assert.deepEqual(at(/节点 #9/).path, ['rules', 0, 'outbound'])
  assert.deepEqual(at(/remark/).path, ['rules', 0, 'remark'])
  assert.equal(at(/remark/).severity, 'warning')
  assert.deepEqual(at(/只有走节点或中转机/).path, ['rules', 1, 'backups'])
  assert.equal(at(/只有走节点或中转机/).ruleIndex, 1)
  // the lenient wrapper: errors only, "#n: " prefixes, no rule-level warnings
  const loose = parseRulesJson(JSON.stringify(data), new Set([1]))
  assert.ok(loose.problems.every(p => /^#\d: /.test(p)))
  assert.ok(!loose.problems.some(p => p.includes('remark')))
  // strict top level
  assert.match(validateRulesValue({ rules: [], x: 1 }, { scope: 'node' }).problems[0]!.message, /顶层只能有 rules/)
  assert.deepEqual(validateRulesValue({ rules: [], x: 1 }).problems, [])
  assert.deepEqual(validateRulesValue(null, { scope: 'node' }), { rules: [], problems: [] })
  assert.ok(RULE_KEYS.includes('backups') && RULE_KEYS.includes('stage'))
})
