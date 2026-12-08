import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import {
  ALERT_QUIET_DEFAULT_HOURS,
  ALERT_QUIET_OPTIONS,
  alertQuietText,
  alertResolvedText,
} from '../src/utils/subscriptions.ts'

// v0.36 「标记已处理」 keeps the same reminder quiet (24 小时 by default, ▾ 7 / 30 天): the checks
// used to raise it again at their next run (~15 min), so a handled 疑似共享 kept coming back.

test('quiet options: 24 小时 first, within the server cap (30 天)', () => {
  assert.equal(ALERT_QUIET_DEFAULT_HOURS, 24)
  assert.equal(ALERT_QUIET_OPTIONS[0]!.hours, ALERT_QUIET_DEFAULT_HOURS)
  for (const o of ALERT_QUIET_OPTIONS) {
    assert.ok(o.hours >= 1 && o.hours <= 24 * 30, o.label)
    assert.ok(o.label.startsWith(alertQuietText(o.hours)), o.label)
  }
  assert.deepEqual(ALERT_QUIET_OPTIONS.map(o => o.label), ['24 小时内不再提醒', '7 天内不再提醒', '30 天内不再提醒'])
})

test('alertQuietText / alertResolvedText', () => {
  assert.equal(alertQuietText(24), '24 小时')
  assert.equal(alertQuietText(168), '7 天')
  assert.equal(alertQuietText(720), '30 天')
  assert.equal(alertQuietText(36), '36 小时')
  assert.equal(alertResolvedText(24, 'warn'), '已标记处理，24 小时内不再提醒这一条（情况变严重时仍会提醒）')
  // 严重 is already the top level: nothing to escalate to
  assert.equal(alertResolvedText(168, 'crit'), '已标记处理，7 天内不再提醒这一条')
})

test('AlertsList says how long a handled reminder stays quiet and offers longer', () => {
  const src = readFileSync(fileURLToPath(new URL('../src/components/usage/AlertsList.vue', import.meta.url)), 'utf8')
  assert.match(src, /内不再提醒这一条/)
  assert.match(src, /内不会再出现/)
  assert.match(src, /resolve\(a, Number\(key\)\)/)
  assert.match(src, /ALERT_QUIET_OPTIONS/)
})
