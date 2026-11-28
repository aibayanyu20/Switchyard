import type { Node } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { detectImportInput, isHttpProxyLink, fastestNode, formatBytes, preferredNodeRef, protocolCounts, urlHost, usageSummary } from '../src/components/nodes/nodeUtils.ts'

function n(id: number, latencyMs: number | null, enabled = true, protocol = 'vless'): Node {
  return { id, name: `n${id}`, source: '', protocol, server: 'x', port: 1, transport: '', security: '', outbound: {}, shareLink: '', enabled, latencyMs, latencyAt: null, createdAt: '', updatedAt: '' }
}

test('fastestNode skips disabled, untested and failed nodes', () => {
  assert.equal(fastestNode([]), undefined)
  assert.equal(fastestNode([n(1, null), n(2, -1)]), undefined)
  assert.equal(fastestNode([n(1, 300), n(2, 80, false), n(3, 120), n(4, -1)])?.id, 3)
})

test('preferredNodeRef', () => {
  const ns = [n(1, 300), n(2, 90), n(3, 50, false)]
  assert.equal(preferredNodeRef(ns, 'node:1'), 'node:1')
  assert.equal(preferredNodeRef(ns, 'node:3'), 'node:2') // disabled -> fastest
  assert.equal(preferredNodeRef(ns, 'node:99'), 'node:2') // deleted
  assert.equal(preferredNodeRef(ns, 'direct'), 'node:2')
  assert.equal(preferredNodeRef([n(5, null), n(6, null)], null), 'node:5') // untested -> first enabled
  assert.equal(preferredNodeRef([n(5, 10, false)]), null)
})

test('protocolCounts', () => {
  assert.deepEqual(protocolCounts([n(1, 0, true, 'trojan'), n(2, 0), n(3, 0), n(4, 0, true, '')]), [
    { protocol: 'vless', count: 2 },
    { protocol: 'trojan', count: 1 },
    { protocol: '未知', count: 1 },
  ])
})

test('formatBytes', () => {
  assert.equal(formatBytes(0), '0 B')
  assert.equal(formatBytes(512), '512 B')
  assert.equal(formatBytes(1536), '1.50 KB')
  assert.equal(formatBytes(100 * 1024 ** 3), '100 GB')
  assert.equal(formatBytes(12.34 * 1024 ** 3), '12.3 GB')
})

test('usageSummary', () => {
  const now = Date.UTC(2026, 10, 28)
  const s = usageSummary({ upload: 1024 ** 3, download: 9 * 1024 ** 3, total: 100 * 1024 ** 3, expire: now / 1000 + 3.5 * 86400 }, now)
  assert.equal(s.percent, 10)
  assert.equal(s.usedText, '10.0 GB')
  assert.equal(s.totalText, '100 GB')
  assert.equal(s.daysLeft, 3)
  assert.equal(s.expired, false)
  assert.match(s.expireText, /^\d{4}-\d{2}-\d{2}$/)
  const none = usageSummary({ upload: 0, download: 0, total: 0, expire: 0 }, now)
  assert.equal(none.hasTraffic, false)
  assert.equal(none.expireText, '')
  assert.equal(none.daysLeft, null)
  const over = usageSummary({ upload: 0, download: 200, total: 100, expire: now / 1000 - 10 }, now)
  assert.equal(over.percent, 100)
  assert.equal(over.expired, true)
})

test('urlHost / detectImportInput', () => {
  assert.equal(urlHost('https://sub.example.com/api?token=1'), 'sub.example.com')
  assert.equal(urlHost('vless://abc@x:1'), '')
  assert.equal(urlHost('nope'), '')
  assert.equal(detectImportInput(''), 'empty')
  assert.equal(detectImportInput(' https://sub.example.com/x '), 'url')
  assert.equal(detectImportInput('vless://a@b:1\ntrojan://c@d:2'), 'links')
  assert.equal(detectImportInput('dmxlc3M6Ly9h'), 'other')
  // HTTP proxy share links are nodes, not subscriptions
  assert.equal(detectImportInput('http://user:pass@1.2.3.4:8080'), 'links')
  assert.equal(detectImportInput('https://u:p@proxy.example.com:443#my-node'), 'links')
  assert.equal(detectImportInput('https://proxy.example.com:443#my-node'), 'links')
  assert.equal(detectImportInput('https://sub.example.com/sub#x'), 'url')
  assert.equal(detectImportInput('https://sub.example.com/?token=1'), 'url')
})

test('isHttpProxyLink', () => {
  assert.equal(isHttpProxyLink('http://user:pass@1.2.3.4:8080'), true)
  assert.equal(isHttpProxyLink('https://sub.example.com/api/v1/client/subscribe?token=abc'), false)
  assert.equal(isHttpProxyLink('vless://a@b:1'), false)
  assert.equal(isHttpProxyLink('nope'), false)
})
