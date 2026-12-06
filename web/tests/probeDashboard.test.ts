// v0.31 我的服务器 probe dashboard: tiles, chips, sorting, the ping strip.
import type { Relay, ServerLiveStatus, ServerPing, ServerPingRound, UsageServerRow } from '../src/api/types.ts'
import type { ServerRowModel } from '../src/utils/probeDashboard.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  buildRow,
  chipCounts,
  chipMatch,
  compareRows,
  expiryBox,
  favFirst,
  highLoad,
  loadParts,
  loadText,
  lossText,
  parseFavIds,
  PING_ERR_VIA_RELAY,
  pingAria,
  pingPathLabel,
  pingPortLabel,
  pingSkipped,
  pingSlots,
  pingTickHeight,
  pingTickText,
  pingTone,
  quotaGbText,
  quotaMeter,
  quotaNearlyFull,
  roleMatch,
  rowOffline,
  searchMatch,
  shortBytes,
  sortValue,
  summarize,
  tileBytes,
  tileRate,
  uptimeText,
} from '../src/utils/probeDashboard.ts'

const GB = 1024 ** 3
const today = new Date(2026, 11, 5, 12, 0)

function server(p: Partial<Relay> = {}): Relay {
  return {
    id: 1,
    name: 'tokyo',
    host: '203.0.113.7',
    serverAddress: '',
    enabled: true,
    hasCredentials: true,
    hostKeyFingerprint: 'SHA256:x',
    status: 'ready',
    inbounds: [{ key: 'a', label: 'VLESS Reality', protocol: 'vless', port: 443, nodeId: 1 }],
    roleRelay: false,
    ...p,
  } as Relay
}

function live(p: Partial<ServerLiveStatus> = {}): ServerLiveStatus {
  return {
    online: true,
    at: '2026-12-05T10:00:00Z',
    cpu: 12.5,
    memUsed: 2 * GB,
    memTotal: 8 * GB,
    diskUsed: 10 * GB,
    diskTotal: 100 * GB,
    rxTotal: 3 * GB,
    txTotal: 1 * GB,
    rxRate: 2048,
    txRate: 1024,
    uptime: 5 * 86400 + 100,
    load1: 0.08,
    ...p,
  }
}

function usage(p: Partial<UsageServerRow> = {}): UsageServerRow {
  return {
    id: 1,
    name: 'tokyo',
    statsEnabled: true,
    trafficQuotaGb: 1000,
    trafficResetDay: 1,
    periodStart: '2026-12-01T00:00:00Z',
    periodTraffic: 100 * GB,
    periodUsed: 100 * GB,
    projected: 0,
    level: 'ok',
    rangeUsers: 0,
    lastOkAt: null,
    lastError: '',
    ...p,
  }
}

const round = (ms: number | null, lost = 0, sent = 3, at = '2026-12-05T10:00:00Z'): ServerPingRound => ({ at, ms, sent, lost })

function row(s: Partial<Relay> = {}, o: { live?: ServerLiveStatus, usage?: UsageServerRow, ping?: ServerPing, fav?: boolean, age?: number } = {}): ServerRowModel {
  return buildRow(server(s), { live: o.live, usage: o.usage, ping: o.ping, fav: !!o.fav, age: o.age ?? 0, today })
}

test('dashboard: byte and rate tiles', () => {
  assert.deepEqual(tileBytes(0), { value: '0', unit: 'B' })
  assert.deepEqual(tileBytes(Number.NaN), { value: '0', unit: 'B' })
  assert.deepEqual(tileBytes(512), { value: '512', unit: 'B' })
  assert.deepEqual(tileBytes(1536), { value: '1.5', unit: 'KB' })
  assert.deepEqual(tileBytes(1023.96 * 1024), { value: '1.0', unit: 'MB' })
  assert.deepEqual(tileBytes(54.7 * GB), { value: '54.7', unit: 'GB' })
  assert.deepEqual(tileRate(12.6 * 1024 ** 2), { value: '12.6', unit: 'MB/s' })
  assert.equal(shortBytes(405.7 * GB), '405.7 GB')
  assert.equal(shortBytes(-1), '0 B')
  // r14: at most three digits before the point (no 「1000.5 GB」 / 「1023.9 GB」 / 「1000 B」)
  assert.equal(shortBytes(1000.5 * GB), '0.98 TB')
  assert.equal(shortBytes(1023.9 * GB), '1.0 TB')
  assert.equal(shortBytes(999.96 * GB), '0.98 TB')
  assert.equal(shortBytes(999.4 * GB), '999.4 GB')
  assert.equal(shortBytes(999.6), '0.98 KB')
  assert.equal(shortBytes(10000 * GB), '9.8 TB')
  for (const n of [1, 999, 1000, 1023, 1024, 5e5, 1e6, 999.95 * 1024 ** 2, 1e9, 1e12, 1e15, 1e18]) {
    const v = tileBytes(n).value
    assert.ok(v.split('.')[0]!.length <= 3, `${n} → ${v}`)
  }
})

