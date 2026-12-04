// Editors whose save replaces a whole list must not start from, or silently overwrite, a list that
// changed elsewhere (待处理请求, another tab); and 「去编辑」 links find the 规则方案 rule.
import type { Rule, RuleProfile } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { profileMoved, ruleQueryIndex } from '../src/utils/ruleExit.ts'
import { sameSavedRules } from '../src/utils/ruleItems.ts'

const src = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), 'utf8')
const part = (f: string, from: string, to: string) => {
  const s = src(f)
  const a = s.indexOf(from)
  assert.ok(a >= 0, `${f}: ${from}`)
  return s.slice(a, s.indexOf(to, a) + to.length)
}
const rule = (id: number, site: string, more: Partial<Rule> = {}): Rule => ({ id, enabled: true, note: '', match: { domainSuffix: [site] }, outbound: 'direct', ...more })

test('sameSavedRules: content, order and stage count, ids do not', () => {
  const a = [rule(1, 'a.com'), rule(2, 'b.com')]
  assert.equal(sameSavedRules(a, [rule(7, 'a.com'), rule(8, 'b.com')], 'device'), true)
  assert.equal(sameSavedRules(a, [...a, rule(3, 'c.com')], 'device'), false)
  assert.equal(sameSavedRules(a, [a[1]!, a[0]!], 'device'), false)
  assert.equal(sameSavedRules(a, [a[0]!, rule(2, 'b.com', { outbound: 'block' })], 'device'), false)
  assert.equal(sameSavedRules(a, [a[0]!, rule(2, 'b.com', { stage: 'pre' })], 'global'), false)
})

test('profileMoved: a newer save, or a skipped global rule replaced by its successor', () => {
  const p = { updatedAt: '2026-01-01T00:00:00Z', excludeGlobal: [2, 1] }
  assert.equal(profileMoved(p, { ...p, excludeGlobal: [1, 2] }), false)
  assert.equal(profileMoved(p, { ...p, updatedAt: '2026-01-01T00:00:01Z' }), true)
  assert.equal(profileMoved(p, { ...p, excludeGlobal: [1, 3] }), true)
})

test('ruleQueryIndex: ?rule=<id> → position in the saved profile', () => {
  const p = { rules: [{ id: 11 }, { id: 12 }] } as unknown as RuleProfile
  assert.equal(ruleQueryIndex(p, '12'), 1)
  assert.equal(ruleQueryIndex(p, '99'), -1)
  assert.equal(ruleQueryIndex({ rules: null }, '12'), -1)
  for (const q of [undefined, null, '', 'x', '0'])
    assert.equal(ruleQueryIndex(p, q), null)
})

test('待处理请求 refreshes the cached rules after an apply', () => {
  const fn = part('views/RequestsView.vue', 'function onApplied(', '\n}')
  assert.match(fn, /subs\.loadProfiles\(\)/)
  assert.match(fn, /globalRules\.load\(\)/)
  assert.match(fn, /devices\.load\(\)/)
})

test('规则方案 page: the draft starts from a fresh copy, a save checks for a newer one, ?rule= is used', () => {
  const v = src('views/RuleProfileView.vue')
  const open = part('views/RuleProfileView.vue', 'async function open()', '\n}')
  assert.match(open, /Promise\.all\(\[subs\.loadProfiles\(\), globals\]\)/)
  assert.match(open, /list\.find\(x => x\.id === id\)/)
  assert.match(open, /openError\.value = /)
  assert.match(v, /<LoadError v-else-if="openError !== null"[^>]*@retry="open"/)
  const save = part('views/RuleProfileView.vue', 'async function save()', '\n}')
  assert.ok(save.indexOf('await mayOverwrite()') > 0 && save.indexOf('await mayOverwrite()') < save.indexOf('ruleProfilesApi.update('))
  assert.match(v, /ruleQueryIndex\(base\.value, q\)/)
})

test('rules editors: unsaved edits survive a reload, and every save compares with the server first', () => {
  const wb = src('components/rules/RulesWorkbench.vue')
  assert.match(wb, /watch\(\(\) => outdated\.value && !dirty\.value/)
  assert.match(wb, /emit\('save', rules, base\.value\)/)
  for (const [f, check, put] of [
    ['views/GlobalRulesView.vue', 'sameSavedRules(base', 'globalStore.save('],
    ['views/NodeRulesView.vue', 'sameSavedRules(base', 'nodesApi.saveRules('],
    ['composables/useDevice.ts', 'rulesMoved(did, base)', 'devicesApi.saveRules(did'],
  ] as const) {
    const s = src(f)
    assert.ok(s.indexOf(check) > 0 && s.indexOf(check) < s.indexOf(put), f)
  }
  // the editor starts again from what the server stored
  for (const f of ['views/GlobalRulesView.vue', 'views/NodeRulesView.vue', 'views/DeviceDetailView.vue'])
    assert.match(src(f), /\.value\?\.adopt\(\)/, f)
})

test('上网方式: a picked exit is compared with the one shown', () => {
  const s = src('components/device/RouteSummary.vue')
  assert.match(s, /shownExit = computed[^\n]*mode\.value === 'custom' \? props\.device\.defaultOutbound : exit\.value/)
  assert.match(s, /if \(!v \|\| v === shownExit\.value\)/)
  assert.match(s, /id="sy-rs-exit"\s+:value="shownExit \?\? undefined"/)
})
