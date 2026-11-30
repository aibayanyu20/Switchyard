import type { Rule } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { joinStages, keepRuleIds, splitStages } from '../src/utils/ruleStages.ts'

const r = (id: number, suffix: string, outbound: Rule['outbound'] = 'direct', stage?: 'pre'): Rule =>
  ({ id, enabled: true, match: { domainSuffix: [suffix] }, outbound, note: '', ...(stage ? { stage } : {}) })

test('split and join global stages', () => {
  const list = [r(1, 'a.com', 'block', 'pre'), r(2, 'b.com'), r(3, 'c.com', 'direct', 'pre')]
  const { pre, post } = splitStages(list)
  assert.deepEqual(pre.map(x => x.id), [1, 3])
  assert.deepEqual(post.map(x => x.id), [2])
  // a rule moved from 前置 to 后置 loses its stage; one moved the other way gains it
  const joined = joinStages([r(2, 'b.com')], [r(1, 'a.com', 'block', 'pre'), r(0, 'new.com')])
  assert.deepEqual(joined.map(x => [x.id, x.stage]), [[2, 'pre'], [1, undefined], [0, undefined]])
  assert.ok(!('stage' in joined[1]!))
})

test('keep ids through JSON edits', () => {
  const pool = [r(5, 'a.com'), r(6, 'b.com'), r(7, 'a.com')]
  // reordered, one changed outbound, one new, one duplicate of a.com
  const next = [r(0, 'b.com', 'block'), r(0, 'a.com'), r(0, 'x.com'), r(0, 'a.com')]
  assert.deepEqual(keepRuleIds(next, pool).map(x => x.id), [6, 5, 0, 7])
  // input not mutated, no id handed out twice
  assert.equal(next[0]!.id, 0)
  assert.deepEqual(keepRuleIds([r(0, 'a.com'), r(0, 'a.com'), r(0, 'a.com')], pool).map(x => x.id), [5, 7, 0])
})

test('fillMissingIds: ids lost in JSON mode come back, never twice', async () => {
  const { fillMissingIds } = await import('../src/utils/ruleStages.ts')
  const r = (id: number, d: string, stage?: 'pre') => ({ id, enabled: true, match: { domain: [d] }, outbound: 'direct' as const, note: '', ...(stage ? { stage } : {}) })
  const saved = [r(1, 'a.com', 'pre'), r(2, 'b.com'), r(3, 'c.com')]
  // b moved to 前置 and edited there as JSON: id 0; c kept; a new rule
  const next = [r(1, 'a.com', 'pre'), r(0, 'b.com', 'pre'), r(3, 'c.com'), r(0, 'new.com')]
  const got = fillMissingIds(next, saved)
  assert.deepEqual(got.map(x => x.id), [1, 2, 3, 0])
  assert.equal(got[1]!.stage, 'pre')
})