test('dashboard: uptime chip and load', () => {
  assert.equal(uptimeText(5 * 86400 + 3599), '在线 5 天')
  assert.equal(uptimeText(86400), '在线 1 天')
  assert.equal(uptimeText(86399), '在线 23 小时')
  assert.equal(uptimeText(3600), '在线 1 小时')
  assert.equal(uptimeText(3599), '在线 59 分钟')
  assert.equal(uptimeText(10), '在线 1 分钟')
  assert.equal(uptimeText(0), '在线 1 分钟')
  assert.equal(loadText({ load1: 0.01, load5: 0.04, load15: 0 }), '0.01 · 0.04 · 0.00')
  assert.equal(loadText({ load1: 2.009 }), '2.01')
  assert.deepEqual(loadParts({ load1: 0.01, load5: 0.04, load15: 0 }), { first: '0.01', rest: ' · 0.04 · 0.00' })
  assert.deepEqual(loadParts({ load1: 2.009 }), { first: '2.01', rest: '' })
})

test('dashboard: ping tones, slots and heights', () => {
  assert.equal(pingTone(round(149)), 'ok')
  assert.equal(pingTone(round(150)), 'warn')
  assert.equal(pingTone(round(299)), 'warn')
  assert.equal(pingTone(round(300)), 'bad')
  assert.equal(pingTone(round(40, 1)), 'bad', 'partial loss')
  assert.equal(pingTone(round(null, 3)), 'bad')
  assert.equal(pingTone(null), 'none')
  assert.equal(pingTone(undefined), 'none')

  const p: ServerPing = { kind: 'inbound', port: 443, every: 30, ms: 58, loss: 0, rounds: [round(61), round(58)] }
  const slots = pingSlots(p)
  assert.equal(slots.length, 30)
  assert.deepEqual(slots.slice(0, 28), Array.from({ length: 28 }).fill(null))
  assert.equal(slots[29]!.ms, 58)
  assert.equal(pingSlots(p, 1)[0]!.ms, 58)
  assert.equal(pingSlots(undefined, 10).length, 10)
  const many: ServerPing = { ...p, rounds: Array.from({ length: 35 }, (_, i) => round(i + 1)) }
  assert.equal(pingSlots(many)[0]!.ms, 6)

  // no data: a short stub; answered: a real bar from 10 px rising to the full 18 px at 300 ms;
  // all lost: full height (hatched in the SFC)
  assert.equal(pingTickHeight(null), 3)
  assert.equal(pingTickHeight(round(null, 3)), 18)
  assert.equal(pingTickHeight(round(0)), 10)
  assert.ok(pingTickHeight(round(10)) >= 10 && pingTickHeight(round(10)) < 10.5)
  assert.equal(pingTickHeight(round(150)), 14)
  assert.equal(pingTickHeight(round(300)), 18)
  assert.equal(pingTickHeight(round(900)), 18)
  assert.ok(pingTickHeight(round(40, 1)) >= 10, 'partial loss with an answer is a bar, not a stub')
  // compact (table, 14 px): same proportions
  assert.equal(pingTickHeight(round(450), 14), 14)
  assert.ok(Math.abs(pingTickHeight(round(0), 14) - 14 * 5 / 9) < 1e-9)
  assert.ok(pingTickHeight(null, 14) < pingTickHeight(round(0), 14))
})

