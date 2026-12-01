// v0.16 rules page review: regression tests for the code-mode parser, the workbench and the
// device page wiring found in review.
import type { DocContext } from '../src/utils/ruleDoc.ts'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { buildRulesSchema } from '../src/utils/jsonSchemas.ts'
import { parseRulesDoc } from '../src/utils/ruleDoc.ts'
import { fieldDoc } from '../src/utils/ruleDocs.ts'
import { MSG_RULE_SET_MIXED, treeToMatch, matchToTree } from '../src/utils/ruleTree.ts'

type S = Record<string, any>
const src = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), 'utf8')
const ctx = (extra: Partial<DocContext> = {}): DocContext => ({ scope: 'device', ruleSetNames: ['my-sites', 'ads'], gateway: true, ...extra })
const errors = (text: string, lang: 'yaml' | 'json' = 'yaml', c: DocContext = ctx()) =>
  parseRulesDoc(text, lang, c).problems.filter(p => p.severity === 'error')

test('ruleSet cannot sit next to port / source conditions (same as the server)', () => {
  for (const extra of ['port: [443]', 'portRange: ["8000:9000"]', 'sourceIpCidr: [192.168.1.0/24]', 'sourcePort: [53]', 'sourcePortRange: ["1000:2000"]', 'sourceIpIsPrivate: true']) {
    const errs = errors(`rules:\n  - match: { ruleSet: [my-sites], ${extra} }\n    outbound: direct\n`)
    assert.ok(errs.some(e => e.message.includes(MSG_RULE_SET_MIXED)), extra)
  }
  // inside a logical child too
  const nested = errors('rules:\n  - match:\n      logical:\n        mode: and\n        rules:\n          - { ruleSet: [my-sites], sourceIpIsPrivate: true }\n          - { network: tcp }\n    outbound: direct\n')
  assert.ok(nested.some(e => e.message.includes(MSG_RULE_SET_MIXED)))
  // a separate logical child is the supported way
  assert.deepEqual(errors('rules:\n  - match:\n      logical:\n        mode: and\n        rules:\n          - { ruleSet: [my-sites] }\n          - { port: [443] }\n    outbound: direct\n'), [])
  // network / protocol stay allowed next to a rule set
  assert.equal(treeToMatch(matchToTree({ ruleSet: ['ads'], network: 'tcp' })).problems.length, 0)
  // and the 字段说明 / hover text says so
  assert.match(fieldDoc('ruleSet')!.detail, /端口或来源条件/)
})

test('an invalid value gives one error on its own line (no extra 「至少填写一个匹配条件」)', () => {
  const text = 'rules:\n  - note: x\n    outbound: direct\n    match:\n      port: [70000]\n'
  const errs = errors(text)
  assert.equal(errs.length, 1, JSON.stringify(errs))
  assert.equal(errs[0]!.line, 5)
  assert.match(errs[0]!.message, /70000/)
  for (const bad of ['domainRegex: [\'(?=x)\']', 'geosite: [\'Bad Name!\']']) {
    const e = errors(`rules:\n  - match:\n      ${bad}\n    outbound: direct\n`)
    assert.equal(e.length, 1, `${bad}: ${JSON.stringify(e)}`)
    assert.doesNotMatch(e[0]!.message, /至少填写一个匹配条件/)
  }
  // a really empty match still says so
  assert.match(errors('rules:\n  - match: {}\n    outbound: direct\n')[0]!.message, /至少/)
})

test('an unknown rule set is reported once, without 「至少填写一个匹配条件」', () => {
  const errs = errors('rules:\n  - match: { ruleSet: [nope] }\n    outbound: direct\n', 'yaml', ctx({ ruleSetNames: ['ads'] }))
  assert.deepEqual(errs.map(e => e.message), ['规则集「nope」不存在'])
})

