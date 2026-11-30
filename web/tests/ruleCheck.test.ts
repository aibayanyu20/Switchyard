import type { RuleCheckFinding } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { findingText, sortFindings } from '../src/utils/ruleCheck.ts'

const ref = (label: string, out: string, effective = 0) => ({ effective, layer: 'global', index: 0, label, out })
const out = (k: string) => ({ 'direct': '直连', 'block': '拦截', 'node:1': '美国' } as Record<string, string>)[k] ?? k

test('rule check wording', () => {
  const shadowed: RuleCheckFinding = { kind: 'shadowed', rule: ref('全局规则 #2', 'direct', 3), by: [ref('前置全局规则 #1', 'block')], sameOutcome: false, items: ['chat.openai.com'], covered: 1, total: 1 }
  const t = findingText(shadowed, out)
  assert.equal(t.title, '全局规则 #2 不会生效')
  assert.ok(t.detail.includes('前置全局规则 #1') && t.detail.includes('拦截') && t.detail.includes('chat.openai.com'))
  assert.equal(t.tone, 'warn')
  const dup: RuleCheckFinding = { kind: 'duplicate', rule: ref('设备规则 #3', 'direct', 1), by: [ref('设备规则 #1', 'direct')], sameOutcome: true, items: null, covered: 1, total: 1 }
  assert.equal(findingText(dup, out).hint, '可以删掉这条。')
  const partial: RuleCheckFinding = { kind: 'partial', rule: ref('设备规则 #4', 'node:1', 2), by: [ref('全局规则 #1', 'direct')], sameOutcome: false, items: ['a', 'b'], covered: 2, total: 5 }
  assert.ok(findingText(partial, out).title.includes('2 / 5'))
  assert.deepEqual(sortFindings([dup, shadowed, partial]).map(f => f.rule.effective), [2, 3, 1])
})

test('rule check: a 前置 rule above a device rule cannot be reordered', () => {
  const f: RuleCheckFinding = { kind: 'shadowed', rule: { effective: 3, layer: 'device', index: 0, label: '设备规则 #1', out: 'direct' }, by: [{ effective: 0, layer: 'pre', index: 0, label: '前置全局规则 #1', out: 'node:1' }], sameOutcome: false, items: ['api.openai.com'], covered: 1, total: 1 }
  const t = findingText(f, out)
  assert.ok(t.hint.includes('不用') && !t.hint.includes('移到'))
})
