import assert from 'node:assert/strict'
import { test } from 'node:test'
import { buildOutboundSchema, buildRulesSchema } from '../src/utils/jsonSchemas.ts'
import { parseRulesJson } from '../src/utils/layers.ts'
import { rulesToJsonDoc } from '../src/utils/ruleDoc.ts'
import { fieldDoc, fieldMarkdown } from '../src/utils/ruleDocs.ts'
import { exampleRules, RULE_EXAMPLES } from '../src/utils/ruleExamples.ts'
import { COND_TYPES } from '../src/utils/ruleTree.ts'

type S = Record<string, any>

function ruleOf(schema: S): S {
  return schema.oneOf.find((o: S) => o.type === 'array').items
}

function matchOf(schema: S): S {
  assert.equal(ruleOf(schema).properties.match.$ref, '#/definitions/match')
  assert.equal(ruleOf(schema), schema.oneOf[1].properties.rules.items)
  return schema.definitions.match
}

test('match keys mirror COND_META + invert + logical (drift guard)', () => {
  const match = matchOf(buildRulesSchema([]))
  assert.deepEqual(new Set(Object.keys(match.properties)), new Set([...COND_TYPES, 'invert', 'logical']))
  assert.equal(match.additionalProperties, false)
  assert.equal(match.minProperties, 1)
  assert.match(match.properties.domainSuffix.description, /^网站及其子域名。例：openai\.com/)
  // recursive: logical.rules items are matches again
  assert.equal(match.properties.logical.properties.rules.items.$ref, '#/definitions/match')
  assert.deepEqual(match.properties.logical.properties.mode.enum, ['and', 'or'])
})

test('match schema is never stricter than parseRulesJson', () => {
  const match = matchOf(buildRulesSchema([]))
  // values the parser accepts must be allowed by the schema shape
  const accepted = { domainSuffix: ['a.com'], port: ['443', 80], network: '', ipVersion: 6, ipIsPrivate: true, protocol: ['bittorrent'], sourcePortRange: ['1:2'], invert: false }
  assert.deepEqual(parseRulesJson(JSON.stringify([{ match: accepted, outbound: 'drop' }])).problems, [])
  for (const [k, v] of Object.entries(accepted)) {
    const p = match.properties[k]
    if (Array.isArray(v)) {
      assert.ok(p.type.includes('array'), k)
    }
    else if (typeof v === 'boolean') {
      assert.ok(p.type.includes('boolean'), k)
    }
    else {
      assert.ok(p.enum.includes(v), `${k}=${v}`)
    }
  }
  assert.ok(match.properties.network.enum.includes(null))
  assert.ok(match.properties.network.enum.includes('icmp'))
})

test('rule root accepts array, {rules} and null; required keys', () => {
  const s = buildRulesSchema([]) as S
  assert.deepEqual(s.oneOf.map((o: S) => o.type), ['array', 'object', 'null'])
  assert.deepEqual(s.oneOf[1].required, ['rules'])
  // v0.16: the { rules } document form (code mode) offers a default snippet
  assert.ok(s.oneOf[1].defaultSnippets.length)
  const rule = ruleOf(s)
  assert.deepEqual(rule.required, ['match', 'outbound'])
  // unknown per-rule keys are ignored by parseRulesJson, so not flagged
  assert.equal(rule.additionalProperties, true)
  assert.ok('id' in rule.properties)
})

test('outbound offers node:<id> with the node name', () => {
  const rule = ruleOf(buildRulesSchema([{ id: 3, name: '香港 01' }, { id: 7, name: 'JP' }]))
  const any: S[] = rule.properties.outbound.anyOf
  assert.deepEqual(any.filter(a => 'const' in a).map(a => a.const), ['direct', 'block', 'drop', 'node:3', 'node:7'])
  assert.equal(any.find(a => a.const === 'node:3')?.description, '节点：香港 01')
  const fallback = any.find(a => a.pattern)!
  assert.ok(new RegExp(fallback.pattern).test('node:12'))
  assert.ok(!new RegExp(fallback.pattern).test('node:x'))
  assert.ok(new RegExp(fallback.pattern).test('drop'))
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

test('every code-mode example (as written by rulesToJsonDoc) satisfies the schema basics', () => {
  const schema = buildRulesSchema([{ id: 1, name: 'n' }, { id: 2, name: 'm' }], [{ id: 1, name: 'r' }], { scope: 'global' })
  const rule = ruleOf(schema)
  const match = matchOf(schema)
  const pattern = new RegExp(rule.properties.outbound.anyOf.find((a: S) => a.pattern).pattern)
  for (const ex of RULE_EXAMPLES) {
    const doc = JSON.parse(rulesToJsonDoc(exampleRules(ex, { nodeIds: [1, 2], relayIds: [1] }), 'global'))
    assert.deepEqual(Object.keys(doc), ['rules'], ex.id)
    for (const r of doc.rules) {
      for (const k of rule.required)
        assert.ok(k in r, `${ex.id}: ${k}`)
      for (const k of Object.keys(r))
        assert.ok(k in rule.properties, `${ex.id}: ${k}`)
      assert.ok(pattern.test(r.outbound), ex.id)
      const keys = (m: S): string[] => [...Object.keys(m), ...(m.logical ? m.logical.rules.flatMap(keys) : [])]
      for (const k of keys(r.match))
        assert.ok(k === 'mode' || k === 'rules' || k in match.properties, `${ex.id}: ${k}`)
    }
  }
})

test('v0.16 schema hover text comes from the shared field docs', () => {
  const schema = buildRulesSchema([], [], { scope: 'global' })
  const rule = ruleOf(schema)
  const match = matchOf(schema)
  assert.equal(rule.properties.outbound.markdownDescription, fieldMarkdown(fieldDoc('outbound')!, 'json'))
  assert.equal(rule.properties.backups.markdownDescription, fieldMarkdown(fieldDoc('backups')!, 'json'))
  assert.equal(match.properties.domainSuffix.markdownDescription, fieldMarkdown(fieldDoc('domainSuffix')!, 'json'))
  assert.equal(match.properties.logical.properties.mode.markdownDescription, fieldMarkdown(fieldDoc('logical.mode')!, 'json'))
  for (const t of COND_TYPES)
    assert.ok(match.properties[t].markdownDescription, t)
  // stage only for global rules
  assert.deepEqual(rule.properties.stage.enum, ['pre', '', 'post', null])
  assert.equal(ruleOf(buildRulesSchema([])).properties.stage, undefined)
  assert.equal(ruleOf(buildRulesSchema([], [], { scope: 'device' })).properties.stage, undefined)
})
