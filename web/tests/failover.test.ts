// v0.16 备用节点 (ordered failover): pure helpers and every place that must carry `backups` /
// `backupOutbounds` so a save never drops them, while lists without them stay unchanged.
import type { Device, FailoverGroupStatus, OutboundRef, Rule, SimResult } from '../src/api/types.ts'
import type { SimLookup } from '../src/utils/simFlow.ts'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { routeBackups, routeExit, setRouteExit, switchMode, withRouteBackups } from '../src/components/onboarding/onboarding.ts'
import { nodeUsage } from '../src/utils/cards.ts'
import { deviceInput } from '../src/utils/device.ts'
import {
  activeLabel,
  backupChain,
  backupExclude,
  backupsBadge,
  failoverBadge,
  failoverKey,
  isExitRef,
  MAX_BACKUPS,
  memberName,
  moveBackup,
  sameBackups,
  sanitizeBackups,
  withBackups,
} from '../src/utils/failover.ts'
import { buildRulesSchema } from '../src/utils/jsonSchemas.ts'
import { parseRulesJson, rulesSnapshot, rulesToJson } from '../src/utils/layers.ts'
import { buildMode } from '../src/utils/presets.ts'
import { describeOutbound, describeRule, emptyDraft, ruleToDraft } from '../src/utils/rules.ts'
import { keepRuleIds } from '../src/utils/ruleStages.ts'
import { layoutSimFlow } from '../src/utils/simFlow.ts'

const names: Record<string, string> = { 'node:1': '香港01', 'node:2': '香港02', 'node:3': '东京', 'relay:5': '广州中转' }
const label = (r: string) => names[r] ?? r

function status(p: Partial<FailoverGroupStatus>): FailoverGroupStatus {
  return { tag: 'fo-x', members: ['node:1', 'node:2'], key: 'node:1,node:2', active: 'node:1', activeIndex: 0, allDown: false, since: null, health: [], ...p }
}

function device(p: Partial<Device> = {}): Device {
  return {
    id: 1,
    name: '客厅电视',
    note: '',
    access: 'socks5',
    username: 'tv',
    password: 'pw',
    defaultOutbound: 'node:1',
    enabled: true,
    rules: [],
    lastCheck: null,
    createdAt: '',
    updatedAt: '',
    ...p,
  }
}

const rule = (p: Partial<Rule>): Rule => ({ id: 0, enabled: true, match: { domainSuffix: ['openai.com'] }, outbound: 'node:1', note: '', ...p })

// ---------------------------------------------------------------------------
// utils/failover.ts
// ---------------------------------------------------------------------------

test('isExitRef: node / relay only', () => {
  assert.ok(isExitRef('node:1'))
  assert.ok(isExitRef('relay:12'))
  for (const r of ['direct', 'block', 'drop', 'node:0', 'node:x', '', null, undefined, ' node:1'])
    assert.equal(isExitRef(r as string), false, String(r))
})

test('failoverKey: members joined, "" without backups', () => {
  assert.equal(failoverKey('node:1', ['node:2', 'relay:5']), 'node:1,node:2,relay:5')
  assert.equal(failoverKey('node:1', []), '')
  assert.equal(failoverKey('node:1', undefined), '')
  assert.equal(failoverKey(undefined, ['node:2']), '')
})

test('sanitizeBackups: the server\'s silent sanitize', () => {
  // not an exit primary → nothing
  assert.deepEqual(sanitizeBackups('direct', ['node:2']), [])
  assert.deepEqual(sanitizeBackups('block', ['node:2']), [])
  assert.deepEqual(sanitizeBackups(undefined, ['node:2']), [])
  // drop non-exits, the primary and repeats; keep order; trim
  assert.deepEqual(
    sanitizeBackups('node:1', ['node:2', 'direct', 'node:1', 'node:2', ' relay:5 ', 'block', 'node:3'] as OutboundRef[]),
    ['node:2', 'relay:5', 'node:3'],
  )
  // cap
  const many = Array.from({ length: 12 }, (_, i) => `node:${i + 2}` as OutboundRef)
  const capped = sanitizeBackups('node:1', many)
  assert.equal(capped.length, MAX_BACKUPS)
  assert.deepEqual(capped, many.slice(0, MAX_BACKUPS))
  assert.deepEqual(sanitizeBackups('relay:5', null), [])
})

