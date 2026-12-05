import assert from 'node:assert/strict'
import { test } from 'node:test'
import { LAYER_META, layerHitText } from '../src/utils/layers.ts'
import { catalogIdOf, isEmail, legacyBlockedText, legacyDownloadUrl, legacyKindText, optionLabel, paramVisible, specProblems, toInboundInput } from '../src/utils/servers.ts'
import { TOPO_LAYERS, topoLayers } from '../src/utils/topology.ts'

test('external rule layer wording', () => {
  assert.equal(LAYER_META.external.tag, '外部订阅')
  assert.equal(layerHitText({ layer: 'external', layerIndex: 2, ruleIndex: -1, source: { extSubName: '机场' } }), '命中外部订阅「机场」的第 3 条规则')
  assert.equal(layerHitText({ layer: 'external', layerIndex: 0, ruleIndex: -1, source: { extSubId: 4 } }), '命中外部订阅「#4」的第 1 条规则')
})

test('topology draws the external layer only when used', () => {
  const route = (layer: string) => ({ outbound: 'direct', layer, rules: 1, first: 0 })
  // v0.19: TOPO_LAYERS lists every layer; 前置 / 外部订阅 are drawn only when used
  assert.deepEqual(topoLayers({ clients: [] }), TOPO_LAYERS.filter(l => l !== 'pre' && l !== 'profile' && l !== 'external'))
  const t = { clients: [{ routes: [route('global'), route('external')] }] } as unknown as Parameters<typeof topoLayers>[0]
  assert.deepEqual(topoLayers(t), ['device', 'node', 'global', 'external', 'default'])
  // v0.11: 前置全局规则 also only when some client routes through it, first
  const p = { clients: [{ routes: [route('pre'), route('global')] }] } as unknown as Parameters<typeof topoLayers>[0]
  assert.deepEqual(topoLayers(p), ['pre', 'device', 'node', 'global', 'default'])
})

test('trojan-domain / fallback', () => {
  assert.equal(catalogIdOf({ protocol: 'trojan', fallback: 'nginx' }), 'trojan-domain')
  assert.equal(catalogIdOf({ protocol: 'trojan', fallback: '' }), 'trojan-domain')
  assert.equal(catalogIdOf({ protocol: 'trojan' }), 'trojan')
  assert.ok(paramVisible('fallback', { protocol: 'trojan', transport: 'tcp' }))
  assert.ok(paramVisible('fallback', { protocol: 'trojan' }))
  assert.ok(!paramVisible('fallback', { protocol: 'trojan', transport: 'ws' }))
  assert.ok(specProblems({ protocol: 'trojan', transport: 'ws', fallback: 'nginx' }).some(p => p.includes('伪装站')))
  assert.equal(optionLabel('fallback', ''), '关闭')
  assert.equal((toInboundInput({ protocol: 'trojan', port: 443, fallback: 'nginx' }) as { fallback?: string }).fallback, 'nginx')
})

test('legacy install wording', () => {
  assert.match(legacyKindText('A1'), /trojan-gfw/)
  assert.match(legacyKindText('A4'), /Xray/)
  assert.equal(legacyKindText('zzz'), '有旧的安装，但识别不了')
  assert.equal(legacyBlockedText('A1', true), '')
  assert.match(legacyBlockedText('M', false), /已经由 Switchyard 管理/)
  assert.equal(legacyDownloadUrl({ domain: 'a.example.com', downloadDir: '/usr/share/nginx/html/0123abcd' }), 'http://a.example.com/0123abcd/')
  assert.equal(legacyDownloadUrl({ domain: 'a.example.com' }), '')
  assert.ok(isEmail(' me@example.com ') && !isEmail('me@example'))
})
