import type { AssistCtx } from '../src/utils/yamlAssist.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { yamlCompletions, yamlCursorContext, yamlHover } from '../src/utils/yamlAssist.ts'

const DOC = [
  '# 头部注释', // 1
  'rules:', // 2
  '  # 1. x', // 3
  '  - note: AI', // 4
  '    match:', // 5
  '      domainSuffix: [openai.com, an', // 6
  '      port:', // 7
  '        - 443', // 8
  '        - ', // 9
  '    outbound: node:3 # 香港01', // 10
  '    backups:', // 11
  '      - ', // 12
  '    ', // 13
  '  - match:', // 14
  '      logical:', // 15
  '        mode: and', // 16
  '        rules:', // 17
  '          - geosite: [cn]', // 18
  '          - net', // 19
  '    outb', // 20
].join('\n')
const LINES = DOC.split('\n')
const end = (line: number) => LINES[line - 1]!.length + 1
const A: AssistCtx = { scope: 'device', nodes: [{ id: 3, name: '香港01' }, { id: 5, name: '日本02' }], relays: [{ id: 1, name: '广州中转' }], ruleSets: ['my-sites'] }
const labels = (line: number, col = end(line), a = A, text = DOC) => yamlCompletions(text, line, col, a).map(i => i.label)

test('cursor context: paths, kinds, prefixes (works on a broken document)', () => {
  assert.deepEqual(yamlCursorContext(DOC, 6, end(6)), { path: ['rules', 0, 'match', 'domainSuffix'], kind: 'seq-item', key: 'domainSuffix', prefix: 'an', prefixStart: 34, presentKeys: [], siblings: {} })
  const v = yamlCursorContext(DOC, 10, 19)
  assert.equal(v.kind, 'value')
  assert.deepEqual(v.path, ['rules', 0, 'outbound'])
  assert.equal(v.prefix, 'node')
  assert.equal(v.prefixStart, 15)
  const item = yamlCursorContext(DOC, 12, end(12))
  assert.equal(item.kind, 'seq-item')
  assert.equal(item.key, 'backups')
  assert.equal(item.siblings.outbound, 'node:3')
  const k = yamlCursorContext(DOC, 13, end(13))
  assert.equal(k.kind, 'key')
  assert.deepEqual(k.path, ['rules', 0])
  assert.deepEqual(new Set(k.presentKeys), new Set(['note', 'match', 'outbound', 'backups']))
  const nested = yamlCursorContext(DOC, 19, end(19))
  assert.deepEqual(nested.path, ['rules', 1, 'match', 'logical', 'rules', 1])
  assert.equal(nested.prefix, 'net')
  assert.deepEqual(yamlCursorContext(DOC, 20, end(20)).path, ['rules', 1])
  assert.deepEqual(yamlCursorContext(DOC, 16, end(16)).path, ['rules', 1, 'match', 'logical', 'mode'])
  // a fresh `- ` item starts an empty mapping (no keys from the item above)
  const fresh = yamlCursorContext('rules:\n  - match: {domain: [a.com]}\n    outbound: direct\n  - ', 4, 5)
  assert.deepEqual(fresh.path, ['rules', 1])
  assert.deepEqual(fresh.presentKeys, [])
  // zero-indent sequences
  assert.deepEqual(yamlCursorContext('rules:\n- match:\n    port: [1]\n  ', 4, 3).path, ['rules', 0])
})

