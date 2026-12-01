// v0.16 live device speed: formatting, the list/header pair and the sparkline path.
import type { DeviceActivity } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { formatSpeed, sparkPath, speedActive, speedPair } from '../src/utils/speed.ts'

const act = (p: Partial<DeviceActivity> = {}): DeviceActivity => ({ online: true, connections: 1, upload: 0, download: 0, lastSeen: '', ...p })

test('formatSpeed uses 1024-based units and handles bad input', () => {
  assert.equal(formatSpeed(0), '0 B/s')
  assert.equal(formatSpeed(-5), '0 B/s')
  assert.equal(formatSpeed(Number.NaN), '0 B/s')
  assert.equal(formatSpeed(undefined), '0 B/s')
  assert.equal(formatSpeed(512), '512 B/s')
  assert.equal(formatSpeed(12.4 * 1024), '12 KB/s')
  assert.equal(formatSpeed(1.2 * 1024 * 1024), '1.2 MB/s')
})

test('speedPair: null when missing or offline, idle when both rates are 0', () => {
  assert.equal(speedPair(undefined), null)
  assert.equal(speedPair(act({ online: false, upRate: 100 })), null)
  assert.deepEqual(speedPair(act()), { up: '0 B/s', down: '0 B/s', idle: true })
  assert.deepEqual(speedPair(act({ upRate: 1270, downRate: 1258291 })), { up: '1.2 KB/s', down: '1.2 MB/s', idle: false })
})

test('speedActive: only while the device has connections or traffic', () => {
  assert.equal(speedActive(undefined), false)
  assert.equal(speedActive(act({ online: false })), false)
  assert.equal(speedActive(act({ connections: 0 })), false)
  assert.equal(speedActive(act({ connections: 0, downRate: 10 })), true)
  assert.equal(speedActive(act({ connections: 2 })), true)
})

test('sparkPath scales both series to a shared max (at least 1 KB/s)', () => {
  assert.equal(sparkPath([], 96, 24, 'down'), '')
  assert.equal(sparkPath([{ up: 1, down: 1, at: 'a' }], 96, 24, 'down'), '')
  const s = [
    { up: 0, down: 0, at: 'a' },
    { up: 2048, down: 4096, at: 'b' },
    { up: 0, down: 2048, at: 'c' },
  ]
  // x spans 0..96, y = 1 + 22 * (1 - v/max)
  assert.equal(sparkPath(s, 96, 24, 'down'), '0,23 48,1 96,12')
  assert.equal(sparkPath(s, 96, 24, 'up'), '0,23 48,12 96,23')
  // idle: flat at the bottom, not scaled up to full height
  const idle = [{ up: 10, down: 10, at: 'a' }, { up: 10, down: 10, at: 'b' }]
  for (const p of sparkPath(idle, 96, 24, 'down').split(' '))
    assert.ok(Number(p.split(',')[1]) > 22)
})
