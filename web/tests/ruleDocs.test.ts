import assert from 'node:assert/strict'
import { test } from 'node:test'
import { RULE_KEYS } from '../src/utils/layers.ts'
import { docHeader, FIELD_DOCS, fieldDoc, fieldExample, fieldMarkdown, LIMITS_DOC, yamlInline } from '../src/utils/ruleDocs.ts'
import { exampleById } from '../src/utils/ruleExamples.ts'
import { COND_META, COND_TYPES } from '../src/utils/ruleTree.ts'

test('every condition, invert, logical and rule field has a doc', () => {
  for (const k of [...COND_TYPES, 'invert', 'logical', 'logical.mode', 'logical.rules', 'rules', ...RULE_KEYS]) {
    const d = fieldDoc(k)
    assert.ok(d, k)
    assert.ok(d.title && d.summary && d.detail && d.example && d.type, k)
  }
  assert.equal(new Set(FIELD_DOCS.map(d => d.key)).size, FIELD_DOCS.length)
  assert.equal(fieldDoc('mode'), fieldDoc('logical.mode'))
  assert.equal(fieldDoc('nope'), undefined)
})

test('condition docs come from COND_META (no drift)', () => {
  for (const t of COND_TYPES) {
    const d = fieldDoc(t)!
    const meta = COND_META[t]
    assert.equal(d.title, meta.label)
    assert.equal(d.group, meta.box)
    assert.ok(d.detail.includes(meta.help), t)
    if (meta.options)
      assert.deepEqual(d.values!.map(v => String(v.value)), meta.options.map(o => o.value), t)
    assert.ok(d.example.startsWith(`${t}: `), t)
    assert.ok(exampleById(d.exampleId!), `${t} → ${d.exampleId}`)
  }
  assert.equal(fieldDoc('stage')!.scopes?.join(), 'global')
  assert.deepEqual(fieldDoc('outbound')!.values!.map(v => v.value).slice(0, 3), ['direct', 'block', 'drop'])
})

test('markdown in both languages; inline YAML quoting', () => {
  const y = fieldMarkdown(fieldDoc('domainSuffix')!, 'yaml')
  assert.match(y, /\*\*domainSuffix\*\*/)
  assert.ok(y.includes('```yaml\ndomainSuffix: [openai.com, anthropic.com]\n```'))
  const j = fieldMarkdown(fieldDoc('portRange')!, 'json')
  assert.ok(j.includes('```json\n"portRange": ["8000:9000"]\n```'))
  assert.equal(fieldExample(fieldDoc('logical.mode')!, 'json'), '"mode": "or"')
  assert.equal(yamlInline(['^stun\\..+', '8000:9000', 'true', 'it\'s']), '[\'^stun\\..+\', "8000:9000", \'true\', \'it\'\'s\']')
  assert.equal(yamlInline({ a: [1, true] }), '{a: [1, true]}')
})

test('header and limits', () => {
  const h = docHeader('device', 'my-laptop', '香港01')
  assert.equal(h[0], 'Switchyard 分流规则 · 设备「my-laptop」')
  assert.match(h[1]!, /默认出口：香港01$/)
  assert.match(docHeader('global', undefined, '')[1]!, /stage: pre/)
  assert.match(docHeader('node', 'HK', '')[0]!, /节点「HK」/)
  assert.ok(LIMITS_DOC.length >= 6)
})
