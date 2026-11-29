import assert from 'node:assert/strict'
import { test } from 'node:test'
import { buildOutboundSchema, buildRulesSchema } from '../src/utils/jsonSchemas.ts'
import { MATCHER_CATEGORIES } from '../src/utils/rules.ts'

type S = Record<string, any>

function ruleOf(schema: S): S {
  return schema.oneOf[0].items
}

test('match keys mirror MATCHER_CATEGORIES + network (drift guard)', () => {
  const match = ruleOf(buildRulesSchema([])).properties.match
  assert.deepEqual(new Set(Object.keys(match.properties)), new Set([...MATCHER_CATEGORIES.map(c => c.key), 'network']))
  assert.equal(match.additionalProperties, false)
  assert.equal(match.minProperties, 1)
  assert.match(match.properties.domainSuffix.description, /^域名后缀，例如 openai\.com/)
})

test('rule root accepts array, {rules} and null; required keys', () => {
  const s = buildRulesSchema([]) as S
  assert.deepEqual(s.oneOf.map((o: S) => o.type), ['array', 'object', 'null'])
  assert.deepEqual(s.oneOf[1].required, ['rules'])
  const rule = ruleOf(s)
  assert.deepEqual(rule.required, ['match', 'outbound'])
  // unknown per-rule keys are ignored by parseRulesJson, so not flagged
  assert.equal(rule.additionalProperties, true)
  assert.ok('id' in rule.properties)
})

test('outbound offers node:<id> with the node name', () => {
  const rule = ruleOf(buildRulesSchema([{ id: 3, name: '香港 01' }, { id: 7, name: 'JP' }]))
  const any: S[] = rule.properties.outbound.anyOf
  assert.deepEqual(any.filter(a => 'const' in a).map(a => a.const), ['direct', 'block', 'node:3', 'node:7'])
  assert.equal(any.find(a => a.const === 'node:3')?.description, '节点：香港 01')
  const fallback = any.find(a => a.pattern)!
  assert.ok(new RegExp(fallback.pattern).test('node:12'))
  assert.ok(!new RegExp(fallback.pattern).test('node:x'))
})

test('outbound schema: type required, server/port required except wireguard', () => {
  const s = buildOutboundSchema() as S
  assert.deepEqual(s.required, ['type'])
  assert.equal(s.additionalProperties, true)
  const cond = s.allOf[0]
  assert.ok(cond.if.properties.type.enum.includes('vless'))
  assert.ok(!cond.if.properties.type.enum.includes('wireguard'))
  assert.ok(!cond.if.properties.type.enum.includes('hysteria2'))
  assert.deepEqual(cond.then.required, ['server', 'server_port'])
  // hysteria / hysteria2: server plus server_port or server_ports (port hopping)
  const hop = s.allOf[1]
  assert.deepEqual(hop.if.properties.type.enum, ['hysteria', 'hysteria2'])
  assert.deepEqual(hop.then.required, ['server'])
  assert.deepEqual(hop.then.anyOf, [{ required: ['server_port'] }, { required: ['server_ports'] }])
  assert.deepEqual(s.properties.tag.not, {})
})

test('RuleJsonEditor example satisfies the schema basics', () => {
  // keep in sync with the `example` text in components/device/RuleJsonEditor.vue
  const example = [
    { note: 'Netflix 直连', match: { geosite: ['netflix'] }, outbound: 'direct' },
    { match: { domainSuffix: ['openai.com'], port: [443] }, outbound: 'node:1', enabled: false },
  ]
  const rule = ruleOf(buildRulesSchema([{ id: 1, name: 'n' }]))
  const pattern = new RegExp(rule.properties.outbound.anyOf.find((a: S) => a.pattern).pattern)
  for (const r of example) {
    for (const k of rule.required)
      assert.ok(k in r, k)
    for (const k of Object.keys(r))
      assert.ok(k in rule.properties, k)
    assert.ok(pattern.test(r.outbound))
    for (const k of Object.keys(r.match))
      assert.ok(k in rule.properties.match.properties, k)
  }
})
