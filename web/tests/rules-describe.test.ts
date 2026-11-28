import type { Rule } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { addPack, getPack, RULE_PACKS } from '../src/utils/presets.ts'
import { describeCondition, describeOutbound, describeRule, geoipName, geositeName, isPrivateCidr } from '../src/utils/rules.ts'

const label = (ref: string) => (ref === 'node:1' ? '美国-洛杉矶-01' : ref)

test('describeRule plain sentences', () => {
  const cases: Array<[Pick<Rule, 'match' | 'outbound'>, string]> = [
    [{ match: { domainSuffix: ['openai.com', 'chatgpt.com', 'oaistatic.com'] }, outbound: 'node:1' }, '访问 openai.com 等 3 个网站时 → 走 美国-洛杉矶-01'],
    [{ match: { domainSuffix: ['openai.com'] }, outbound: 'direct' }, '访问 openai.com 时 → 直接连接（不走代理）'],
    [{ match: { geosite: ['cn'], geoip: ['cn'] }, outbound: 'direct' }, '访问国内网站、国内 IP 时 → 直接连接（不走代理）'],
    [{ match: { geosite: ['category-ads-all'] }, outbound: 'block' }, '访问广告时 → 拦截（禁止访问）'],
    [{ match: { port: [25, 465, 587] }, outbound: 'block' }, '连接端口 25、465、587 时 → 拦截（禁止访问）'],
    [{ match: { domainSuffix: ['github.com'], port: [22] }, outbound: 'node:1' }, '访问 github.com 的端口 22 时 → 走 美国-洛杉矶-01'],
    [{ match: { ipCidr: ['1.1.1.1/32'] }, outbound: 'direct' }, '访问 1.1.1.1 时 → 直接连接（不走代理）'],
    [{ match: { portRange: ['8000:9000', ':100', '200:'] }, outbound: 'direct' }, '连接端口 8000–9000、100 及以下端口、200 及以上端口时 → 直接连接（不走代理）'],
    [{ match: { network: 'udp' }, outbound: 'block' }, '所有 UDP 连接 → 拦截（禁止访问）'],
    [{ match: { domainKeyword: ['google'] }, outbound: 'node:1' }, '访问含“google”的网站时 → 走 美国-洛杉矶-01'],
  ]
  for (const [r, want] of cases)
    assert.equal(describeRule(r, label), want)
})

test('pack rules read naturally', () => {
  const rules = RULE_PACKS.reduce<Rule[]>((acc, p) => addPack(acc, p, p.target === 'proxy' ? 'node:1' : p.target), [])
  const byNote = Object.fromEntries(rules.map(r => [r.note, describeCondition(r.match)]))
  assert.equal(byNote['局域网直连'], '访问内网地址等 4 个目标时')
  assert.equal(byNote['流媒体'], '访问 Netflix 等 5 个网站时')
  assert.equal(byNote.Telegram, '访问 Telegram、9 个 IP 段时')
  assert.ok(getPack('ai'))
})

test('friendly names and fallbacks', () => {
  assert.equal(geositeName('youtube'), 'YouTube')
  assert.equal(geositeName('foo'), 'foo 类网站')
  assert.equal(geoipName('private'), '内网 IP')
  assert.equal(geoipName('de'), 'DE 地区 IP')
  assert.equal(describeOutbound('node:9', () => 'X'), '走 X')
})

test('isPrivateCidr', () => {
  for (const c of ['10.0.0.0/8', '10.1.2.3/32', '172.16.0.0/12', '172.31.255.1/32', '192.168.1.0/24', '100.64.0.0/10', '169.254.0.0/16', '127.0.0.1/32', 'fc00::/7', 'fe80::/10', 'fd12::1/128'])
    assert.ok(isPrivateCidr(c), c)
  for (const c of ['8.8.8.8/32', '172.32.0.0/16', '10.0.0.0/7', '0.0.0.0/0', '2001:db8::/32', '91.108.4.0/22'])
    assert.ok(!isPrivateCidr(c), c)
})
