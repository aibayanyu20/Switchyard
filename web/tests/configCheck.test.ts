import type { Finding, RuleCheckFinding } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  actionLink,
  applyInput,
  attentionCount,
  categoryOptions,
  filterFindings,
  graphRule,
  graphSubject,
  groupBySeverity,
  hasRule,
  mergeRuleCheck,
  normalizeRuleCheck,
  overviewText,
  panelSeverity,
  ruleRefLabel,
  scopeKey,
  scopeLabel,
  settingConfirm,
  sortConfigFindings,
  subjectOptions,
  summarize,
} from '../src/utils/configCheck.ts'
import { findingText, sortFindings } from '../src/utils/ruleCheck.ts'

function finding(p: Partial<Finding> & Pick<Finding, 'id'>): Finding {
  return {
    kind: 'x',
    severity: 'warn',
    category: 'conflict',
    scope: { type: 'device', id: 3, name: '小米电视' },
    rules: [],
    title: 't',
    detail: 'd',
    fix: 'f',
    ...p,
  }
}

const tv = { type: 'device' as const, id: 3, name: '小米电视' }
const prof = { type: 'profile' as const, id: 5, name: '默认' }
const gw = { type: 'gateway' as const, name: '旁路由' }

const list: Finding[] = [
  finding({ id: 'a', severity: 'info', category: 'dns', scope: gw }),
  finding({ id: 'b', severity: 'danger', category: 'exit', scope: tv, rules: [{ layer: 'device', layerIndex: 1, effective: 4 }] }),
  finding({ id: 'c', severity: 'warn', category: 'dns', scope: prof, action: { type: 'setting', key: 'profile.geoipNoResolve', label: '一键开启防泄露' } }),
  finding({ id: 'd', severity: 'warn', category: 'conflict', scope: tv, rules: [{ layer: 'global', layerIndex: 0, effective: 2 }] }),
]

test('scope keys and labels', () => {
  assert.equal(scopeKey(tv), 'device:3')
  assert.equal(scopeKey(gw), 'gateway')
  assert.equal(scopeKey({ type: 'unknown', name: '其他设备（默认策略）' }), 'unknown')
  assert.equal(scopeLabel({ type: 'unknown', name: '其他设备（默认策略）' }), '其他设备（默认策略）')
  assert.equal(scopeLabel(tv), '设备 · 小米电视')
  assert.equal(scopeLabel(prof), '规则方案 · 默认')
  assert.equal(scopeLabel(gw), '旁路由')
  assert.equal(scopeLabel({ type: 'global', name: '' }), '全局规则')
})

test('summary, overview line and attention count', () => {
  const s = summarize(list)
  assert.deepEqual(s, { danger: 1, warn: 2, info: 1 })
  assert.equal(attentionCount(s), 3)
  assert.equal(attentionCount(null), 0)
  const o = overviewText(s)!
  assert.equal(o.title, '配置体检：3 个需要注意')
  assert.equal(o.tone, 'bad')
  assert.ok(o.detail.includes('1 个危险') && o.detail.includes('2 个警告'))
  assert.equal(overviewText({ danger: 0, warn: 0, info: 4 }), null)
  assert.equal(overviewText({ danger: 0, warn: 1, info: 0 })!.tone, 'warn')
})

test('sorting, grouping and filters', () => {
  assert.deepEqual(sortConfigFindings(list).map(f => f.id), ['b', 'd', 'c', 'a'])
  assert.deepEqual(groupBySeverity(list).map(g => [g.severity, g.items.map(f => f.id)]), [['danger', ['b']], ['warn', ['d', 'c']], ['info', ['a']]])
  assert.deepEqual(filterFindings(list, { category: 'dns' }).map(f => f.id), ['a', 'c'])
  assert.deepEqual(filterFindings(list, { subject: 'device:3' }).map(f => f.id), ['b', 'd'])
  assert.deepEqual(filterFindings(list, { category: 'dns', subject: 'gateway' }).map(f => f.id), ['a'])
  assert.deepEqual(filterFindings(list, {}).length, 4)
  assert.deepEqual(categoryOptions(list).map(o => [o.label, o.count]), [['规则冲突', 1], ['出口', 1], ['DNS', 2]])
  // worst severity first, then count
  assert.deepEqual(subjectOptions(list).map(o => [o.value, o.count]), [['device:3', 2], ['profile:5', 1], ['gateway', 1]])
})