test('sameBackups / withBackups / memberName / backupsBadge / backupChain', () => {
  assert.ok(sameBackups([], undefined))
  assert.ok(sameBackups(['node:1'], ['node:1']))
  assert.ok(!sameBackups(['node:1', 'node:2'], ['node:2', 'node:1']))

  const r = rule({ backups: ['node:2'] })
  assert.deepEqual(withBackups(r, ['node:3']).backups, ['node:3'])
  assert.ok(!('backups' in withBackups(r, [])), 'empty list removes the key')
  assert.ok(!('backups' in withBackups(rule({}), null)))

  assert.equal(memberName(0), '主节点')
  assert.equal(memberName(1), '备用1')
  assert.equal(memberName(3), '备用3')
  assert.equal(backupsBadge(['node:2', 'node:3']), '+2 备用')
  assert.equal(backupsBadge([]), '')
  assert.equal(backupChain('node:1', ['node:2', 'node:3'], label), '主：香港01 → 备用1：香港02 → 备用2：东京')
})

test('activeLabel / failoverBadge', () => {
  assert.equal(activeLabel(undefined, label), '')
  assert.equal(activeLabel(status({}), label), '', 'on the primary: nothing extra')
  assert.equal(activeLabel(status({ active: '', activeIndex: -1 }), label), '', 'unknown: nothing')
  assert.equal(activeLabel(status({ active: 'node:2', activeIndex: 1 }), label), '当前使用：备用1 · 香港02')
  assert.equal(activeLabel(status({ allDown: true }), label), '全部不可用（仍走主节点）')

  assert.equal(failoverBadge(status({}), label), null)
  const warn = failoverBadge(status({ active: 'node:2', activeIndex: 1, since: '2026-11-30T10:00:00Z' }), label)!
  assert.equal(warn.tone, 'warn')
  assert.equal(warn.text, '当前使用：备用1 · 香港02')
  assert.match(warn.title, /主节点暂时不可用，从 .+ 起改走备用1；主节点恢复后会自动切回/)
  const bad = failoverBadge(status({ allDown: true }), label)!
  assert.equal(bad.tone, 'bad')
  assert.match(bad.title, /不会改走直连/)
})

test('moveBackup / backupExclude', () => {
  const l: OutboundRef[] = ['node:2', 'node:3', 'relay:5']
  assert.deepEqual(moveBackup(l, 1, -1), ['node:3', 'node:2', 'relay:5'])
  assert.deepEqual(moveBackup(l, 1, 1), ['node:2', 'relay:5', 'node:3'])
  assert.deepEqual(moveBackup(l, 0, -1), l)
  assert.deepEqual(moveBackup(l, 2, 1), l)
  assert.deepEqual(backupExclude('node:1', l, 1), ['node:1', 'node:2', 'relay:5'])
  assert.deepEqual(backupExclude('node:1', l, -1), ['node:1', ...l])
})

// ---------------------------------------------------------------------------
// carrying the field
// ---------------------------------------------------------------------------

test('deviceInput carries backupOutbounds, sanitized against the patched default', () => {
  const d = device({ backupOutbounds: ['node:2', 'node:3'] })
  assert.deepEqual(deviceInput(d).backupOutbounds, ['node:2', 'node:3'])
  // primary changed to a former backup: dropped from the list (no strict-validation 400)
  assert.deepEqual(deviceInput(d, { defaultOutbound: 'node:2' }).backupOutbounds, ['node:3'])
  // 全部直连: the list goes empty
  assert.deepEqual(deviceInput(d, { defaultOutbound: 'direct' }).backupOutbounds, [])
  // explicit patch wins
  assert.deepEqual(deviceInput(d, { backupOutbounds: ['relay:5'] }).backupOutbounds, ['relay:5'])
  // older payloads without the field send nothing (server keeps its list)
  assert.ok(!('backupOutbounds' in deviceInput(device())))
})

