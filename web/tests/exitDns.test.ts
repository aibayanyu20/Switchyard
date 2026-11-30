import assert from 'node:assert/strict'
import { test } from 'node:test'
import { CUSTOM_KEY, exitDnsKey, exitDnsLabel, exitDnsProblem } from '../src/utils/exitDns.ts'

test('exit dns: values map to presets', () => {
  assert.equal(exitDnsKey(''), 'system')
  assert.equal(exitDnsKey(undefined), 'system')
  assert.equal(exitDnsKey(' 1.1.1.1 '), 'cloudflare')
  assert.equal(exitDnsKey('tls://1.1.1.1'), CUSTOM_KEY)
  assert.equal(exitDnsLabel('8.8.8.8'), 'Google 8.8.8.8')
  assert.equal(exitDnsLabel('https://dns.google/dns-query'), 'https://dns.google/dns-query')
})

test('exit dns: accepts what the server accepts', () => {
  for (const ok of ['1.1.1.1', '1.1.1.1:53', '[2001:4860:4860::8888]:53', '2606:4700:4700::1111', 'tls://dns.google', 'https://doh.pub/dns-query', 'https://dns.google/resolve', 'quic://94.140.14.14', 'h3://dns.google/dns-query', 'udp://8.8.8.8:5353'])
    assert.equal(exitDnsProblem(ok), '', ok)
})

test('exit dns: rejects bad values with a Chinese reason', () => {
  for (const bad of ['', 'ftp://1.1.1.1', 'tls://1.1.1.1/x', '1.1.1.1:0', '1.1.1.1:99999', 'https://', 'bad_host!', '256.1.1.1', '8.8.8', '1.1.1.1.1', 'tls://999.1.1.1:853', 'a b'])
    assert.notEqual(exitDnsProblem(bad), '', bad)
  assert.match(exitDnsProblem('dhcp://auto'), /不支持 dhcp:\/\//)
})
