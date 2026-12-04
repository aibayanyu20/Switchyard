import assert from 'node:assert/strict'
import { test } from 'node:test'
import { withProfileSentence } from '../src/components/onboarding/onboarding.ts'
import { profileDeviceHint, profileRouteSentence } from '../src/utils/deviceProfile.ts'
import { failoverBadge, failoverKey } from '../src/utils/failover.ts'
import { layerHitText } from '../src/utils/layers.ts'
import { topoLayers } from '../src/utils/topology.ts'

const rule = (target: string, enabled = true) => ({ id: 1, enabled, match: {}, target, note: '' }) as any
const label = (r: string) => `<${r}>`

test('profileDeviceHint: only what differs on the device', () => {
  assert.equal(profileDeviceHint({ rules: [rule('proxy')], finalTarget: 'proxy' }, 'node:1', label), '')
  assert.equal(profileDeviceHint({ rules: [rule('direct')], finalTarget: 'direct' }, 'direct', label), '')
  assert.match(profileDeviceHint({ rules: [rule('proxy'), rule('auto'), rule('proxy', false)], finalTarget: 'direct' }, 'direct', label), /2 条走/)
  assert.match(profileDeviceHint({ rules: null, finalTarget: '' }, 'direct', label), /兜底只对订阅生效/)
  assert.match(profileDeviceHint({ rules: null, finalTarget: 'direct' }, 'node:1', label), /默认出口（<node:1>）/)
})

test('the route sentence of a device with a 规则方案 never says 全部', () => {
  assert.equal(withProfileSentence('全部直连', '家用'), '规则方案「家用」 · 其他直连')
  assert.equal(withProfileSentence('全部直连', undefined), '全部直连')
})

test('上网方式 of a device with a 规则方案', () => {
  assert.equal(profileRouteSentence('日常', 'node:1', label), '按规则方案「日常」分流，其他走 <node:1>')
  assert.equal(profileRouteSentence('日常', 'direct', label), '按规则方案「日常」分流，其他直连')
  assert.equal(profileRouteSentence('日常', 'block', label), '按规则方案「日常」分流，其他拦截')
})

test('profile layer wording and topology', () => {
  assert.equal(layerHitText({ layer: 'profile', layerIndex: 1, ruleIndex: -1, source: { profileId: 3, profileName: '家用' } }), '命中规则方案「家用」的第 2 条规则')
  const t = { clients: [{ routes: [{ outbound: 'direct', layer: 'profile', rules: 1, first: 0 }] }] } as any
  assert.deepEqual(topoLayers(t), ['device', 'profile', 'node', 'global', 'default'])
})

test('fastest groups have their own key and no 备用 badge', () => {
  assert.equal(failoverKey('node:1', ['node:2'], true), 'fast:node:1,node:2')
  const s = { tag: 'fo-fast-x', members: ['node:1', 'node:2'], key: '', fastest: true, active: 'node:2', activeIndex: 1, allDown: false, since: null, health: [] } as any
  assert.equal(failoverBadge(s, label), null)
  assert.equal(failoverBadge({ ...s, allDown: true }, label)?.tone, 'bad')
})
