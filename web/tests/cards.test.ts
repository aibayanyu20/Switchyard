import type { Device, Rule } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  batchFailures,
  checkText,
  deviceCardState,
  firstMatcher,
  latencyTone,
  matchDeviceFilter,
  matchNodeFilter,
  nodeCardState,
  batchCheckSummary,
  nodeUsage,
  RULE_SET_DETOUR_USER,
  ruleCountText,
  relativeTime,
  ruleSummaries,
  selectAllState,
  toDeviceCheck,
} from '../src/utils/cards.ts'

function rule(outbound: Rule['outbound'], match: Rule['match'] = {}, note = '', enabled = true): Rule {
  return { id: 0, enabled, match, outbound, note }
}

function dev(name: string, defaultOutbound: Device['defaultOutbound'], rules: Rule[] | null = null): Pick<Device, 'name' | 'defaultOutbound' | 'rules'> {
  return { name, defaultOutbound, rules }
}

test('latencyTone thresholds', () => {
  assert.equal(latencyTone(null), 'none')
  assert.equal(latencyTone(undefined), 'none')
  assert.equal(latencyTone(-1), 'bad')
  assert.equal(latencyTone(0), 'ok')
  assert.equal(latencyTone(149), 'ok')
  assert.equal(latencyTone(150), 'warn')
  assert.equal(latencyTone(299), 'warn')
  assert.equal(latencyTone(300), 'warn')
})

test('nodeCardState', () => {
  assert.deepEqual(nodeCardState({ enabled: false, latencyMs: 50 }), { status: 'off', pill: '已停用' })
  assert.deepEqual(nodeCardState({ enabled: true, latencyMs: null }), { status: 'off', pill: '未测速' })
  assert.deepEqual(nodeCardState({ enabled: true, latencyMs: -1 }), { status: 'bad', pill: '超时' })
  assert.deepEqual(nodeCardState({ enabled: true, latencyMs: 120 }), { status: 'ok', pill: '可用' })
  assert.deepEqual(nodeCardState({ enabled: true, latencyMs: 420 }), { status: 'warn', pill: '慢' })
})

test('matchNodeFilter', () => {
  const ok = { enabled: true, latencyMs: 80 }
  const to = { enabled: true, latencyMs: -1 }
  const un = { enabled: true, latencyMs: null }
  const off = { enabled: false, latencyMs: 80 }
  assert.deepEqual([ok, to, un, off].map(n => matchNodeFilter(n, 'all')), [true, true, true, true])
  assert.deepEqual([ok, to, un, off].map(n => matchNodeFilter(n, 'ok')), [true, false, false, false])
  assert.deepEqual([ok, to, un, off].map(n => matchNodeFilter(n, 'timeout')), [false, true, false, false])
  assert.deepEqual([ok, to, un, off].map(n => matchNodeFilter(n, 'disabled')), [false, false, false, true])
})

test('nodeUsage counts default outbound and rules once per device', () => {
  const m = nodeUsage([
    dev('a', 'node:1', [rule('node:1'), rule('node:2')]),
    dev('b', 'direct', [rule('node:2', {}, '', false), rule('block')]),
    dev('c', 'node:3', null),
  ])
  assert.deepEqual(m.get(1), ['a'])
  assert.deepEqual(m.get(2), ['a', 'b'])
  assert.deepEqual(m.get(3), ['c'])
  assert.equal(m.get(4), undefined)
  assert.equal(nodeUsage([]).size, 0)
})

test('relativeTime', () => {
  const now = new Date(2026, 10, 28, 12, 0, 0).getTime()
  const ago = (ms: number) => new Date(now - ms).toISOString()
  assert.equal(relativeTime(null, now), '')
  assert.equal(relativeTime('bogus', now), '')
  assert.equal(relativeTime('0001-01-01T00:00:00Z', now), '')
  assert.equal(relativeTime(ago(10_000), now), '刚刚')
  assert.equal(relativeTime(new Date(now + 60_000).toISOString(), now), '刚刚')
  assert.equal(relativeTime(ago(50_000), now), '1 分钟前')
  assert.equal(relativeTime(ago(3 * 60_000), now), '3 分钟前')
  assert.equal(relativeTime(ago(2 * 3600_000 + 5), now), '2 小时前')
  assert.equal(relativeTime(ago(5 * 86400_000), now), '5 天前')
  assert.equal(relativeTime(new Date(2026, 0, 3, 9, 5).toISOString(), now), '01/03 09:05')
  assert.equal(relativeTime(new Date(2025, 0, 3, 9, 5).toISOString(), now), '2025/01/03')
})

test('deviceCardState', () => {
  const failed = { ok: false }
  const good = { ok: true }
  assert.deepEqual(deviceCardState({ enabled: false, lastCheck: null }, { online: true }, true), { status: 'off', pill: '已停用' })
  assert.deepEqual(deviceCardState({ enabled: true, lastCheck: failed }, { online: true }, true), { status: 'ok', pill: '在线' })
  assert.deepEqual(deviceCardState({ enabled: true, lastCheck: failed }, undefined, true), { status: 'bad', pill: '离线' })
  assert.deepEqual(deviceCardState({ enabled: true, lastCheck: good }, undefined, true), { status: 'off', pill: '离线' })
  assert.deepEqual(deviceCardState({ enabled: true, lastCheck: good }, undefined, false), { status: 'ok', pill: '已启用' })
  assert.deepEqual(deviceCardState({ enabled: true, lastCheck: null }, { online: true }, false), { status: 'off', pill: '已启用' })
})