test('dashboard: ping texts', () => {
  const at = '2026-12-05T10:00:00Z'
  const hms = new Date(at).toTimeString().slice(0, 8)
  assert.equal(pingTickText(round(58, 0, 3, at)), `${hms} · 58 ms · 丢包 0/3`)
  assert.equal(pingTickText({ ...round(null, 3, 3, at), error: '连接超时' }), `${hms} · 无应答 · 丢包 3/3 · 连接超时`)
  assert.equal(pingTickText({ ...round(42, 0, 3, at), error: '端口没有程序在监听（网络是通的）' }), `${hms} · 42 ms · 端口没有程序在监听（网络是通的）`)
  assert.equal(pingTickText(null), '没有数据')
  assert.equal(lossText(0), '0%')
  assert.equal(lossText(3.33), '3.3%')
  assert.equal(lossText(null), '—')
  assert.equal(pingPortLabel({ kind: 'ssh', port: 22 }), 'SSH 端口 22')
  assert.equal(pingPortLabel({ kind: 'relay', port: 32001 }), 'TCP 32001')
  assert.equal(pingPortLabel({ kind: 'none' }), '')
  assert.equal(pingAria({ kind: 'inbound', port: 443, every: 30, ms: 58, loss: 0, rounds: [round(58)] }), '从家里到这台服务器：现在 58 毫秒，最近 15 分钟丢包 0%')
})

test('dashboard: v0.31.2 kind via (home → 主中转 → exit)', () => {
  const at = '2026-12-05T10:00:00Z'
  const hms = new Date(at).toTimeString().slice(0, 8)
  const via: ServerPing = { kind: 'via', port: 26727, viaRelayId: 4, viaRelayName: '搬瓦工美国加州', every: 30, ms: 371, loss: 0, rounds: [{ ...round(371, 0, 3, at), relayMs: 160 }] }
  // the header names the relay, the port label stays the port (alerts use it)
  assert.equal(pingPathLabel(via), '经 搬瓦工美国加州 · TCP 26727')
  assert.equal(pingPortLabel(via), 'TCP 26727')
  assert.equal(pingPathLabel({ kind: 'via', port: 26727 }), '经 中转 · TCP 26727')
  assert.equal(pingPathLabel({ kind: 'inbound', port: 443 }), 'TCP 443')
  assert.equal(pingPathLabel({ kind: 'none' }), '')
  // tooltip: total, then the two legs (exit leg = total − relay leg, never negative)
  assert.equal(pingTickText(via.rounds[0]), `${hms} · 371 ms · 家里到中转 160 ms · 中转到出口 211 ms · 丢包 0/3`)
  // two medians: the relay leg can come out at or above the total; the split never reads as more than the total
  assert.equal(pingTickText({ ...round(150, 0, 3, at), relayMs: 160 }), `${hms} · 150 ms · 家里到中转 150 ms · 中转到出口 <1 ms · 丢包 0/3`)
  assert.equal(pingTickText({ ...round(1, 0, 3, at), relayMs: 2 }), `${hms} · 1 ms · 家里到中转 1 ms · 中转到出口 <1 ms · 丢包 0/3`)
  assert.equal(pingTickText({ ...round(150, 0, 3, at), relayMs: 149 }), `${hms} · 150 ms · 家里到中转 149 ms · 中转到出口 1 ms · 丢包 0/3`)
  assert.equal(pingTickText({ ...round(null, 3, 3, at), relayMs: 160, error: '连接超时' }), `${hms} · 无应答 · 丢包 3/3 · 家里到中转 160 ms · 连接超时`)
  // no relay leg known: as before
  assert.equal(pingTickText(round(58, 0, 3, at)), `${hms} · 58 ms · 丢包 0/3`)
  assert.match(pingAria(via), /^从家里经 搬瓦工美国加州 到这台服务器：现在 371 毫秒/)

  // a skipped round (sent 0): a grey stub, not loss
  const skip: ServerPingRound = { at, ms: null, sent: 0, lost: 0, error: '中转机的 SSH 不允许转发（AllowTcpForwarding），没法经它测' }
  assert.equal(pingSkipped(skip), true)
  assert.equal(pingSkipped(round(40)), false)
  assert.equal(pingTone(skip), 'none')
  assert.equal(pingTickHeight(skip), 3)
  assert.equal(pingTickText(skip), `${hms} · 没测 · 中转机的 SSH 不允许转发（AllowTcpForwarding），没法经它测`)
  const skipped: ServerPing = { ...via, ms: null, loss: null, rounds: [skip], error: skip.error }
  assert.match(pingAria(skipped), /最近一轮没测/)
  // not 离线, and sorts last (no measurement)
  const r = row({}, { ping: skipped })
  assert.equal(sortValue(r, 'ping'), null)
  assert.equal(chipMatch('offline', r, new Set()), false)
  // a skipped last round after measured ones: still 「no data」 for sorting, not the worst latency
  const after: ServerPing = { ...via, ms: null, loss: 0, rounds: [{ ...round(371, 0, 3, at), relayMs: 160 }, skip], error: skip.error }
  assert.equal(sortValue(row({}, { ping: after }), 'ping'), null)

  // only the relay did not answer: the exit is not 离线 (the relay is the one that is down)
  const relayDown: ServerPing = { ...via, ms: null, loss: 100, rounds: [{ ...round(null, 1, 1, at), error: PING_ERR_VIA_RELAY }], error: PING_ERR_VIA_RELAY }
  const noLive = row({ hasCredentials: false }, { ping: relayDown })
  assert.equal(noLive.probe.kind, 'none')
  assert.equal(rowOffline(noLive), false)
  // the exit itself not answering through the relay: 离线 as before
  const exitDown: ServerPing = { ...via, ms: null, loss: 100, rounds: [{ ...round(null, 1, 1, at), error: '连接超时' }], error: '连接超时' }
  assert.equal(rowOffline(row({ hasCredentials: false }, { ping: exitDown })), true)
})

