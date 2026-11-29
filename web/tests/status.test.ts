import assert from 'node:assert/strict'
import { test } from 'node:test'
import { deviceTone } from '../src/utils/status.ts'

const NOW = Date.parse('2026-01-01T12:00:00Z')
const iso = (msAgo: number) => new Date(NOW - msAgo).toISOString()
const failed = (msAgo: number) => ({ ok: false, checkedAt: iso(msAgo) }) as never

test('deviceTone: basics', () => {
  assert.equal(deviceTone({ enabled: false, access: 'proxy' }, undefined, NOW).label, '已停用')
  assert.equal(deviceTone({ enabled: true, access: 'proxy' }, undefined, NOW).label, '暂无连接')
  assert.equal(deviceTone({ enabled: true, access: 'proxy' }, { online: true, connections: 0 }, NOW).label, '使用中')
  assert.equal(deviceTone({ enabled: true, access: 'gateway' }, { online: false, connections: 0 }, NOW).label, '没看到流量')
})

test('deviceTone: a recent failed check wins over the check\'s own traffic', () => {
  const act = { online: true, connections: 0, lastSeen: iso(3 * 60_000 - 5_000) }
  assert.deepEqual(deviceTone({ enabled: true, access: 'proxy', lastCheck: failed(3 * 60_000) }, act, NOW), { tone: 'warn', label: '检测失败' })
  // real traffic well after the check → activity again
  assert.equal(deviceTone({ enabled: true, access: 'proxy', lastCheck: failed(10 * 60_000) }, { online: true, connections: 2, lastSeen: iso(0) }, NOW).label, '使用中')
  // an old failed check no longer decides
  assert.equal(deviceTone({ enabled: true, access: 'proxy', lastCheck: failed(60 * 60_000) }, undefined, NOW).label, '暂无连接')
  assert.equal(deviceTone({ enabled: false, access: 'proxy', lastCheck: failed(0) }, undefined, NOW).label, '已停用')
})