test('matchDeviceFilter', () => {
  const on = { online: true }
  assert.equal(matchDeviceFilter({ enabled: true }, on, 'online'), true)
  assert.equal(matchDeviceFilter({ enabled: true }, undefined, 'online'), false)
  assert.equal(matchDeviceFilter({ enabled: true }, undefined, 'offline'), true)
  assert.equal(matchDeviceFilter({ enabled: false }, on, 'online'), false)
  assert.equal(matchDeviceFilter({ enabled: false }, on, 'disabled'), true)
  assert.equal(matchDeviceFilter({ enabled: false }, on, 'all'), true)
})

test('rule summaries use note or first matcher, enabled rules only', () => {
  const label = (r: string) => (r === 'direct' ? '直连' : r === 'node:1' ? '美国-01' : r)
  assert.equal(firstMatcher(rule('direct', { domainSuffix: ['openai.com'], geosite: ['openai'] })), 'geosite:openai')
  assert.equal(firstMatcher(rule('direct', { port: [443] })), '端口 443')
  assert.equal(firstMatcher(rule('direct', { network: 'udp' })), 'UDP')
  assert.equal(firstMatcher(rule('direct')), '任意')
  assert.deepEqual(ruleSummaries([
    rule('node:1', { geosite: ['openai'] }, 'AI 服务'),
    rule('direct', { domainSuffix: ['cn'] }),
    rule('direct', { domain: ['x.com'] }, '', false),
  ], label), ['AI 服务 → 美国-01', 'cn → 直连'])
  assert.deepEqual(ruleSummaries(null, label), [])
})

test('check helpers', () => {
  const base = { ok: true, exitIp: '1.2.3.4', location: '美国', colo: 'LAX', latencyMs: 412, target: '', outbound: 'node:1' as const, reason: '', error: '' }
  assert.equal(checkText(base), '出口 1.2.3.4 · 美国 · 412 ms')
  assert.equal(checkText({ ...base, ok: false, error: 'timeout' }), 'timeout')
  assert.equal(checkText({ ...base, ok: false, error: '' }), '检测失败')
  assert.equal(toDeviceCheck(base, 'T').checkedAt, 'T')
  assert.equal(toDeviceCheck({ ...base, checkedAt: 'X' }, 'T').checkedAt, 'X')
})

test('batchFailures and selectAllState', () => {
  const names: Record<number, string> = { 1: 'a' }
  assert.deepEqual(batchFailures({ failed: [{ id: 1, error: '被使用' }, { id: 9, error: '不存在' }] }, id => names[id]), ['a：被使用', '#9：不存在'])
  assert.deepEqual(selectAllState([], []), { checked: false, indeterminate: false })
  assert.deepEqual(selectAllState([1, 2], [1]), { checked: false, indeterminate: true })
  assert.deepEqual(selectAllState([1, 2], [2, 1, 5]), { checked: true, indeterminate: false })
  assert.deepEqual(selectAllState([1, 2], [5]), { checked: false, indeterminate: false })
})

test('toggleIds (select a whole group)', async () => {
  const { toggleIds } = await import('../src/utils/cards.ts')
  assert.deepEqual(toggleIds([3, 1], [1, 2, 4], true), [3, 1, 2, 4])
  assert.deepEqual(toggleIds([3, 1, 2], [1, 2], false), [3])
  assert.deepEqual(toggleIds([3], [], true), [3])
  assert.deepEqual(toggleIds([], [5, 5], true), [5])
  // another group's selection is untouched
  assert.deepEqual(toggleIds([7, 8], [1, 2], false), [7, 8])
})

test('protocolTone', async () => {
  const { protocolTone } = await import('../src/utils/cards.ts')
  assert.equal(protocolTone('VLESS'), 'accent')
  assert.equal(protocolTone('trojan'), 'signal')
  assert.equal(protocolTone('shadowsocks'), 'ok')
  assert.equal(protocolTone('hysteria2'), 'warn')
  assert.equal(protocolTone('http'), 'plain')
})

test('nodeUsage includes the rule-set download detour', () => {
  const m = nodeUsage([dev('a', 'node:1')], 'node:1')
  assert.deepEqual(m.get(1), ['a', RULE_SET_DETOUR_USER])
  assert.deepEqual(nodeUsage([], 'node:5').get(5), [RULE_SET_DETOUR_USER])
  assert.equal(nodeUsage([], 'direct').size, 0)
  assert.equal(nodeUsage([], null).size, 0)
})

test('ruleCountText mentions disabled rules', () => {
  assert.equal(ruleCountText(null), '0 条规则')
  assert.equal(ruleCountText([rule('direct'), rule('block')]), '2 条规则')
  assert.equal(ruleCountText([rule('direct'), rule('block', {}, '', false), rule('direct')]), '3 条规则（1 条已停用）')
})

test('batchCheckSummary counts passed / failed and names failures', () => {
  const ok = { ok: true, exitIp: '1.1.1.1', location: '', colo: '', latencyMs: 10, outbound: 'direct', error: '', checkedAt: '' }
  const s = batchCheckSummary({
    results: [{ id: 1, check: ok }, { id: 2, check: { ...ok, ok: false, error: '超时' } }],
    failed: [{ id: 3, error: '设备已停用' }],
  }, id => (id === 1 ? 'a' : id === 2 ? 'b' : undefined))
  assert.equal(s.passed, 1)
  assert.equal(s.failed, 2)
  assert.deepEqual(s.lines, ['b：超时', '#3：设备已停用'])
})
