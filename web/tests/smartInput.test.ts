import assert from 'node:assert/strict'
import { test } from 'node:test'
import { classify, classifyToken, isIPOrCIDR, itemsToMatch, mixWarning, splitTokens } from '../src/utils/smartInput.ts'

type Pair = [string, string]
const pairs = (input: string): Pair[] | string => {
  const r = classifyToken(input)
  return Array.isArray(r) ? r.map(i => [i.category, i.value] as Pair) : `ERR ${r.error}`
}

test('classifyToken table', () => {
  const ok: Array<[string, Pair[]]> = [
    ['openai.com', [['domainSuffix', 'openai.com']]],
    ['OpenAI.COM', [['domainSuffix', 'openai.com']]],
    ['www.google.com', [['domainSuffix', 'google.com']]],
    ['www.co.uk', [['domainSuffix', 'www.co.uk']]],
    ['www.example.co.uk', [['domainSuffix', 'example.co.uk']]],
    ['*.github.com', [['domainSuffix', 'github.com']]],
    ['.github.com', [['domainSuffix', 'github.com']]],
    ['api.openai.com.', [['domainSuffix', 'api.openai.com']]],
    ['例子.中国', [['domainSuffix', 'xn--fsqu00a.xn--fiqs8s']]],
    ['https://chat.openai.com/c/123?x=1', [['domainSuffix', 'chat.openai.com']]],
    ['https://www.youtube.com/watch?v=1', [['domainSuffix', 'youtube.com']]],
    ['https://github.com:8443/a', [['domainSuffix', 'github.com'], ['port', '8443']]],
    ['http://1.2.3.4:8080/', [['ipCidr', '1.2.3.4/32'], ['port', '8080']]],
    ['http://[2001:db8::1]/', [['ipCidr', '2001:db8::1/128']]],
    ['openai.com/chat', [['domainSuffix', 'openai.com']]],
    ['github.com:22', [['domainSuffix', 'github.com'], ['port', '22']]],
    ['[::1]:8080', [['ipCidr', '::1/128'], ['port', '8080']]],
    ['geosite:netflix', [['geosite', 'netflix']]],
    ['GEOSITE:category-ads-all', [['geosite', 'category-ads-all']]],
    ['geosite:geolocation-!cn', [['geosite', 'geolocation-!cn']]],
    ['geoip:cn', [['geoip', 'cn']]],
    ['geoip：private', [['geoip', 'private']]],
    ['关键词:google', [['domainKeyword', 'google']]],
    ['关键词：google', [['domainKeyword', 'google']]],
    ['keyword:tiktok', [['domainKeyword', 'tiktok']]],
    ['full:api.openai.com', [['domain', 'api.openai.com']]],
    ['domain:openai.com', [['domainSuffix', 'openai.com']]],
    ['1.1.1.1', [['ipCidr', '1.1.1.1/32']]],
    ['2001:DB8:0:0::1', [['ipCidr', '2001:db8::1/128']]],
    ['::1', [['ipCidr', '::1/128']]],
    ['10.0.0.0/8', [['ipCidr', '10.0.0.0/8']]],
    ['fc00::/7', [['ipCidr', 'fc00::/7']]],
    ['443', [['port', '443']]],
    ['8000-9000', [['portRange', '8000:9000']]],
    ['8000:9000', [['portRange', '8000:9000']]],
    ['9000~8000', [['portRange', '8000:9000']]],
    ['80-80', [['port', '80']]],
  ]
  for (const [input, want] of ok)
    assert.deepEqual(pairs(input), want, input)

  const bad: Array<[string, RegExp]> = [
    ['google', /关键词:google/],
    ['0', /1–65535/],
    ['70000', /1–65535/],
    ['1-70000', /1–65535/],
    ['10.0.0.0/33', /32/],
    ['::/129', /128/],
    ['256.1.1.1', /无法识别/],
    ['geosite:', /分类名/],
    ['geosite:Net Flix'.replace(' ', '$'), /只能包含/],
    ['关键词:', /词语/],
    ['github.com:99999', /1–65535/],
    ['hello world!', /无法识别/],
    ['full:nope', /有效的域名/],
  ]
  for (const [input, re] of bad) {
    const r = pairs(input)
    assert.equal(typeof r, 'string', `${input} should fail, got ${JSON.stringify(r)}`)
    assert.match(r as string, re, input)
  }
})

