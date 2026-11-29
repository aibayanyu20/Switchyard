import assert from 'node:assert/strict'
import { test } from 'node:test'
import { bucketStarts, buildChart, labelIndices, MAX_SERIES, niceCeil, OTHER_ID, stackRects, yAxis } from '../src/utils/usageChart.ts'

test('niceCeil picks 1/2/2.5/5 x 10^n', () => {
  assert.equal(niceCeil(0), 0)
  assert.equal(niceCeil(1), 1)
  assert.equal(niceCeil(1.2), 2)
  assert.equal(niceCeil(2.2), 2.5)
  assert.equal(niceCeil(3), 5)
  assert.equal(niceCeil(7), 10)
  assert.equal(niceCeil(120), 200)
})

test('yAxis covers the max with even ticks', () => {
  assert.deepEqual(yAxis(0), { max: 0, ticks: [0] })
  const a = yAxis(950)
  assert.ok(a.max >= 950)
  assert.equal(a.ticks[0], 0)
  assert.equal(a.ticks.at(-1), a.max)
  const steps = a.ticks.slice(1).map((v, i) => v - a.ticks[i]!)
  assert.ok(steps.every(s => Math.abs(s - steps[0]!) < 1e-6))
  assert.ok(a.ticks.length <= 6)
})

test('bucketStarts spans [from, to)', () => {
  const b = bucketStarts('2026-11-28T00:00:00Z', '2026-11-28T03:00:00Z', 3600)
  assert.equal(b.length, 3)
  assert.equal(b[1]! - b[0]!, 3600_000)
  assert.deepEqual(bucketStarts('x', 'y', 3600), [])
})

test('buildChart stacks series into buckets and respects hidden', () => {
  const series = [
    { key: 1, name: 'A', points: [{ at: '2026-11-28T00:00:00Z', up: 10, down: 20 }, { at: '2026-11-28T02:00:00Z', up: 0, down: 5 }] },
    { key: 2, name: 'B', points: [{ at: '2026-11-28T00:30:00Z', up: 1, down: 1 }, { at: '2026-11-29T00:00:00Z', up: 99, down: 99 }] },
  ]
  const m = buildChart(series, '2026-11-28T00:00:00Z', '2026-11-28T03:00:00Z', 3600)
  assert.equal(m.buckets.length, 3)
  assert.deepEqual(m.buckets[0]!.values, { 1: 30, 2: 2 })
  assert.equal(m.buckets[0]!.total, 32)
  assert.equal(m.buckets[2]!.total, 5)
  assert.ok(m.max >= 32)
  assert.equal(m.series[0]!.id, '2') // B's total (200) is bigger, out-of-range point still counted in total
  const h = buildChart(series, '2026-11-28T00:00:00Z', '2026-11-28T03:00:00Z', 3600, new Set(['1']))
  assert.equal(h.buckets[0]!.total, 2)
  assert.equal(h.series.length, 2)
})

test('buildChart merges the rest into 其他', () => {
  const series = Array.from({ length: MAX_SERIES + 3 }, (_, i) => ({ key: i + 1, name: `S${i}`, points: [{ at: '2026-11-28T00:00:00Z', up: 100 - i, down: 0 }] }))
  const m = buildChart(series, '2026-11-28T00:00:00Z', '2026-11-28T01:00:00Z', 3600)
  assert.equal(m.series.length, MAX_SERIES)
  assert.equal(m.series.at(-1)!.id, OTHER_ID)
  assert.equal(m.buckets[0]!.total, series.reduce((n, s) => n + s.points[0]!.up, 0))
})

test('stackRects stacks bottom-up and skips zeros', () => {
  const series = [{ id: 'a', name: 'a', total: 0, color: 0 }, { id: 'b', name: 'b', total: 0, color: 1 }, { id: 'c', name: 'c', total: 0, color: 2 }]
  const r = stackRects({ at: 0, values: { a: 50, c: 50 }, total: 100 }, series, 200, 0, 10, 100)
  assert.equal(r.length, 2)
  assert.equal(r[0]!.y, 75)
  assert.equal(r[0]!.h, 25)
  assert.equal(r[1]!.y, 50)
  assert.deepEqual(stackRects({ at: 0, values: {}, total: 0 }, series, 0, 0, 10, 100), [])
})

test('labelIndices thins labels', () => {
  assert.deepEqual(labelIndices(3), [0, 1, 2])
  assert.equal(labelIndices(168, 6).length, 6)
  assert.deepEqual(labelIndices(0), [])
})

test('yAxis uses 1024-based units for bytes', () => {
  const a = yAxis(3.7 * 1024 ** 3)
  assert.equal(a.ticks[1], 1024 ** 3)
  assert.ok(a.max >= 3.7 * 1024 ** 3)
})
