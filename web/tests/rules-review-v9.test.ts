import type { RuleMatch } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { COND_META, MAX_CHILDREN, matchToTree, newGroup, newRow, tagSeparatorsOf, tagValuesOf, treeToInlineRules } from '../src/utils/ruleTree.ts'

// #7 domainRegex values must never be re-split on , or space
test('domainRegex tags: stored regex with {1,3} survives adding a tag', () => {
  const meta = COND_META.domainRegex
  const re = '^ad[0-9]{1,3}\\.example\\.com$'
  assert.deepEqual(tagValuesOf(meta, [re, '(?i)a b']), [re, '(?i)a b'])
  // pasted multi-line list still splits
  assert.deepEqual(tagValuesOf(meta, ['^a\\.\n^b\\.']), ['^a\\.', '^b\\.'])
  assert.deepEqual(tagSeparatorsOf(meta), ['\n'])
  assert.ok(!tagSeparatorsOf(meta).includes(','))
})

test('domain tags still split on commas and spaces', () => {
  assert.deepEqual(tagValuesOf(COND_META.domainSuffix, ['a.com, b.com c.com', 'a.com']), ['a.com', 'b.com', 'c.com'])
  assert.ok(tagSeparatorsOf(COND_META.domainSuffix).includes(','))
})

// #8 inline rule sets validated per rule, like the backend
test('inline set with 17+ rules round-trips', () => {
  const rules: RuleMatch[] = Array.from({ length: 40 }, (_, i) => ({ domainSuffix: [`s${i}.com`] }))
  const r = treeToInlineRules(matchToTree({ logical: { mode: 'or', rules } }))
  assert.deepEqual(r.problems, [])
  assert.deepEqual(r.rules, rules)
})

test('inline set where one rule nests 3 levels is still editable', () => {
  const deep: RuleMatch = { logical: { mode: 'and', rules: [
    { domain: ['b.com'] },
    { logical: { mode: 'or', rules: [
      { domain: ['c.com'] },
      { logical: { mode: 'and', rules: [{ domain: ['d.com'] }, { domainKeyword: ['e'] }] } },
    ] } },
  ] } }
  const rules: RuleMatch[] = [{ domain: ['a.com'] }, deep]
  const r = treeToInlineRules(matchToTree({ logical: { mode: 'or', rules } }))
  assert.deepEqual(r.problems, [])
  assert.deepEqual(r.rules, rules)
})

test('inline set: 64-leaf limit applies per rule, not to the whole set', () => {
  // 10 rules x 7 leaves = 70 leaves in total, each rule well under 64
  const rules: RuleMatch[] = Array.from({ length: 10 }, (_, i) => ({
    logical: { mode: 'or', rules: Array.from({ length: 7 }, (_, j) => ({ domain: [`d${i}-${j}.com`] })) },
  }))
  const r = treeToInlineRules(matchToTree({ logical: { mode: 'or', rules } }))
  assert.deepEqual(r.problems, [])
  assert.equal(r.rules.length, 10)
})

test('inline set: single rule and >256 rules', () => {
  const one = treeToInlineRules(newGroup([newRow('domainSuffix', ['a.com'])]))
  assert.deepEqual(one, { rules: [{ domainSuffix: ['a.com'] }], problems: [] })
  const many: RuleMatch[] = Array.from({ length: 257 }, (_, i) => ({ domain: [`h${i}.com`] }))
  const r = treeToInlineRules(matchToTree({ logical: { mode: 'or', rules: many } }))
  assert.deepEqual(r.rules, [])
  assert.ok(r.problems.some(p => p.includes('256')))
})

test('inline set: an empty group is reported with its number', () => {
  const t = matchToTree({ logical: { mode: 'or', rules: [{ domain: ['a.com'] }, { domain: ['b.com'] }] } })
  t.groups.push(newGroup())
  const r = treeToInlineRules(t)
  assert.deepEqual(r.rules, [])
  assert.ok(r.problems.some(p => p.startsWith('第 3 组：')), r.problems.join('|'))
})

test('rule-set builder allows more than MAX_CHILDREN top-level groups', () => {
  const modal = readFileSync(new URL('../src/components/rules/RuleSetEditModal.vue', import.meta.url), 'utf8')
  const builder = readFileSync(new URL('../src/components/rules/RuleBuilder.vue', import.meta.url), 'utf8')
  const editor = readFileSync(new URL('../src/components/rules/CondGroupEditor.vue', import.meta.url), 'utf8')
  assert.match(modal, /:max-groups="MAX_INLINE_RULES"/)
  assert.match(builder, /:max-children="maxGroups"/)
  assert.match(editor, /groups\.length < props\.maxChildren/)
  assert.equal(MAX_CHILDREN, 16)
})

// #9 chain wizard: the deploy step follows the relay actually chained through
test('AddServerWizard: stale newRelay is not reused or deployed', () => {
  const src = readFileSync(new URL('../src/components/servers/AddServerWizard.vue', import.meta.url), 'utf8')
  // reuse only for the same host / port
  assert.match(src, /r\.host === relayForm\.value\.host\.trim\(\) && r\.sshPort === relayForm\.value\.sshPort/)
  assert.doesNotMatch(src, /if \(!newRelay\.value\) \{/)
  // relayReady / liveRelay keyed on the relay used by this attempt
  assert.match(src, /via === newRelay\.value\.id/)
  assert.doesNotMatch(src, /relayReady\.value = !newRelay\.value/)
  assert.match(src, /const liveRelay = computed\(\(\) => \(chainRelay\.value/)
  assert.match(src, /chainRelay\.value = null/)
})
