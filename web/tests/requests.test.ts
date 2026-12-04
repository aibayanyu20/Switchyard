import type { RequestInspect, RequestSite } from '../src/api/requests.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { covered, filterSites, putDecision, requestAdvice, scopeReach, scopeTitle, siteKey, siteReason } from '../src/utils/requests.ts'

const site = (o: Partial<RequestSite>): RequestSite => ({
  deviceId: 1, deviceName: 'iPad', kind: 'unmatched', site: 'example.com', isIp: false, hits: 1, firstSeen: '', lastSeen: '',
  outbound: 'direct', hosts: [{ host: 'www.example.com', hits: 1, lastSeen: '' }], hostCount: 1, ...o,
})
const inspect = (o: Partial<RequestInspect>): RequestInspect => ({
  host: 'example.com', now: { layer: 'default', outbound: 'direct', note: '', reason: '' }, china: null, scopes: [], ...o,
})

test('filterSites', () => {
  const list = [site({}), site({ site: '1.2.3.4', isIp: true, hosts: [] }), site({ deviceId: 2, kind: 'blocked', site: 'ads.net', hosts: [] })]
  const f = { kind: 'all' as const, deviceId: null, q: '', ips: false }
  assert.equal(filterSites(list, f).length, 2)
  assert.equal(filterSites(list, { ...f, ips: true }).length, 3)
  assert.deepEqual(filterSites(list, { ...f, kind: 'blocked' }).map(x => x.site), ['ads.net'])
  assert.deepEqual(filterSites(list, { ...f, deviceId: 1 }).map(x => x.site), ['example.com'])
  assert.equal(filterSites(list, { ...f, q: ' WWW.ex ' }).length, 1)
})

test('siteReason', () => {
  assert.equal(siteReason(site({})), '没有规则匹配，走默认出口')
  assert.equal(siteReason(site({ outbound: 'block' })), '没有规则匹配，默认拦截')
  assert.equal(siteReason(site({ kind: 'blocked', rule: '广告' })), '被「广告」的规则拦截')
  assert.equal(siteReason(site({ kind: 'failed', error: '连接超时', rule: 'AI 服务' })), '连接超时（命中「AI 服务」）')
})

test('requestAdvice', () => {
  assert.equal(requestAdvice('unmatched', inspect({ china: true })).target, 'direct')
  assert.equal(requestAdvice('unmatched', inspect({ china: false })).target, undefined)
  assert.equal(requestAdvice('blocked', inspect({ china: true, now: { layer: 'device', outbound: 'block', note: '', reason: '' } })).target, 'direct')
  assert.match(requestAdvice('failed', inspect({ china: true })).text, /已经是直连/)
  assert.match(requestAdvice('unmatched', inspect({ now: { layer: 'device', outbound: 'direct', note: '', reason: '' } })).text, /已经能匹配/)
  assert.match(requestAdvice('unmatched', inspect({ category: { name: 'builtin-ai', label: 'AI 服务' } })).text, /没有这个分类/)
  assert.equal(requestAdvice('unmatched', inspect({ china: false, category: { name: 'builtin-cn', label: '国内网站', suggest: 'direct' } })).target, 'direct')
  assert.equal(requestAdvice('unmatched', inspect({})).text, '')
  const now = { layer: 'default' as const, outbound: 'node:1', note: '', reason: '' }
  assert.match(requestAdvice('unmatched', inspect({ china: false, now })).text, /已经走代理/)
  assert.match(requestAdvice('failed', inspect({ china: false, now })).text, /换一个节点/)
  assert.match(requestAdvice('failed', inspect({ china: false, now, category: { name: 'builtin-dev', label: '开发工具' } })).text, /换一个节点/)
  assert.match(requestAdvice('blocked', inspect({})).text, /已经不拦截/)
  assert.match(requestAdvice('blocked', inspect({}), 3).text, /其他域名可能还需要/)
  assert.match(requestAdvice('unmatched', inspect({ china: false, now: { ...now, outbound: 'block' } })).text, /建议走代理/)
})

test('scopes and decisions', () => {
  assert.equal(scopeTitle({ scope: 'profile', name: '家里' }), '规则方案「家里」')
  assert.equal(scopeTitle({ scope: 'global' }), '全局规则')
  assert.equal(scopeReach({ devices: ['a', 'b', 'c', 'd'], subscribers: 2 }), 'a、b 等 4 台设备，2 个订阅用户')
  assert.equal(scopeReach({ devices: [], subscribers: 0 }), '未登记的设备')
  const d = (target: string, deviceId = 1, list = 'profile:3') => ({ key: siteKey(site({ deviceId })), text: target, list, exit: target, item: { deviceId, kind: 'unmatched' as const, host: 'example.com', exact: false, scope: 'profile' as const, category: '', target } })
  const one = putDecision([], d('direct')).list
  assert.deepEqual(putDecision(one, d('block')).list.map(x => x.text), ['block'])
  // the same site in the same list: one exit
  const two = putDecision(one, d('block', 2))
  assert.equal(two.changed, 1)
  assert.deepEqual(two.list.map(x => [x.item.deviceId, x.item.target, x.text]), [[1, 'block', 'block'], [2, 'block', 'block']])
  assert.equal(one[0]!.item.target, 'direct')
  assert.equal(putDecision(one, d('direct', 2)).changed, 0)
  // following a category: by its exit
  const cat = { ...d('', 2), exit: 'proxy', item: { ...d('', 2).item, category: 'builtin-ai' } }
  assert.deepEqual(putDecision(one, cat).list.map(x => [x.item.target, x.item.category]), [['proxy', ''], ['', 'builtin-ai']])
  assert.equal(putDecision([{ ...d('proxy') }], cat).changed, 0)
  assert.deepEqual(putDecision(one, d('block', 2, 'profile:4')).list.map(x => x.item.target), ['direct', 'block'])
})

test('covered', () => {
  const s = { enabled: true, deviceIds: [2], unknown: false }
  assert.deepEqual([covered(s, 2), covered(s, 1), covered(s, 0), covered({ ...s, unknown: true }, 0), covered({ ...s, enabled: false }, 2)], [true, false, false, true, false])
})