test('dashboard: high load and nearly-full quota thresholds', () => {
  const hl = (p: Partial<ServerLiveStatus>) => highLoad(row({}, { live: live(p) }).probe)
  assert.equal(hl({ cpu: 79.9 }), false)
  assert.equal(hl({ cpu: 80 }), true)
  assert.equal(hl({ memUsed: 0.899 * 8 * GB }), false)
  assert.equal(hl({ memUsed: 0.9 * 8 * GB }), true)
  assert.equal(hl({ diskUsed: 89.9 * GB }), false)
  assert.equal(hl({ diskUsed: 90 * GB }), true)
  // not online: not counted
  assert.equal(hl({ cpu: 99, online: false }), false)
  assert.equal(highLoad(row({}, { live: live({ cpu: 99 }), age: 60_000 }).probe), false, 'stale answer')

  assert.equal(quotaNearlyFull(usage({ periodUsed: 790 * GB })), false)
  assert.equal(quotaNearlyFull(usage({ periodUsed: 800 * GB })), true)
  assert.equal(quotaNearlyFull(usage({ periodUsed: 500 * GB, level: 'warn' })), true)
  assert.equal(quotaNearlyFull(usage({ trafficQuotaGb: 0, periodUsed: 5000 * GB, level: 'warn' })), false)
  assert.equal(quotaNearlyFull(undefined), false)
})

test('dashboard: role filter, search and chips', () => {
  const exit = server()
  const relayOnly = server({ id: 2, inbounds: [], roleRelay: true })
  const both = server({ id: 3, roleRelay: true })
  assert.deepEqual([exit, relayOnly, both].filter(s => roleMatch(s, 'exit')).map(s => s.id), [1, 3])
  assert.deepEqual([exit, relayOnly, both].filter(s => roleMatch(s, 'relay')).map(s => s.id), [2, 3])
  assert.equal(roleMatch(exit, 'all'), true)

  const s = server({ serverAddress: 'jp.example.com', info: { provider: 'DMIT', note: '年付', autoRenew: false } })
  assert.equal(searchMatch(s, '  dmit '), true)
  assert.equal(searchMatch(s, 'EXAMPLE.com'), true)
  assert.equal(searchMatch(s, '203.0.113'), true)
  assert.equal(searchMatch(s, 'reality'), true)
  assert.equal(searchMatch(s, '年付'), true)
  assert.equal(searchMatch(s, 'hk'), false)
  assert.equal(searchMatch(s, ''), true)

  const favs = new Set([1])
  const rows = [
    row({ id: 1 }, { live: live({ cpu: 95 }), fav: true }),
    row({ id: 2, status: 'failed', info: { expiresAt: '2026-12-20', autoRenew: false } }, { live: live({ online: false, error: 'x' }) }),
    row({ id: 3, status: 'new', hasCredentials: false, info: { expiresAt: '2026-11-01', autoRenew: false } }, { ping: { kind: 'ssh', port: 22, every: 30, ms: null, loss: 100, rounds: [round(null, 1, 1)] } }),
    row({ id: 4, pendingDeploy: true, info: { expiresAt: '2027-06-01', autoRenew: false } }, { usage: usage({ periodUsed: 900 * GB }) }),
  ]
  assert.deepEqual(chipCounts(rows, favs), { fav: 1, offline: 2, load: 1, expiring: 2, quota: 1, problem: 1, new: 2 })
  assert.equal(chipMatch('offline', rows[2]!, favs), true, 'no live data, ping lost')
  assert.deepEqual(favFirst([{ id: 1, fav: false }, { id: 2, fav: true }, { id: 3, fav: false }, { id: 4, fav: true }]).map(r => r.id), [2, 4, 1, 3])

  assert.deepEqual(parseFavIds('[3, 1, 3, "x", -2, 1.5]'), [3, 1])
  assert.deepEqual(parseFavIds('{oops'), [])
  assert.deepEqual(parseFavIds(null), [])
  assert.deepEqual(parseFavIds('{"a":1}'), [])
})

