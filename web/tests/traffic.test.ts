// v0.16 流量统计 / 流量额度: formatters, counting mode, thresholds, period, quota view, rate history.
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { bytesToGb, formatBytes, formatPercent, formatRate, gbToBytes, periodLabel } from '../src/utils/format.ts'
import {
  areaPath,
  clampResetDay,
  daysUntil,
  formatGb,
  GIB,
  modeChip,
  modeSuffix,
  normalizeMode,
  normalizeWarnPercents,
  parseTrafficRef,
  periodFor,
  pushSample,
  quotaFormOf,
  quotaFormProblem,
  quotaLevelFor,
  quotaView,
  rateMax,
  ratePoints,
  refLabel,
  topLiveNodes,
  usedByMode,
  warnPercentsOf,
} from '../src/utils/traffic.ts'

test('formatBytes / formatRate / formatPercent', () => {
  assert.equal(formatBytes(0), '0 B')
  assert.equal(formatBytes(-1), '0 B')
  assert.equal(formatBytes(undefined), '0 B')
  assert.equal(formatBytes(512), '512 B')
  assert.equal(formatBytes(1536), '1.5 KB')
  assert.equal(formatBytes(12.4 * 1024 * 1024), '12 MB')
  assert.equal(formatBytes(1000 * GIB), '1000 GB')
  assert.equal(formatBytes(2 * 1024 * GIB), '2.0 TB')
  assert.equal(formatRate(3.2 * 1024 * 1024), '3.2 MB/s')
  assert.equal(formatRate(null), '0 B/s')
  assert.equal(formatPercent(31.4), '31%')
  assert.equal(formatPercent(0.314, true), '31%')
  assert.equal(formatPercent(0.4), '<1%')
  assert.equal(formatPercent(0), '0%')
})

test('gbToBytes / bytesToGb round-trip', () => {
  assert.equal(gbToBytes(1), GIB)
  assert.equal(gbToBytes(0), 0)
  assert.equal(gbToBytes(-3), 0)
  assert.equal(bytesToGb(1.5 * GIB), 1.5)
  assert.equal(bytesToGb(0), 0)
})

test('counting mode: in = rx, out = tx, both = sum', () => {
  assert.equal(usedByMode('both', 10, 5), 15)
  assert.equal(usedByMode('out', 10, 5), 5)
  assert.equal(usedByMode('in', 10, 5), 10)
  assert.equal(usedByMode(undefined, 10, -5), 10)
  assert.equal(normalizeMode('weird'), 'both')
  assert.equal(modeChip('out'), '只计出站')
  assert.equal(modeChip('both'), '')
  assert.equal(modeSuffix('in'), '（只计入站）')
  assert.equal(modeSuffix(null), '')
})

test('warn thresholds: validated, deduplicated as an error, sorted, at most 4', () => {
  assert.deepEqual(normalizeWarnPercents([95, 80]), { ok: true, value: [80, 95] })
  assert.deepEqual(normalizeWarnPercents([]), { ok: true, value: [] })
  assert.equal(normalizeWarnPercents([0]).ok, false)
  assert.equal(normalizeWarnPercents([100]).ok, false)
  assert.equal(normalizeWarnPercents([50.5]).ok, false)
  assert.equal(normalizeWarnPercents([80, 80]).ok, false)
  assert.equal(normalizeWarnPercents([10, 20, 30, 40, 50]).ok, false)
  assert.deepEqual(warnPercentsOf(undefined), [80, 95])
  assert.deepEqual(warnPercentsOf([90]), [90])
  assert.deepEqual(warnPercentsOf([200]), [80, 95])
})

test('quota level mirrors the server: last threshold and 100 % are critical', () => {
  const t = [80, 95]
  assert.equal(quotaLevelFor(10, t), 'ok')
  assert.equal(quotaLevelFor(80, t), 'warn')
  assert.equal(quotaLevelFor(94.9, t), 'warn')
  assert.equal(quotaLevelFor(95, t), 'crit')
  assert.equal(quotaLevelFor(100, []), 'crit')
  assert.equal(quotaLevelFor(50, [], true), 'warn')
  assert.equal(quotaLevelFor(0, t), 'ok')
})

test('billing period: UTC reset day, previous month before the day', () => {
  const now = Date.UTC(2026, 10, 30, 12) // 2026-11-30
  const p = periodFor(5, now)
  assert.equal(p.start.toISOString(), '2026-11-05T00:00:00.000Z')
  assert.equal(p.end.toISOString(), '2026-12-05T00:00:00.000Z')
  assert.equal(periodLabel(p.start, p.end), '11/5–12/4')
  const q = periodFor(5, Date.UTC(2026, 0, 3))
  assert.equal(q.start.toISOString(), '2025-12-05T00:00:00.000Z')
  assert.equal(periodLabel('2026-11-01T00:00:00Z', '2026-12-01T00:00:00Z'), '11/1–11/30')
  assert.equal(periodLabel(null, '2026-12-01T00:00:00Z'), '')
  assert.equal(clampResetDay(31), 28)
  assert.equal(clampResetDay(0), 1)
  assert.equal(daysUntil('2026-12-05T00:00:00Z', now), 5)
  assert.equal(daysUntil('2026-11-01T00:00:00Z', now), 0)
})