test('www hint explains the stripped prefix', () => {
  const r = classifyToken('www.google.com')
  assert.ok(Array.isArray(r))
  assert.match(r[0]!.hint ?? '', /去掉 www/)
})

test('splitTokens handles pasted lists and prefix spacing', () => {
  assert.deepEqual(splitTokens('openai.com, claude.ai，gemini.google.com\nx.ai;grok.com、cursor.sh'), [
    'openai.com',
    'claude.ai',
    'gemini.google.com',
    'x.ai',
    'grok.com',
    'cursor.sh',
  ])
  assert.deepEqual(splitTokens('关键词: google  geosite : netflix'), ['关键词:google', 'geosite:netflix'])
  assert.deepEqual(splitTokens('"openai.com"  (github.com)'), ['openai.com', 'github.com'])
  assert.deepEqual(splitTokens('   '), [])
})

test('classify dedupes and collects errors', () => {
  const r = classify('openai.com www.openai.com https://openai.com/ foo 443 443')
  assert.deepEqual(r.items.map(i => [i.category, i.value]), [['domainSuffix', 'openai.com'], ['port', '443']])
  assert.equal(r.errors.length, 1)
  assert.equal(r.errors[0]!.input, 'foo')
})

test('itemsToMatch groups by category, ports as numbers', () => {
  const r = classify('openai.com 1.1.1.1 geosite:google 443 8000-9000 关键词:ai')
  assert.deepEqual(itemsToMatch(r.items), {
    domainSuffix: ['openai.com'],
    ipCidr: ['1.1.1.1/32'],
    geosite: ['google'],
    port: [443],
    portRange: ['8000:9000'],
    domainKeyword: ['ai'],
  })
})

test('mixWarning flags destination AND port', () => {
  assert.equal(mixWarning(classify('openai.com').items), null)
  assert.equal(mixWarning(classify('443 25').items), null)
  assert.ok(mixWarning(classify('github.com 22').items))
})

test('classify keeps spaced port ranges together', () => {
  for (const s of ['8000 - 9000', '8000 ~ 9000', '8000～9000']) {
    const r = classify(s)
    assert.deepEqual(r.errors, [], s)
    assert.deepEqual(r.items.map(i => [i.category, i.value]), [['portRange', '8000:9000']], s)
  }
  // two IPs separated by a dash are not a port range
  assert.ok(classify('1.1.1.1 - 2.2.2.2').items.filter(i => i.category === 'ipCidr').length === 2)
})

test('classify accepts bracketed IPv6 with port', () => {
  for (const [s, ip, port] of [['[::1]:8080', '::1/128', '8080'], ['[2001:db8::1]:443', '2001:db8::1/128', '443']] as const) {
    const r = classify(s)
    assert.deepEqual(r.errors, [], s)
    assert.deepEqual(r.items.map(i => i.value), [ip, port], s)
  }
  assert.deepEqual(classify('[::1]').items.map(i => i.value), ['::1/128'])
})

test('isIPOrCIDR: trusted proxy entries', () => {
  for (const ok of ['127.0.0.1', '::1', '192.168.1.0/24', ' 10.0.0.5 ', 'fd00::/64', '::ffff:10.1.2.3', '::ffff:10.1.2.0/120', '0.0.0.0/1', '::ffff:0:1:2/64', '::ffff:1:2:3:4/64'])
    assert.equal(isIPOrCIDR(ok), true, ok)
  for (const bad of ['', 'x', '256.1.1.1', '1.2.3.4/33', '0.0.0.0/0', '::/0', '1.2.3.4/24/1', 'localhost', '1.2.3.4:80', 'fe80::1%eth0', '010.0.0.1', '10.0.0.0/08', '::ffff:1.2.3.4/90', '0:0:0:0:0:ffff:1.2.3.4/64', '0:0:0:0:0:ffff:1.2.3.4/96', `1::${'0:'.repeat(30)}1`])
    assert.equal(isIPOrCIDR(bad), false, bad)
})