test('dashboard: card cells', () => {
  const q = quotaMeter(usage({ periodUsed: 102.3 * GB }))!
  assert.equal(q.kind, 'quota')
  assert.equal(q.text, '10%')
  assert.equal(q.caption, '102.3 GB / 1 TB')
  assert.equal(q.level, 'ok')
  assert.equal(quotaMeter(usage({ periodUsed: 1200 * GB, level: 'crit' }))!.text, '超出')
  assert.equal(quotaMeter(usage({ periodUsed: 1200 * GB, level: 'crit' }))!.pct, 100)
  assert.equal(quotaMeter(usage({ periodUsed: 1200 * GB, level: 'crit' }))!.level, 'bad')
  assert.equal(quotaMeter(usage({ trafficMode: 'out' }))!.caption, '100.0 GB / 1 TB（只计出站）')
  // r14: the quota in the used amount's unit, three digits at most (no 「1.5 TB / 1500 GB」)
  assert.equal(quotaMeter(usage({ trafficQuotaGb: 1500, periodUsed: 1536 * GB }))!.caption, '1.5 TB / 1.5 TB')
  assert.equal(quotaMeter(usage({ trafficQuotaGb: 10000, periodUsed: 1228.8 * GB }))!.caption, '1.2 TB / 10 TB')
  assert.equal(quotaMeter(usage({ trafficQuotaGb: 500, periodUsed: 50 * GB }))!.caption, '50.0 GB / 500 GB')
  assert.equal(quotaGbText(999), '999 GB')
  assert.equal(quotaGbText(1234), '1.2 TB')
  assert.deepEqual(quotaMeter(usage({ trafficQuotaGb: 0 }))!.caption, '100.0 GB / 不限额')
  assert.equal(quotaMeter(usage({ trafficQuotaGb: 0 }))!.text, '不限')
  assert.equal(quotaMeter(usage({ statsEnabled: false }))!.caption, '用量统计已关闭')
  assert.equal(quotaMeter(usage({ lastError: 'ssh' }))!.error, true)
  assert.equal(quotaMeter(undefined), null)
  // no level from an older backend: thresholds
  assert.equal(quotaMeter(usage({ periodUsed: 960 * GB, level: undefined }))!.level, 'bad')

  // short text for the narrow box, full words for the tooltip / screen readers
  assert.deepEqual(expiryBox(null, false), { text: '未填到期日', long: '未填到期日', tone: 'none' })
  assert.deepEqual(expiryBox(-3, false), { text: '过期 3 天', long: '已过期 3 天', tone: 'bad' })
  assert.deepEqual(expiryBox(0, false), { text: '今天到期', long: '今天到期', tone: 'bad' })
  assert.deepEqual(expiryBox(0, true), { text: '今天到期', long: '今天到期', tone: 'plain' })
  assert.deepEqual(expiryBox(7, false), { text: '剩 7 天', long: '剩余 7 天', tone: 'warn' })
  assert.deepEqual(expiryBox(7, true), { text: '剩 7 天', long: '剩余 7 天', tone: 'plain' })
  assert.deepEqual(expiryBox(22, false), { text: '剩 22 天', long: '剩余 22 天', tone: 'plain' })
  // the longest normal values stay ≤ 6 characters (no 「…」 in a ~100 px box)
  for (const n of [-15, -99, 178, 999])
    assert.ok(expiryBox(n, false).text.length <= 7, expiryBox(n, false).text)
})

test('dashboard: summary tiles', () => {
  const rows = [
    row({ id: 1 }, { live: live(), usage: usage() }),
    row({ id: 2 }, { live: live({ memUsed: 1 * GB, memTotal: 2 * GB, rxRate: 100, txRate: 50 }), usage: usage({ periodUsed: 20 * GB }) }),
    // last known, not online: totals only
    row({ id: 3 }, { live: live({ online: false, error: 'x' }), usage: usage({ statsEnabled: false }) }),
    // no live data
    row({ id: 4, hasCredentials: false }),
  ]
  const t = summarize(rows)
  assert.equal(t.online, 2)
  assert.equal(t.memUsed, 3 * GB)
  assert.equal(t.memTotal, 10 * GB)
  assert.equal(t.diskTotal, 200 * GB)
  assert.equal(t.rxRate, 2148)
  assert.equal(t.txRate, 1074)
  assert.equal(t.period, 120 * GB)
  assert.equal(t.periodCount, 2)
  assert.equal(t.dataCount, 3)
  assert.equal(t.rxTotal, 9 * GB)
  assert.equal(summarize([row({}, {})]).period, null)
})