test('quotaView: label, bar, projection and the server level', () => {
  const v = quotaView({ used: 312 * GIB, quota: 1000 * GIB, projected: 920 * GIB, mode: 'out' })
  assert.equal(v.has, true)
  assert.equal(v.pct, 31)
  assert.equal(v.label, '已用 312 GB / 额度 1000 GB')
  assert.equal(v.projectionText, '按目前速度本期约 920 GB')
  assert.equal(v.projectedOver, false)
  assert.equal(v.chip, '只计出站')
  assert.equal(v.level, 'ok')
  const over = quotaView({ used: 960 * GIB, quota: 1000 * GIB, projected: 1200 * GIB })
  assert.equal(over.level, 'crit')
  assert.equal(over.tone, 'bad')
  assert.equal(over.projectedOver, true)
  assert.equal(over.projectedPct, 100)
  const server = quotaView({ used: 1, quota: 1000 * GIB, level: 'warn' })
  assert.equal(server.level, 'warn')
  const none = quotaView({ used: 5 * GIB, quota: 0 })
  assert.equal(none.has, false)
  assert.equal(none.label, '已用 5.0 GB')
  assert.equal(none.pct, 0)
  assert.equal(quotaView({ used: 2000 * GIB, quota: 1000 * GIB }).pct, 100)
  assert.equal(formatGb(1000 * GIB), '1000 GB')
  assert.equal(formatGb(1.5 * GIB), '1.5 GB')
})

test('quota form: defaults from older servers, validation', () => {
  const f = quotaFormOf({ trafficQuotaGb: 1000, trafficResetDay: 5 })
  assert.deepEqual(f, { quotaGb: 1000, trafficMode: 'both', warnPercents: [80, 95], resetDay: 5 })
  assert.deepEqual(quotaFormOf(null), { quotaGb: 0, trafficMode: 'both', warnPercents: [80, 95], resetDay: 1 })
  assert.equal(quotaFormProblem(f), '')
  assert.notEqual(quotaFormProblem({ ...f, warnPercents: [120] }), '')
  assert.notEqual(quotaFormProblem({ ...f, quotaGb: -1 }), '')
  assert.notEqual(quotaFormProblem({ ...f, resetDay: 29 }), '')
})

test('rate history: dedupe on polledAt, capped ring, chart geometry', () => {
  let buf: readonly { at: string, up: number, down: number }[] = []
  buf = pushSample(buf, { at: 'a', up: 1, down: 2 }, 3)
  const same = pushSample(buf, { at: 'a', up: 9, down: 9 }, 3)
  assert.equal(same, buf)
  assert.equal(pushSample(buf, { at: '', up: 1, down: 1 }), buf)
  for (const at of ['b', 'c', 'd'])
    buf = pushSample(buf, { at, up: 1, down: -5 }, 3)
  assert.deepEqual(buf.map(s => s.at), ['b', 'c', 'd'])
  assert.equal(buf[2]!.down, 0)
  assert.equal(rateMax([]), 1024)
  assert.equal(rateMax([{ at: 'x', up: 4096, down: 10 }]), 4096)
  assert.equal(ratePoints([{ at: 'x', up: 0, down: 0 }], 'down', 100, 10), '')
  // two samples in a 3-slot chart are right-aligned: x = 50 and 100
  const pts = ratePoints([{ at: 'x', up: 0, down: 0 }, { at: 'y', up: 0, down: 2048 }], 'down', 100, 10, 3)
  assert.equal(pts, '50,9 100,1')
  assert.equal(areaPath(pts, 10), 'M50,10 L50,9 L100,1 L100,10 Z')
  assert.equal(areaPath('', 10), '')
})

test('refs: parse, label (deleted nodes stay readable), top live nodes', () => {
  assert.deepEqual(parseTrafficRef('node:12'), { kind: 'node', id: 12 })
  assert.deepEqual(parseTrafficRef('relay:3'), { kind: 'relay', id: 3 })
  assert.deepEqual(parseTrafficRef('direct'), { kind: 'direct', id: 0 })
  assert.equal(parseTrafficRef('node:x'), null)
  const names = { node: (id: number) => (id === 1 ? '东京-1' : undefined), relay: () => undefined }
  assert.equal(refLabel('node:1', names), '东京-1')
  assert.equal(refLabel('node:9', names), '已删除的节点 #9')
  assert.equal(refLabel('relay:3', names), '中转机 #3')
  assert.equal(refLabel('direct', names), '直连')
  assert.equal(refLabel('unattributed', names), '短连接 / 未归属')
  const s = (upRate: number, downRate: number, today = 0, connections = 0) => ({ upRate, downRate, connections, today: { up: 0, down: today } })
  const top = topLiveNodes({
    'node:1': s(0, 0, 500),
    'node:2': s(10, 100),
    'direct': s(0, 50),
    'node:3': s(0, 0, 0),
    'unattributed': s(999, 999),
  }, 5)
  assert.deepEqual(top.map(r => r.ref), ['node:2', 'direct', 'node:1'])
  assert.equal(topLiveNodes(null).length, 0)
  assert.equal(topLiveNodes({ 'node:1': s(1, 1), 'node:2': s(2, 2) }, 1)[0]!.ref, 'node:2')
})
