import type { Rule } from '../src/api/types.ts'
import type { CodeLang, DocContext } from '../src/utils/ruleDoc.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { rulesToJson } from '../src/utils/layers.ts'
import {
  formatProblem,
  insertByValue,
  insertYamlText,
  mapServerProblem,
  normalizeRules,
  parseRulesDoc,
  ruleIndexAtLine,
  ruleLine,
  rulesToJsonDoc,
  rulesToYaml,
  serializeRules,
  serverProblemRuleIndex,
} from '../src/utils/ruleDoc.ts'
import { exampleRules, RULE_EXAMPLES } from '../src/utils/ruleExamples.ts'

const names: Record<string, string> = { 'node:1': '香港01', 'node:2': '日本02', 'relay:1': '广州中转' }
const refName = (ref: string) => names[ref]
const ctx = (scope: DocContext['scope'] = 'device', extra: Partial<DocContext> = {}): DocContext => ({
  scope,
  nodeIds: new Set([1, 2]),
  relayIds: new Set([1]),
  ruleSetNames: ['my-sites'],
  gateway: true,
  ...extra,
})
const LANGS: CodeLang[] = ['yaml', 'json']

function rule(p: Partial<Rule>): Rule {
  return { id: 0, enabled: true, note: '', match: { domainSuffix: ['a.com'] }, outbound: 'direct', ...p }
}

/** lists the visual editor can produce (fixtures beyond the examples) */
const FIXTURES: Rule[][] = [
  [],
  [rule({ id: 7, note: '  spaced  ', match: { domainSuffix: ['openai.com'], port: [443, 8443], portRange: [':100', '200:'] }, outbound: 'node:1', backups: ['node:2'] })],
  [rule({ match: { domain: ['true', 'null', '123'], domainKeyword: ['yes', 'on'] } }), rule({ enabled: false, outbound: 'drop' })],
  [rule({ match: { domainRegex: ['^a\\.(b|c){1,3}$', 'x # y', '\'q\''] }, outbound: 'block' })],
  [rule({ match: { geosite: ['geolocation-!cn', 'category-ads-all'], network: 'tcp', ipVersion: 4 } })],
  [rule({ match: { logical: { mode: 'or', rules: [{ logical: { mode: 'and', rules: [{ geoip: ['cn'], invert: true }, { port: [80] }] } }, { ruleSet: ['my-sites'] }] }, invert: true }, outbound: 'relay:1', backups: ['node:1', 'node:2'] })],
  [rule({ note: '中文 备注: 带冒号 # 和井号', match: { sourceIpCidr: ['192.168.1.0/24', 'fd00::/8'], sourcePort: [1], sourcePortRange: ['1:2'], protocol: ['tls', 'quic'], client: ['chromium'] } })],
]

test('round trip: every example and fixture, both languages, every scope', () => {
  const lists: Array<{ name: string, rules: Rule[], scope: DocContext['scope'] }> = []
  for (const ex of RULE_EXAMPLES) {
    for (const scope of ex.scopes ?? ['device', 'node', 'global'] as const)
      lists.push({ name: `${ex.id}/${scope}`, rules: exampleRules(ex, { nodeIds: [1, 2], relayIds: [1], scope }), scope })
  }
  FIXTURES.forEach((rules, i) => lists.push({ name: `fixture ${i}`, rules, scope: 'device' }))
  lists.push({ name: 'global stages', scope: 'global', rules: [rule({ note: 'post' }), rule({ note: 'pre', stage: 'pre' }), rule({ note: 'pre2', stage: 'pre', outbound: 'block' })] })
  for (const { name, rules, scope } of lists) {
    for (const lang of LANGS) {
      const text = serializeRules(rules, lang, { scope, label: 'my-laptop', defaultLine: '香港01', refName })
      const back = parseRulesDoc(text, lang, ctx(scope))
      assert.deepEqual(back.problems, [], `${name} ${lang}:\n${text}`)
      const want = normalizeRules(scope === 'global' ? [...rules.filter(r => r.stage === 'pre'), ...rules.filter(r => r.stage !== 'pre')] : rules, scope)
      assert.deepEqual(back.rules, want, `${name} ${lang}`)
      // the other language reads the same
      const other = lang === 'yaml' ? 'json' : 'yaml'
      const again = parseRulesDoc(serializeRules(back.rules!, other, { scope }), other, ctx(scope))
      assert.deepEqual(again.rules, want, `${name} ${lang}→${other}`)
    }
  }
})