test('规则走向 targets', () => {
  assert.equal(graphSubject(tv), 'device:3')
  assert.equal(graphSubject(prof), 'profile:5')
  assert.equal(graphSubject({ type: 'unknown', name: '' }), 'unknown')
  assert.equal(graphSubject(gw), null)
  assert.equal(graphSubject({ type: 'global', name: '' }), null)
  assert.equal(graphRule(list[1]!), 4)
  assert.equal(graphRule(list[0]!), null)
  assert.equal(graphRule({ rules: null }), null)
})

test('actions: apply body, confirm text, safe links', () => {
  assert.deepEqual(applyInput(list[2]!), { action: 'profile.geoipNoResolve', id: 5 })
  assert.deepEqual(applyInput({ scope: gw, action: { type: 'setting', key: 'gateway.dnsIPv4Only', label: '一键开启' } }), { action: 'gateway.dnsIPv4Only' })
  // a profile action without a profile scope, unknown keys and links are not applicable
  assert.equal(applyInput({ scope: gw, action: { type: 'setting', key: 'profile.geoipNoResolve', label: '' } }), null)
  assert.equal(applyInput({ scope: gw, action: { type: 'setting', key: 'x.y', label: '' } }), null)
  assert.equal(applyInput({ scope: tv, action: { type: 'link', to: '/devices/3' } }), null)
  assert.ok(settingConfirm('profile.geoipNoResolve').content.includes('可能绕远'))
  assert.ok(settingConfirm('gateway.dnsIPv4Only').content.includes('IPv6'))
  assert.equal(settingConfirm('x.y', '一键修好').title, '一键修好？')
  assert.equal(actionLink({ action: { type: 'link', to: '/devices/3?tab=rules&rule=12' } }), '/devices/3?tab=rules&rule=12')
  assert.equal(actionLink({ action: { type: 'link', to: 'https://evil.example' } }), null)
  assert.equal(actionLink({ action: { type: 'link', to: '//evil.example' } }), null)
  assert.equal(actionLink({}), null)
})

test('per-page check: old findings pass through, new-shape findings are converted', () => {
  const old: RuleCheckFinding = { kind: 'shadowed', rule: { effective: 3, layer: 'global', index: 1, label: '全局规则 #2', out: 'direct' }, by: [], sameOutcome: false, items: null, covered: 1, total: 1 }
  const neu = { id: 'exit_dead:device:3:1', kind: 'exit_dead', severity: 'danger', category: 'exit', scope: tv, rules: [{ layer: 'device', layerIndex: 0, effective: 2 }, { layer: 'default', layerIndex: 0, effective: 9 }], title: '出口连不上', detail: '流量会直接失败', fix: '换节点' }
  const setting = { id: 'killswitch_off:gateway', kind: 'killswitch_off', severity: 'warn', category: 'dns', scope: gw, rules: null, title: '断网保护已关闭', detail: '', fix: '' }
  const out = normalizeRuleCheck([old, neu, setting, null, 'junk'])
  assert.equal(out.length, 3)
  assert.deepEqual(out[0], old)
  assert.equal(out[1]!.rule.effective, 1) // 1-based → 0-based like the old refs
  assert.equal(out[1]!.rule.index, 0)
  assert.equal(out[1]!.rule.label, '设备规则 #1')
  assert.equal(out[1]!.by[0]!.label, '默认出口')
  assert.equal(out[1]!.severity, 'danger')
  assert.ok(!hasRule(out[2]!.rule))
  assert.ok(hasRule(out[1]!.rule))
  assert.deepEqual(normalizeRuleCheck(null), [])
  assert.equal(ruleRefLabel({ layer: 'pre', layerIndex: 2 }), '前置全局规则 #3')
  // one name across tabs and pages: 兜底 / 方案规则, and the server's label wins
  assert.equal(ruleRefLabel({ layer: 'final', layerIndex: 0 }), '兜底')
  assert.equal(ruleRefLabel({ layer: 'profile', layerIndex: 0 }), '方案规则 #1')
  assert.equal(ruleRefLabel({ layer: 'node', layerIndex: 1, label: '节点「香港」规则 #2' }), '节点「香港」规则 #2')
  // the default / 兜底 row is not a rule the pages can flash
  assert.ok(!hasRule(out[1]!.by[0]!))
})