test('rulesToJson / parseRulesJson round-trip backups; lists without them are unchanged', () => {
  const rules = [rule({ backups: ['node:2', 'relay:5'] }), rule({ outbound: 'direct', note: '国内' })]
  const text = rulesToJson(rules)
  const plain = JSON.parse(text)
  assert.deepEqual(plain[0].backups, ['node:2', 'relay:5'])
  assert.ok(!('backups' in plain[1]))
  assert.equal(rulesToJson([rule({})]), JSON.stringify([{ enabled: true, match: { domainSuffix: ['openai.com'] }, outbound: 'node:1', note: '' }], null, 2))

  const back = parseRulesJson(text, new Set([1, 2]), new Set([5]))
  assert.deepEqual(back.problems, [])
  assert.deepEqual(back.rules[0]!.backups, ['node:2', 'relay:5'])
  assert.ok(!('backups' in back.rules[1]!))
  // null / [] = none
  const none = parseRulesJson('[{"match":{"domain":["a.com"]},"outbound":"node:1","backups":[]},{"match":{"domain":["b.com"]},"outbound":"node:1","backups":null}]')
  assert.deepEqual(none.problems, [])
  assert.ok(none.rules.every(r => !('backups' in r)))
})

test('parseRulesJson rejects bad backups', () => {
  const p = (backups: unknown, outbound = 'node:1') =>
    parseRulesJson(JSON.stringify([{ match: { domain: ['a.com'] }, outbound, backups }]), new Set([1, 2]), new Set([5])).problems
  assert.match(p(['direct'])[0]!, /backups 应为/)
  assert.match(p('node:2')[0]!, /backups 应为/)
  assert.match(p(['node:2'], 'direct')[0]!, /只有走节点或中转机的规则才能设置备用节点/)
  assert.match(p(['node:1'])[0]!, /不能和主节点相同/)
  assert.match(p(['node:2', 'node:2'])[0]!, /重复/)
  assert.match(p(['node:9'])[0]!, /备用节点 #9 不存在/)
  assert.match(p(['relay:8'])[0]!, /备用中转机 #8 不存在/)
  const many = Array.from({ length: 9 }, (_, i) => `node:${i + 2}`)
  assert.ok(parseRulesJson(JSON.stringify([{ match: { domain: ['a.com'] }, outbound: 'node:1', backups: many }])).problems.some(x => /最多 8 个/.test(x)))
})

test('rulesSnapshot: backups make a list dirty; old snapshots unchanged', () => {
  const a = rule({})
  assert.equal(rulesSnapshot([a]), JSON.stringify([[true, 'node:1', '', { domainSuffix: ['openai.com'] }]]))
  assert.notEqual(rulesSnapshot([a]), rulesSnapshot([{ ...a, backups: ['node:2'] }]))
  assert.notEqual(rulesSnapshot([{ ...a, backups: ['node:2', 'node:3'] }]), rulesSnapshot([{ ...a, backups: ['node:3', 'node:2'] }]))
  assert.equal(rulesSnapshot([a]), rulesSnapshot([{ ...a, backups: [] }]))
})

test('keepRuleIds: a rule whose backups changed keeps its id', () => {
  const saved = [rule({ id: 7, backups: ['node:2'] })]
  const next = keepRuleIds([rule({ backups: ['node:3'] })], saved)
  assert.equal(next[0]!.id, 7)
})

test('rule schema: backups items are node:/relay:, at most 8', () => {
  const schema = buildRulesSchema([{ id: 1, name: '香港01' }], [{ id: 5, name: '广州中转' }]) as any
  const b = schema.oneOf[0].items.properties.backups
  assert.equal(b.maxItems, MAX_BACKUPS)
  assert.deepEqual(b.type, ['array', 'null'])
  const pattern = new RegExp(b.items.anyOf.at(-1).pattern)
  assert.ok(pattern.test('node:3') && pattern.test('relay:5'))
  assert.ok(!pattern.test('direct') && !pattern.test('node:0'))
  assert.ok(b.items.anyOf.some((x: any) => x.const === 'node:1'))
  assert.ok(b.items.anyOf.some((x: any) => x.const === 'relay:5'))
})

test('rule drafts and descriptions', () => {
  assert.deepEqual(emptyDraft().backups, [])
  assert.deepEqual(ruleToDraft(rule({ backups: ['node:2'] })).backups, ['node:2'])
  assert.equal(describeOutbound('node:1', label), '走 香港01')
  assert.equal(describeOutbound('node:1', label, ['node:2', 'node:3']), '走 香港01（+2 备用）')
  assert.equal(describeOutbound('direct', label, ['node:2']), '直接连接（不走代理）')
  assert.match(describeRule(rule({ backups: ['node:2'] }), label), /走 香港01（\+1 备用）$/)
})

test('nodeUsage counts 备用节点 as uses', () => {
  const usage = nodeUsage([
    device({ name: 'A', defaultOutbound: 'node:1', backupOutbounds: ['node:2'] }),
    device({ name: 'B', defaultOutbound: 'direct', rules: [rule({ outbound: 'node:1', backups: ['node:3', 'node:2'] })] }),
  ])
  assert.deepEqual(usage.get(1), ['A', 'B'])
  assert.deepEqual(usage.get(2), ['A', 'B'])
  assert.deepEqual(usage.get(3), ['B'])
})

// ---------------------------------------------------------------------------
// 上网方式 (onboarding.ts)
// ---------------------------------------------------------------------------

test('routeBackups: device list for a node default, exit rules in only-sites', () => {
  const smart = buildMode('smart', { node: 'node:1' })
  assert.deepEqual(routeBackups(smart.rules, smart.defaultOutbound, ['node:2', 'node:1']), ['node:2'])
  assert.deepEqual(routeBackups([], 'direct', ['node:2']), [])
  const only = buildMode('only-sites', { node: 'node:1', packs: ['ai'] })
  assert.deepEqual(routeBackups(only.rules, only.defaultOutbound, []), [])
  const withB = withRouteBackups(only, ['node:2'])
  assert.deepEqual(routeBackups(withB.rules, withB.defaultOutbound, withB.backupOutbounds), ['node:2'])
})

test('withRouteBackups puts the list where the exit is', () => {
  const smart = buildMode('smart', { node: 'node:1' })
  const a = withRouteBackups(smart, ['node:2', 'node:1', 'direct' as OutboundRef])
  assert.deepEqual(a.backupOutbounds, ['node:2'])
  assert.ok(a.rules.every(r => !r.backups), 'smart: rules untouched')

  const only = buildMode('only-sites', { node: 'node:1', packs: ['ai'] })
  const b = withRouteBackups(only, ['node:2'])
  assert.deepEqual(b.backupOutbounds, [])
  for (const r of b.rules)
    assert.deepEqual(r.backups, r.outbound === 'node:1' ? ['node:2'] : undefined, r.note)

  const cleared = withRouteBackups(b, [])
  assert.ok(cleared.rules.every(r => !('backups' in r)))

  const direct = withRouteBackups(buildMode('direct-all', { node: 'node:1' }), ['node:2'])
  assert.deepEqual(direct.backupOutbounds, [])
})

test('setRouteExit keeps (sanitized) backups on the exit rules', () => {
  const only = withRouteBackups(buildMode('only-sites', { node: 'node:1', packs: ['ai'] }), ['node:2', 'node:3'])
  const moved = setRouteExit(only.rules, only.defaultOutbound, 'node:2')
  assert.equal(routeExit(moved.rules, moved.defaultOutbound), 'node:2')
  const exitRules = moved.rules.filter(r => r.outbound === 'node:2')
  assert.ok(exitRules.length > 0)
  for (const r of exitRules)
    assert.deepEqual(r.backups, ['node:3'], 'the new primary leaves the list')
  // explicit list
  const given = setRouteExit(only.rules, only.defaultOutbound, 'node:3', ['relay:5'])
  assert.ok(given.rules.filter(r => r.outbound === 'node:3').every(r => r.backups?.[0] === 'relay:5'))
  // smart: rules untouched, default moves
  const smart = buildMode('smart', { node: 'node:1' })
  assert.equal(setRouteExit(smart.rules, smart.defaultOutbound, 'node:2').defaultOutbound, 'node:2')
})

test('switching 上网方式 carries the exit\'s backups', () => {
  const smart = withRouteBackups(buildMode('smart', { node: 'node:1' }), ['node:2'])
  const cur = routeBackups(smart.rules, smart.defaultOutbound, smart.backupOutbounds)
  const only = withRouteBackups(switchMode(smart.rules, smart.defaultOutbound, 'only-sites', null), cur)
  assert.deepEqual(only.backupOutbounds, [])
  assert.deepEqual(routeBackups(only.rules, only.defaultOutbound, only.backupOutbounds), ['node:2'])
  const back = withRouteBackups(switchMode(only.rules, only.defaultOutbound, 'proxy-all', null), routeBackups(only.rules, only.defaultOutbound, only.backupOutbounds))
  assert.equal(back.defaultOutbound, 'node:1')
  assert.deepEqual(back.backupOutbounds, ['node:2'])
})

// ---------------------------------------------------------------------------
// simulator
// ---------------------------------------------------------------------------

test('layoutSimFlow: the outbound box lists 备用', () => {
  const look: SimLookup = {
    outboundLabel: label,
    node: id => ({ 1: { name: '香港01', server: 'hk.example.com', protocol: 'vless' } } as Record<number, any>)[id],
    relay: () => undefined,
  }
  const base = { via: 'proxy', host: 'x', port: 443, isIp: false, ruleIndex: -1, reason: '', uncertain: [], layer: 'default', layerIndex: -1, effectiveIndex: -1 } as const
  const f = layoutSimFlow([
    { ...base, target: 'a.com', outbound: 'node:1', backups: ['node:2', 'relay:5'] } as SimResult,
    { ...base, target: 'b.com', outbound: 'node:1' } as SimResult,
  ], 'pc', 'proxy', look)
  const outs = f.boxes.filter(b => b.col === 'outbound')
  assert.equal(outs.length, 2, 'different backups → different boxes')
  const withB = outs.find(b => b.sub.startsWith('备用：'))!
  assert.ok(withB, 'sub starts with 备用：')
  assert.match(withB.title, /备用：香港02、广州中转/)
  assert.ok(outs.some(b => b.sub === 'vless'))
})

// Regression: the rule tester and 生效规则预览 show 备用节点 / the active member like RuleRow
// and the device header do (they used to show the primary only).
test('rule tester and effective rules render the failover tags', () => {
  const src = (f: string) => readFileSync(new URL(`../src/components/device/${f}`, import.meta.url), 'utf8')
  const tester = src('RuleTester.vue')
  assert.match(tester, /describeOutbound\(r\.outbound, nodesStore\.label, r\.backups\)/)
  assert.match(tester, /<FailoverTags v-if="result\.backups\?\.length" :primary="result\.outbound" :backups="result\.backups"/)
  const eff = src('EffectiveRules.vue')
  assert.match(eff, /<FailoverTags :primary="r\.rule\.outbound" :backups="r\.rule\.backups"/)
  assert.match(eff, /<FailoverTags :primary="data\.defaultOutbound" :backups="data\.backupOutbounds"/)
  // rows without backups render exactly the old tag
  assert.match(eff, /<OutboundTag v-else :value="r\.rule\.outbound" class="sy-target" \/>/)
  assert.match(eff, /<OutboundTag v-else :value="data\.defaultOutbound" class="sy-target" \/>/)
})
