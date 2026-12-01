import type { Rule } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { collectLists, countRuleChanges, duplicateRule, firstInvalid, globalSaveBody, moveItem, newRuleOutbound, rebuildLists, savedOrder, syncStages, toLists, withKeptIds } from '../src/utils/ruleItems.ts'

function rule(p: Partial<Rule>): Rule {
  return { id: 0, enabled: true, note: '', match: { domainSuffix: ['a.com'] }, outbound: 'direct', ...p }
}

test('lists split by stage for global only; collect joins pre first', () => {
  const saved = [rule({ id: 1, note: 'post' }), rule({ id: 2, note: 'pre', stage: 'pre' })]
  const g = toLists(saved, 'global')
  assert.deepEqual(g.pre.map(i => i.rule.note), ['pre'])
  assert.deepEqual(g.post.map(i => i.rule.note), ['post'])
  assert.deepEqual(collectLists(g, 'global').map(r => [r.id, r.note, r.stage]), [[2, 'pre', 'pre'], [1, 'post', undefined]])
  const d = toLists(saved, 'device')
  assert.equal(d.pre.length, 0)
  assert.deepEqual(collectLists(d, 'device').map(r => r.stage), [undefined, undefined])
  // items are copies
  g.post[0]!.rule.note = 'x'
  assert.equal(saved[0]!.note, 'post')
  assert.deepEqual(savedOrder(saved, 'global').map(r => r.id), [2, 1])
})

test('dragging between stages updates stage; rebuild keeps uids of unchanged rules', () => {
  const g = toLists([rule({ note: 'a' }), rule({ note: 'b', stage: 'pre' })], 'global')
  const moved = g.post.splice(0, 1)[0]!
  g.pre.push(moved)
  syncStages(g)
  assert.equal(moved.stage, 'pre')
  assert.equal(moved.rule.stage, 'pre')
  const uidB = g.pre[0]!.uid
  const next = rebuildLists([rule({ note: 'b', stage: 'pre' }), rule({ note: 'new' })], g, 'global')
  assert.equal(next.pre[0]!.uid, uidB)
  assert.notEqual(next.post[0]!.uid, moved.uid)
})

test('change counting: insert 1, edit 1, reorder +1, stage change counts', () => {
  const saved = [rule({ note: 'a' }), rule({ note: 'b' })]
  assert.equal(countRuleChanges(saved.map(r => ({ ...r, id: 9 })), saved), 0)
  assert.equal(countRuleChanges([rule({ note: 'x' }), ...saved], saved), 1)
  assert.equal(countRuleChanges([rule({ note: 'a2' }), saved[1]!], saved), 1)
  assert.equal(countRuleChanges([saved[1]!, saved[0]!], saved), 1)
  assert.equal(countRuleChanges([{ ...saved[0]!, stage: 'pre' }, saved[1]!], saved), 1)
  assert.equal(countRuleChanges([], saved), 2)
})

test('ids: kept for unchanged global rules after code edits; filled before save', () => {
  const saved = [rule({ id: 4, note: 'a', stage: 'pre' }), rule({ id: 5, note: 'b' })]
  const parsed = [rule({ note: 'a', stage: 'pre' }), rule({ note: 'b' }), rule({ note: 'c' })]
  const kept = withKeptIds(parsed, saved, 'global')
  assert.deepEqual(kept.map(r => [r.id, r.stage]), [[4, 'pre'], [5, undefined], [0, undefined]])
  // device / node rules keep their ids too (flashRule finds a rule by id while dirty)
  const dev = [rule({ id: 7, note: 'a' }), rule({ id: 8, note: 'b' })]
  assert.deepEqual(withKeptIds([rule({ note: 'b' }), rule({ note: 'new' }), rule({ note: 'a' })], dev, 'device').map(r => r.id), [8, 0, 7])
  assert.deepEqual(globalSaveBody([rule({ note: 'b' })], saved).map(r => r.id), [5])
})

test('small helpers', () => {
  assert.deepEqual(moveItem([1, 2, 3], 0, 2), [2, 3, 1])
  assert.deepEqual(moveItem([1, 2, 3], 0, 5), [1, 2, 3])
  const d = duplicateRule(rule({ id: 3, backups: ['node:1'] }))
  assert.equal(d.id, 0)
  assert.deepEqual(d.backups, ['node:1'])
  assert.equal(newRuleOutbound('device', 'node:4'), 'node:4')
  assert.equal(newRuleOutbound('device', 'direct'), 'direct')
  assert.equal(newRuleOutbound('node', 'node:2'), 'node:2')
  assert.equal(newRuleOutbound('global', 'node:2'), 'direct')
  const l = toLists([rule({}), rule({})], 'device')
  assert.equal(firstInvalid(l), null)
  l.post[1]!.problems = ['x']
  assert.equal(firstInvalid(l)!.index, 1)
})