test('YAML style: header, rule sentences, ref names, flow lists, quoted port ranges, stage sections', () => {
  const text = rulesToYaml([
    rule({ note: 'AI 网站', match: { domainSuffix: ['openai.com', 'anthropic.com'], portRange: ['8000:9000'] }, outbound: 'node:1', backups: ['node:2'] }),
    rule({ match: { geosite: ['cn'] }, outbound: 'node:9' }),
  ], { scope: 'device', label: 'my-laptop', defaultLine: '香港01（备用：日本02）', refName })
  const lines = text.split('\n')
  assert.equal(lines[0], '# Switchyard 分流规则 · 设备「my-laptop」')
  assert.match(lines[1]!, /^# 从上往下检查，命中第一条就停；都没命中时走默认出口：香港01（备用：日本02）$/)
  assert.ok(text.includes('rules:\n  # 1. 访问 openai.com、anthropic.com 的端口 8000–9000 时 → 走 香港01（+1 备用）'))
  assert.ok(text.includes('      domainSuffix: [openai.com, anthropic.com]\n'))
  assert.ok(text.includes('      portRange: ["8000:9000"]\n'))
  assert.ok(text.includes('    outbound: node:1 # 香港01\n'))
  assert.ok(text.includes('    backups: [node:2] # 日本02\n'))
  assert.ok(text.includes('    outbound: node:9 # 不存在的节点\n'))
  assert.ok(/\n\n {2}# 2\. /.test(text), 'blank line between rules')
  assert.ok(!/\bid:|enabled: true|stage:/.test(text))

  const g = rulesToYaml([rule({ note: 'b' }), rule({ note: 'a', stage: 'pre' })], { scope: 'global' })
  const pre = g.indexOf('── 前置规则')
  const post = g.indexOf('── 后置规则')
  assert.ok(pre > 0 && post > pre && g.indexOf('    stage: pre') > pre && g.indexOf('    stage: pre') < post)
  // non-global scopes never write stage
  assert.ok(!rulesToYaml([rule({ stage: 'pre' })], { scope: 'device' }).includes('stage'))
  assert.equal(rulesToYaml([], { scope: 'node', header: false }), 'rules: []\n')
})

test('JSON style: {rules}, omitted defaults, legacy rulesToJson still parses', () => {
  const text = rulesToJsonDoc([rule({ id: 3, enabled: false, note: ' x ', backups: [] })], 'device')
  assert.deepEqual(JSON.parse(text), { rules: [{ note: 'x', enabled: false, match: { domainSuffix: ['a.com'] }, outbound: 'direct' }] })
  // the pre-v0.16 bare list is accepted
  const legacy = parseRulesDoc(rulesToJson([rule({ note: 'n' })]), 'json', ctx())
  assert.deepEqual(legacy.problems, [])
  assert.equal(legacy.rules![0]!.note, 'n')
  // empty / null documents mean no rules
  for (const lang of LANGS) {
    assert.deepEqual(parseRulesDoc('', lang, ctx()), { rules: [], problems: [] })
    assert.deepEqual(parseRulesDoc('null', lang, ctx()).rules, [])
  }
  assert.deepEqual(parseRulesDoc('rules:\n', 'yaml', ctx()).rules, [])
  assert.deepEqual(parseRulesDoc('# only comments\n', 'yaml', ctx()).rules, [])
})

function only(text: string, lang: CodeLang, c = ctx()) {
  const r = parseRulesDoc(text, lang, c)
  return { r, p: r.problems[0]! }
}

test('YAML syntax errors carry their line', () => {
  const tab = only('rules:\n  - match:\n\t    domain: [a.com]\n    outbound: direct\n', 'yaml')
  assert.equal(tab.r.rules, null)
  assert.equal(tab.p.line, 3)
  assert.equal(tab.p.message, '不能用 Tab 缩进，请用空格')
  assert.equal(formatProblem(tab.p), '第 3 行：不能用 Tab 缩进，请用空格')

  const flow = only('rules:\n  - match:\n      domain: [a.com\n    outbound: direct\n', 'yaml')
  assert.equal(flow.r.rules, null)
  assert.ok(flow.p.line >= 3 && flow.p.line <= 4, String(flow.p.line))

  const dup = only('rules:\n  - match:\n      domain: [a.com]\n    outbound: direct\n    outbound: block\n', 'yaml')
  assert.equal(dup.p.message, '同一层里字段重复了')
  assert.equal(dup.p.line, 5)

  const colon = only('rules:\n  - match:\n      domain:[a.com]\n    outbound: direct\n', 'yaml')
  assert.equal(colon.r.rules, null)
  assert.ok(colon.p.line >= 3)
})

test('JSON syntax errors map V8 positions to lines', () => {
  const trailing = only('{\n  "rules": [\n    {"match": {"domain": ["a.com"]}, "outbound": "direct"},\n  ]\n}', 'json')
  assert.equal(trailing.r.rules, null)
  assert.equal(trailing.p.line, 4)
  assert.match(trailing.p.message, /^JSON 格式错误：/)
  const comment = only('{\n  // no\n  "rules": []\n}', 'json')
  assert.equal(comment.p.line, 2)
  const cut = only('{\n  "rules": [', 'json')
  assert.equal(cut.p.line, 2)
  assert.match(cut.p.message, /少了 \] 或 \}/)
})