test('JSON syntax errors without a position (Safari) are located through the yaml parser', () => {
  const lines = ['{', '  "rules": [', '    {', '      "match": { "domain": ["a.com"] },', '      "outbound": "direct"', '      "note": "x"', '    }', '  ]', '}']
  const text = lines.join('\n')
  const orig = JSON.parse
  JSON.parse = ((s: string) => {
    if (s === text)
      throw new SyntaxError('JSON Parse error: Expected \'}\'')
    return orig(s)
  }) as typeof JSON.parse
  try {
    const errs = errors(text, 'json')
    assert.equal(errs.length, 1)
    assert.ok(errs[0]!.line >= 5 && errs[0]!.line <= 6, `line ${errs[0]!.line}`)
    assert.match(errs[0]!.message, /少了逗号/)
  }
  finally {
    JSON.parse = orig
  }
  // trailing comma (valid YAML flow, so found directly)
  const trailing = '{\n  "rules": [\n    { "match": { "domain": ["a.com"] }, "outbound": "direct" },\n  ]\n}'
  JSON.parse = ((s: string) => {
    if (s === trailing)
      throw new SyntaxError('JSON Parse error: Unexpected comma at the end of array')
    return orig(s)
  }) as typeof JSON.parse
  try {
    assert.equal(errors(trailing, 'json')[0]!.line, 3)
  }
  finally {
    JSON.parse = orig
  }
})

test('JSON schema is never stricter than the parser: id any, enabled / note may be null', () => {
  const doc = '{"rules":[{"id":"x","match":{"domain":["a.com"]},"outbound":"direct","enabled":null,"note":null}]}'
  assert.deepEqual(errors(doc, 'json'), [])
  const rule: S = (buildRulesSchema([]) as S).oneOf[0].items
  assert.equal(rule.properties.id.type, undefined)
  assert.deepEqual(rule.properties.enabled.type, ['boolean', 'null'])
  assert.deepEqual(rule.properties.note.type, ['string', 'null'])
})

test('workbench: 撤销修改 dismisses the failed save\'s server problems; empty draft does not block 代码', () => {
  const wb = src('components/rules/RulesWorkbench.vue')
  assert.match(wb, /function undo\(\) \{[\s\S]*?dismissedServerProblems\.value = props\.serverProblems[\s\S]*?resetFromProps\(\)/)
  // every reader goes through the dismiss-aware list
  assert.doesNotMatch(wb, /for \(const msg of props\.serverProblems/)
  assert.match(wb, /watch\(activeServerProblems, applyServerProblems/)
  // collapse (discards an empty 新建规则) runs before the 「还没填完」 check
  const branch = /if \(v === 'code'\) \{([\s\S]*?)await regenerateText\(\)/.exec(wb)![1]!
  assert.ok(branch.indexOf('collapse(expandedUid.value)') < branch.indexOf('blockedByItem('), branch)
})

test('device page: exit changes do not prompt about hidden rule edits; rule rewrites really discard them', () => {
  const dd = src('views/DeviceDetailView.vue')
  assert.doesNotMatch(dd, /confirmDiscard/)
  assert.match(dd, /async function confirmRulesOverwrite[\s\S]*?rulesSnapshot\(next\) === rulesSnapshot\(saved\)[\s\S]*?rulesEditor\.value\?\.undo\(\)/)
  assert.match(dd, /confirmRulesOverwrite\(next\.rules, d\.rules \?\? \[\]\)/)
  assert.match(dd, /「分流规则」里有未保存的修改/)
})

test('完整生效顺序: device rows link to the 分流规则 tab', () => {
  const er = src('components/device/EffectiveRules.vue')
  assert.doesNotMatch(er, /在上方「分流规则」里编辑/)
  assert.match(er, /emit\('editDeviceRule', r\.index\)/)
  assert.match(src('views/DeviceDetailView.vue'), /@edit-device-rule="editDeviceRule"/)
})

test('global rules: the code-mode id notice is shown once (by RuleCodePane)', () => {
  assert.doesNotMatch(src('views/GlobalRulesView.vue'), /这条不用」的设置对它不再生效/)
  assert.match(src('components/rules/RuleCodePane.vue'), /这条不用」的设置对它不再生效/)
})

test('insertYamlText into an empty `rules: []` keeps the header comments', async () => {
  const { insertYamlText } = await import('../src/utils/ruleDoc.ts')
  const text = '# header 1\n# header 2\n\nrules: []\n'
  const r = insertYamlText(text, [{ match: { domainSuffix: ['a.com'] }, outbound: 'direct', enabled: true } as never], 4, {} as never)
  assert.ok(r)
  assert.ok(r.text.startsWith('# header 1\n# header 2\n\nrules:\n'), r.text)
  assert.match(r.text, /domainSuffix: \[a\.com\]/)
  assert.ok(!r.text.includes('[]'), r.text)
})
