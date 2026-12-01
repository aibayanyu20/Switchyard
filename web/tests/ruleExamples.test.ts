import type { RuleMatch } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { validateRulesValue } from '../src/utils/layers.ts'
import { plainRule } from '../src/utils/ruleDoc.ts'
import { EXAMPLE_GROUPS, exampleById, exampleMatches, exampleRules, examplesFor, RULE_EXAMPLES } from '../src/utils/ruleExamples.ts'
import { COND_TYPES } from '../src/utils/ruleTree.ts'

function keysOf(m: RuleMatch): string[] {
  return [...Object.keys(m), ...(m.logical ? m.logical.rules.flatMap(keysOf) : [])]
}

test('every example is valid with substituted refs and a known rule set', () => {
  for (const ex of RULE_EXAMPLES) {
    for (const scope of ex.scopes ?? ['device', 'node', 'global'] as const) {
      const rules = exampleRules(ex, { nodeIds: [11, 12], relayIds: [21], scope })
      const r = validateRulesValue({ rules: rules.map(x => plainRule(x, scope)) }, { scope, nodeIds: new Set([11, 12]), relayIds: new Set([21]), ruleSets: ['my-sites'], gateway: true })
      assert.deepEqual(r.problems, [], `${ex.id} (${scope})`)
      assert.equal(r.rules!.length, ex.rules.length)
      assert.ok(ex.title && ex.explain, ex.id)
      assert.ok(EXAMPLE_GROUPS.includes(ex.group), ex.id)
    }
  }
})

test('ids are unique; every condition, invert, logical, outbound kind and backups has an example', () => {
  assert.equal(new Set(RULE_EXAMPLES.map(e => e.id)).size, RULE_EXAMPLES.length)
  const used = new Set(RULE_EXAMPLES.flatMap(e => e.rules.flatMap(r => keysOf(r.match))))
  for (const k of [...COND_TYPES, 'invert', 'logical'])
    assert.ok(used.has(k), k)
  const modes = new Set(RULE_EXAMPLES.flatMap(e => e.rules.map(r => r.match.logical?.mode)).filter(Boolean))
  assert.deepEqual([...modes].sort(), ['and', 'or'])
  const outs = RULE_EXAMPLES.flatMap(e => e.rules.map(r => r.outbound.replace(/:\d+$/, '')))
  for (const k of ['direct', 'block', 'drop', 'node', 'relay'])
    assert.ok(outs.includes(k), k)
  assert.ok(RULE_EXAMPLES.some(e => e.rules.some(r => r.backups?.length)))
  assert.ok(RULE_EXAMPLES.some(e => e.rules.some(r => r.enabled === false)))
  assert.ok(RULE_EXAMPLES.some(e => e.rules.some(r => r.stage === 'pre')))
  // nested logical (depth 2+ with invert inside)
  assert.ok(exampleById('logical-nested')!.rules[0]!.match.logical!.rules.every(c => c.invert))
})

test('ref substitution and scope filtering', () => {
  const ex = exampleById('backups')!
  assert.deepEqual(exampleRules(ex, { nodeIds: [5, 9], relayIds: [3] })[0]!.backups, ['node:9', 'relay:3'])
  // one node: node:2 falls back to the first and is deduped from the backups
  const one = exampleRules(ex, { nodeIds: [5], relayIds: [] })[0]!
  assert.equal(one.outbound, 'node:5')
  assert.deepEqual(one.backups, ['relay:1'])
  // nothing to substitute: placeholders stay
  assert.equal(exampleRules(exampleById('domain-suffix')!, { nodeIds: [], relayIds: [] })[0]!.outbound, 'node:1')
  // examples are copies
  const a = exampleRules(ex, { nodeIds: [5, 9], relayIds: [3] })
  a[0]!.match.domainSuffix!.push('x')
  assert.deepEqual(ex.rules[0]!.match.domainSuffix, ['netflix.com'])
  // stage-pre only for global; stage dropped elsewhere
  assert.ok(examplesFor('global').some(e => e.id === 'stage-pre'))
  assert.ok(!examplesFor('device').some(e => e.id === 'stage-pre'))
  assert.equal(exampleRules(exampleById('stage-pre')!, { nodeIds: [], relayIds: [], scope: 'device' })[0]!.stage, undefined)
  assert.equal(exampleRules(exampleById('stage-pre')!, { nodeIds: [], relayIds: [], scope: 'global' })[0]!.stage, 'pre')
  // search
  assert.ok(exampleMatches(exampleById('port-range')!, 'portRange'))
  assert.ok(exampleMatches(exampleById('backups')!, '备用'))
  assert.ok(!exampleMatches(exampleById('backups')!, 'geoip'))
})