test('completions: rule keys, match keys, logical keys, root', () => {
  assert.deepEqual(labels(20), ['note', 'enabled', 'outbound', 'backups'])
  const fresh = labels(4, 5, A, 'rules:\n  - match: {domain: [a.com]}\n    outbound: direct\n  - ')
  assert.ok(fresh.includes('新规则') && fresh.includes('match') && !fresh.includes('stage'))
  assert.ok(labels(2, 5, { ...A, scope: 'global' }, 'rules:\n  - ').includes('stage'))
  // a new logical.rules item: every condition (geosite is in the item above, not this one)
  const m = labels(19)
  assert.ok(m.includes('network') && m.includes('invert') && m.includes('geosite'), m.join())
  const partial = labels(4, 7, A, 'rules:\n  - match:\n      geosite: [cn]\n      \n')
  assert.ok(!partial.includes('geosite') && !partial.includes('logical') && partial.includes('port'), 'present keys skipped; logical only in an empty match')
  const em = labels(3, 7, A, 'rules:\n  - match:\n      \n    outbound: direct')
  assert.ok(em.includes('logical') && em.includes('domainSuffix'))
  const snip = yamlCompletions('rules:\n  - match:\n      \n', 3, 7, A).find(i => i.label === 'network')!
  assert.equal(snip.insertText, 'network: ${1|tcp,udp,icmp|}')
  assert.ok(snip.snippet && snip.documentation.includes('**network**'))
  assert.deepEqual(labels(1, 1, A, ''), ['rules'])
  // at the dash column of the rule list: a whole new `- ` item
  const item = yamlCompletions('rules:\n  - match: {domain: [a.com]}\n    outbound: direct\n  ', 4, 3, A)
  assert.deepEqual(item.map(i => i.label), ['- 新规则'])
  assert.ok(item[0]!.insertText.startsWith('- match:\n    ${1:domainSuffix}'))
  assert.deepEqual(labels(4, 9, A, 'rules:\n  - match:\n      logical:\n        \n'), ['mode', 'rules'])
})

test('completions: outbound, backups, enums, bools, geo, rule sets', () => {
  const ob = labels(1, 13, A, '- outbound: ')
  assert.deepEqual(ob, ['direct', 'block', 'drop', 'node:3', 'node:5', 'relay:1'])
  const ni = yamlCompletions('- outbound: ', 1, 13, A).find(i => i.label === 'node:5')!
  assert.equal(ni.detail, '节点：日本02')
  // backups: not the current outbound (block list and flow list)
  assert.deepEqual(labels(12), ['node:5', 'relay:1'])
  assert.deepEqual(labels(2, 15, A, 'rules:\n  - backups: [\n    outbound: node:5'), ['node:3', 'relay:1'])
  assert.deepEqual(labels(16), ['and', 'or'])
  assert.deepEqual(labels(1, 18, A, '- match: {}\n  enabled: '), [])
  assert.deepEqual(labels(2, 12, A, '- note: x\n  enabled: '), ['true', 'false'])
  assert.deepEqual(labels(1, 16, A, '      network: '), ['tcp', 'udp', 'icmp'])
  assert.ok(labels(1, 16, A, '      geosite: [').includes('category-ads-all'))
  assert.deepEqual(labels(1, 16, A, '      ruleSet: ['), ['my-sites'])
  // a list key in value position gets a [value]
  assert.ok(yamlCompletions('      protocol: ', 1, 17, A).some(i => i.insertText === '[bittorrent]'))
  assert.deepEqual(labels(2, 15, { ...A, scope: 'global' }, 'rules:\n  - stage: '), ['pre'])
})

test('hover: keys (by container) and values', () => {
  const k = yamlHover(DOC, 6, 9, A)!
  assert.match(k.markdown, /^\*\*domainSuffix\*\* · 网站及其子域名/)
  assert.deepEqual(k.range, { line: 6, startCol: 7, endCol: 19 })
  assert.match(yamlHover(DOC, 16, 10, A)!.markdown, /\*\*logical\.mode\*\*/)
  assert.match(yamlHover(DOC, 17, 10, A)!.markdown, /\*\*logical\.rules\*\*/)
  assert.match(yamlHover(DOC, 2, 2, A)!.markdown, /\*\*rules\*\* · 规则列表/)
  assert.equal(yamlHover(DOC, 10, 17, A)!.markdown, '节点：香港01')
  assert.match(yamlHover('- outbound: node:9', 1, 15, A)!.markdown, /不存在的节点/)
  assert.match(yamlHover('- outbound: relay:1', 1, 15, A)!.markdown, /中转机：广州中转/)
  assert.match(yamlHover(DOC, 18, 24, A)!.markdown, /国内网站/)
  assert.match(yamlHover(DOC, 16, 16, A)!.markdown, /并且/)
  assert.match(yamlHover('- remark: x', 1, 4, A)!.markdown, /不认识的字段/)
  assert.equal(yamlHover(DOC, 1, 3, A), null)
})