test('dashboard: sorting keeps rows without data last', () => {
  const a = row({ id: 1, name: '东京' }, { live: live({ cpu: 10 }), ping: { kind: 'inbound', port: 443, every: 30, ms: 80, loss: 0, rounds: [round(80)] } })
  const b = row({ id: 2, name: '大阪' }, { live: live({ cpu: 50 }) })
  const c = row({ id: 3, name: 'HK', hasCredentials: false })
  assert.equal(sortValue(c, 'cpu'), null)
  assert.equal(sortValue(b, 'ping'), null)
  assert.equal(sortValue(a, 'state'), 0)
  assert.equal(sortValue(c, 'state'), null)
  const order = (key: Parameters<typeof compareRows>[2], dir: 'ascend' | 'descend') => {
    const list = [c, b, a].sort((x, y) => {
      const r = compareRows(x, y, key, dir)
      return dir === 'descend' ? -r : r // what a-table does with the result
    })
    return list.map(r => r.server.id)
  }
  assert.deepEqual(order('cpu', 'ascend'), [1, 2, 3])
  assert.deepEqual(order('cpu', 'descend'), [2, 1, 3])
  assert.equal(order('ping', 'ascend')[0], 1)
  assert.equal(order('ping', 'descend')[0], 1)

  // ping: every attempt lost ranks as the worst latency (+∞), not as 「no data」
  const pg = (ms: number | null, loss: number | null, n = 1): ServerPing => ({ kind: 'inbound', port: 443, every: 30, ms, loss, rounds: n ? [round(ms, ms === null ? 3 : 0)] : [] })
  const fast = row({ id: 11, name: 'fast' }, { ping: pg(40, 0) })
  const slow = row({ id: 12, name: 'slow' }, { ping: pg(320, 0) })
  const lost = row({ id: 13, name: 'lost' }, { ping: pg(null, 100) })
  const lost2 = row({ id: 14, name: 'lost2' }, { ping: pg(null, 100) })
  const wait = row({ id: 15, name: 'wait' }, { ping: pg(null, null, 0) })
  const none = row({ id: 16, name: 'none' })
  assert.equal(sortValue(lost, 'ping'), Number.POSITIVE_INFINITY)
  assert.equal(sortValue(wait, 'ping'), null)
  assert.equal(compareRows(lost, lost2, 'ping', 'ascend'), 0)
  const pingOrder = (dir: 'ascend' | 'descend') => [none, lost, wait, slow, lost2, fast]
    .sort((x, y) => {
      const r = compareRows(x, y, 'ping', dir)
      return dir === 'descend' ? -r : r
    })
    .map(r => r.server.id)
  assert.deepEqual(pingOrder('ascend').slice(0, 4), [11, 12, 13, 14])
  assert.deepEqual(new Set(pingOrder('ascend').slice(4)), new Set([15, 16]))
  assert.deepEqual(pingOrder('descend').slice(0, 4), [13, 14, 12, 11])
  assert.deepEqual(new Set(pingOrder('descend').slice(4)), new Set([15, 16]))

  const v1 = row({ id: 5, info: { price: '¥99/年', expiresAt: '2027-12-05', autoRenew: false } })
  const v2 = row({ id: 6, info: { price: '$2.69/月', expiresAt: '2026-12-27', autoRenew: false } })
  const v3 = row({ id: 7, info: { price: '¥10/月', expiresAt: '2027-01-04', autoRenew: false } })
  const vs = [v2, v3, v1].sort((x, y) => compareRows(x, y, 'value', 'ascend')).map(r => r.server.id)
  assert.deepEqual(vs, [7, 5, 6])
  assert.equal(sortValue(row({ id: 8 }), 'value'), null)
  // quota: by percent, unlimited after
  const q1 = row({ id: 9 }, { usage: usage({ periodUsed: 900 * GB }) })
  const q2 = row({ id: 10 }, { usage: usage({ trafficQuotaGb: 0, periodUsed: 5 * GB }) })
  assert.ok((sortValue(q1, 'quota') as number) < (sortValue(q2, 'quota') as number))
})