test('semantic problems point at the offending node', () => {
  const yaml = [
    'rules:', // 1
    '  - match:', // 2
    '      port: [443, 99999]', // 3
    '    outbound: direct', // 4
    '  - match:', // 5
    '      domainSuffix: [a.com]', // 6
    '    outbound: node:42', // 7
    '    remark: hi', // 8
    '  - match:', // 9
    '      processName: [x]', // 10
    '    outbound: direct', // 11
    '  - match:', // 12
    '      invert: true', // 13
    '    outbound: direct', // 14
    '  - match: {ruleSet: [nope]}', // 15
    '    outbound: node:1', // 16
    '    backups: [node:1]', // 17
  ].join('\n')
  const r = parseRulesDoc(yaml, 'yaml', ctx())
  assert.equal(r.rules, null)
  const by = (re: RegExp) => r.problems.find(p => re.test(p.message))!
  const port = by(/99999/)
  assert.equal(port.line, 3)
  assert.equal(port.ruleIndex, 0)
  assert.equal(port.col, 19)
  assert.equal(formatProblem(port), `第 3 行 · 第 1 条规则：${port.message}`)
  assert.equal(by(/节点 #42 不存在/).line, 7)
  const unknown = by(/不认识的字段 "remark"/)
  assert.equal(unknown.severity, 'warning')
  assert.equal(unknown.line, 8)
  assert.equal(unknown.col, 5)
  assert.equal(by(/processName/).line, 10)
  assert.equal(by(/只有 invert 没有条件/).line, 13)
  assert.equal(by(/规则集「nope」不存在/).line, 15)
  assert.equal(by(/备用节点不能和主节点相同/).line, 17)
  // errors first, then warnings
  const firstWarning = r.problems.findIndex(p => p.severity === 'warning')
  assert.ok(r.problems.slice(firstWarning).every(p => p.severity === 'warning'))

  // same checks in JSON
  const json = '{\n  "rules": [\n    {\n      "match": {"port": [70000]},\n      "outbound": "direct"\n    }\n  ]\n}'
  assert.equal(parseRulesDoc(json, 'json', ctx()).problems[0]!.line, 4)
})

test('document-level and scope checks', () => {
  const top = parseRulesDoc('rules: []\nextra: 1\n', 'yaml', ctx())
  assert.equal(top.rules, null)
  assert.match(top.problems[0]!.message, /顶层只能有 rules/)
  assert.equal(top.problems[0]!.line, 2)
  assert.match(parseRulesDoc('{"a": 1}', 'json', ctx()).problems[0]!.message, /顶层只能有 rules/)
  assert.match(parseRulesDoc('rules: 3\n', 'yaml', ctx()).problems[0]!.message, /rules 应该是一个列表/)

  const stageDoc = 'rules:\n  - stage: pre\n    match: {domain: [a.com]}\n    outbound: direct\n'
  // device: warning, ignored
  const dev = parseRulesDoc(stageDoc, 'yaml', ctx('device'))
  assert.equal(dev.problems[0]!.severity, 'warning')
  assert.match(dev.problems[0]!.message, /只有全局规则有 stage/)
  assert.equal(dev.rules![0]!.stage, undefined)
  // global: kept; post normalised; others rejected
  assert.equal(parseRulesDoc(stageDoc, 'yaml', ctx('global')).rules![0]!.stage, 'pre')
  assert.equal(parseRulesDoc(stageDoc.replace('pre', 'post'), 'yaml', ctx('global')).rules![0]!.stage, undefined)
  const bad = parseRulesDoc(stageDoc.replace('pre', 'first'), 'yaml', ctx('global'))
  assert.equal(bad.problems[0]!.message, 'stage 只能是 pre 或不写')
  assert.equal(bad.problems[0]!.line, 2)

  // ICMP needs 旁路由 on device rules
  const icmp = 'rules:\n  - match: {network: icmp}\n    outbound: block\n'
  assert.equal(parseRulesDoc(icmp, 'yaml', ctx('device', { gateway: false })).rules, null)
  assert.deepEqual(parseRulesDoc(icmp, 'yaml', ctx('device', { gateway: true })).problems, [])
  // existence checks are skipped while the lists are not loaded
  const loose = parseRulesDoc('rules:\n  - match: {ruleSet: [x]}\n    outbound: node:99\n', 'yaml', { scope: 'node' })
  assert.deepEqual(loose.problems, [])
  // ints as digit strings, as the API accepts
  assert.deepEqual(parseRulesDoc('rules:\n  - match: {port: ["443"]}\n    outbound: direct\n', 'yaml', ctx()).rules![0]!.match, { port: [443] })
})

test('mapServerProblem and the rule it names', () => {
  assert.deepEqual(mapServerProblem('设备 my laptop 规则 #3: 正则无效', 'device'), { stage: null, index: 2, rest: '正则无效' })
  assert.deepEqual(mapServerProblem('节点 香港 01 规则 #1: x', 'node'), { stage: null, index: 0, rest: 'x' })
  assert.deepEqual(mapServerProblem('前置全局规则 #2: y', 'global'), { stage: 'pre', index: 1, rest: 'y' })
  assert.deepEqual(mapServerProblem('全局规则 #1: z', 'global'), { stage: '', index: 0, rest: 'z' })
  assert.equal(mapServerProblem('别的问题', 'device'), null)
  assert.equal(mapServerProblem('全局规则 #1: z', 'device'), null)
  const doc: Rule[] = [rule({}), rule({ stage: 'pre' }), rule({}), rule({ stage: 'pre' })]
  assert.equal(serverProblemRuleIndex(doc, { stage: 'pre', index: 1, rest: '' }), 3)
  assert.equal(serverProblemRuleIndex(doc, { stage: '', index: 1, rest: '' }), 2)
  assert.equal(serverProblemRuleIndex(doc, { stage: null, index: 9, rest: '' }), null)
  const text = rulesToYaml([rule({}), rule({ note: 'second' })], { scope: 'device' })
  const l = ruleLine(text, 'yaml', 1)!
  assert.match(text.split('\n')[l - 1]!, /^ {2}- note: second$/)
  assert.equal(ruleIndexAtLine(text, l + 1), 1)
  assert.equal(ruleIndexAtLine(text, 1), -1)
})

test('insert examples: YAML keeps user comments, JSON re-serializes', () => {
  const base = 'rules:\n  # mine\n  - match: {domain: [a.com]} # keep me\n    outbound: direct\n\n  - match: {domain: [b.com]}\n    outbound: block\n'
  const ex = [rule({ match: { geosite: ['cn'] } })]
  // cursor inside rule 1 → after it
  const a = insertYamlText(base, ex, 4, { scope: 'device' })!
  assert.ok(a.text.includes('# keep me'))
  const parsed = parseRulesDoc(a.text, 'yaml', ctx())
  assert.deepEqual(parsed.problems, [])
  assert.deepEqual(parsed.rules!.map(r => Object.keys(r.match)[0]), ['domain', 'geosite', 'domain'])
  assert.match(a.text.split('\n')[a.startLine - 1]!, /^ {2}# 访问国内网站/)
  assert.match(a.text.split('\n')[a.endLine - 1]!, /outbound: direct/)
  // cursor above the first rule → first
  const top = insertYamlText(base, ex, 1, { scope: 'device' })!
  assert.equal(parseRulesDoc(top.text, 'yaml', ctx()).rules![0]!.match.geosite![0], 'cn')
  // cursor in the last rule → appended
  const end = insertYamlText(base, ex, 7, { scope: 'device' })!
  assert.equal(parseRulesDoc(end.text, 'yaml', ctx()).rules![2]!.match.geosite![0], 'cn')
  // zero-indent sequences keep their indent
  const z = insertYamlText('rules:\n- match: {domain: [a.com]}\n  outbound: direct\n', ex, 2, { scope: 'device' })!
  assert.deepEqual(parseRulesDoc(z.text, 'yaml', ctx()).problems, [])
  // no `rules:` line → value path
  // `rules: []` is rewritten to a block list in place (header comments survive)
  const e = insertYamlText('rules: []\n', ex, 1, { scope: 'device' })!
  assert.ok(e.text.startsWith('rules:\n'))
  assert.deepEqual(parseRulesDoc(e.text, 'yaml', ctx()).problems, [])
  const v = insertByValue('rules: []\n', 'yaml', ex, 1, { scope: 'device' })!
  assert.equal(parseRulesDoc(v.text, 'yaml', ctx()).rules!.length, 1)
  // JSON: after the rule at the cursor; unknown fields survive
  const json = '{\n  "rules": [\n    {"match": {"domain": ["a.com"]}, "outbound": "direct", "x": 1}\n  ]\n}'
  const j = insertByValue(json, 'json', ex, 3, { scope: 'device' })!
  const jr = JSON.parse(j.text).rules
  assert.equal(jr.length, 2)
  assert.equal(jr[0].x, 1)
  assert.deepEqual(jr[1].match, { geosite: ['cn'] })
  assert.ok(j.startLine > 3)
  // empty document → the full document; invalid → null
  assert.ok(insertByValue('', 'json', ex, 1, { scope: 'device' })!.text.startsWith('{'))
  assert.equal(insertByValue('{', 'json', ex, 1, { scope: 'device' }), null)
})
