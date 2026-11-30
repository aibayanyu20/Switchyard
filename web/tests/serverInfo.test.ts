import assert from 'node:assert/strict'
import { test } from 'node:test'
import { daysLeft, emptyServerInfo, expiryBadge, hasServerInfo, localDate } from '../src/utils/serverInfo.ts'

test('server info: days left and badges', () => {
  const today = new Date(2026, 10, 29, 15, 30) // 2026-11-29 local
  assert.equal(localDate(today), '2026-11-29')
  assert.equal(daysLeft('2026-11-29', today), 0)
  assert.equal(daysLeft('2026-12-06', today), 7)
  assert.equal(daysLeft('2026-11-27', today), -2)
  assert.equal(daysLeft('', today), null)
  assert.equal(daysLeft('2026-02-30', today), null)
  assert.equal(daysLeft('2026/12/01', today), null)
  assert.deepEqual(expiryBadge({ autoRenew: false, expiresAt: '2026-12-03' }, today), { text: '4 天后到期', tone: 'warn' })
  assert.deepEqual(expiryBadge({ autoRenew: true, expiresAt: '2026-12-03' }, today), { text: '4 天后到期 · 自动续费', tone: 'plain' })
  assert.deepEqual(expiryBadge({ autoRenew: true, expiresAt: '2026-11-27' }, today), { text: '已过期 2 天 · 自动续费', tone: 'bad' })
  assert.deepEqual(expiryBadge({ autoRenew: false, expiresAt: '2026-11-29' }, today), { text: '今天到期', tone: 'bad' })
  assert.deepEqual(expiryBadge({ autoRenew: false, expiresAt: '2026-12-20' }, today), { text: '21 天后到期', tone: 'plain' })
  assert.equal(expiryBadge({ autoRenew: false, expiresAt: '2027-06-01' }, today), null)
  assert.equal(expiryBadge(undefined, today), null)
  assert.equal(hasServerInfo(emptyServerInfo()), false)
  assert.equal(hasServerInfo({ autoRenew: true }), true)
})