test('per-page check: the subject checks are merged in, conflicts not twice', () => {
  const old: RuleCheckFinding = { kind: 'shadowed', rule: { effective: 3, layer: 'global', index: 1, label: '全局规则 #2', out: 'direct' }, by: [], sameOutcome: false, items: null, covered: 1, total: 1 }
  const conflict = { id: 'shadowed:device:3:5', kind: 'shadowed', severity: 'warn', category: 'conflict', scope: tv, rules: [{ layer: 'global', layerIndex: 1, effective: 4 }], title: 't', detail: '', fix: '' } as const
  const dns = { id: 'dns_gw_iponly_node:device:3:7', kind: 'dns_gw_iponly_node', severity: 'warn', category: 'dns', scope: tv, rules: [{ layer: 'device', layerIndex: 0, effective: 1 }], title: 'DNS', detail: '', fix: '' } as const
  const out = mergeRuleCheck({ findings: [old], checks: [conflict, dns] })
  assert.deepEqual(out.map(f => f.kind), ['shadowed', 'dns_gw_iponly_node'])
  assert.equal(out[1]!.category, 'dns')
  assert.deepEqual(mergeRuleCheck({ findings: null }), [])
  assert.deepEqual(mergeRuleCheck(null), [])
})

test('RuleCheckPanel wording: server text and severity win, old findings unchanged', () => {
  const ref = (label: string, out: string, effective = 0) => ({ effective, layer: 'global', index: 0, label, out })
  const lbl = (k: string) => k
  const plain: RuleCheckFinding = { kind: 'duplicate', rule: ref('全局规则 #3', 'direct', 2), by: [ref('全局规则 #1', 'direct')], sameOutcome: true, items: null, covered: 1, total: 1 }
  assert.equal(panelSeverity(plain), 'info')
  assert.equal(findingText(plain, lbl).tone, 'info')
  // additive severity on an old kind keeps the local wording
  const sev: RuleCheckFinding = { ...plain, sameOutcome: false, severity: 'warn' }
  assert.equal(findingText(sev, lbl).tone, 'warn')
  assert.ok(findingText(sev, lbl).title.includes('条件完全一样'))
  // server wording
  const [dead] = normalizeRuleCheck([{ id: 'x', kind: 'exit_dead', severity: 'danger', category: 'exit', scope: tv, rules: [{ layer: 'device', layerIndex: 0, effective: 5 }], title: '出口连不上', detail: '会直接失败', fix: '换节点' }])
  const t = findingText(dead!, lbl)
  assert.deepEqual(t, { title: '出口连不上', detail: '会直接失败', hint: '换节点', tone: 'danger' })
  // danger first, then different outcome, then same outcome
  assert.deepEqual(sortFindings([plain, sev, dead!]).map(f => f.kind), ['exit_dead', 'duplicate', 'duplicate'])
  assert.equal(sortFindings([plain, sev, dead!])[1]!.sameOutcome, false)
})
