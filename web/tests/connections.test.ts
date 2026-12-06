// v0.32 连接 page: the pure helpers (utils/connections.ts).
import type { ConnHistory, ConnRoute, ConnRow, RequestLogRow } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  addDays,
  agoText,
  appendDayRows,
  capBytes,
  clockText,
  CONN_LIMITS,
  dayFacetOptions,
  dayLabel,
  dayOptions,
  dayPageNote,
  dayQuery,
  diskText,
  historyProblems,
  historyState,
  isDate,
  keptText,
  LIVE_DAY,
  lossText,
  mergeDayFacets,
  shrinkWarning,
  usageText,
  compareConns,
  connTarget,
  connTargetTip,
  deviceOptions,
  deviceView,
  facetOptions,
  durationText,
  isNarrowed,
  liveQuery,
  logResultView,
  matchConn,
  mergeNewestFirst,
  networkSummary,
  networkText,
  pruneClosed,
  rateText,
  routeOptions,
  routeView,
  ruleView,
  sortConns,
  topDevice,
  topView,
} from '../src/utils/connections.ts'

const node7: ConnRoute = { kind: 'node', ref: 'node:7', nodeId: 7, relayId: null, name: '东京', viaId: 2, viaName: '香港中转', text: '东京 经 香港中转', tag: 'node-7', chains: ['node-7'] }
const direct: ConnRoute = { kind: 'direct', ref: 'direct', nodeId: null, relayId: null, name: '直连', viaId: null, text: '直连', tag: 'direct' }
const block: ConnRoute = { kind: 'block', ref: 'block', nodeId: null, relayId: null, name: '拦截', viaId: null, text: '拦截', tag: 'block' }

function row(id: string, o: Partial<ConnRow> = {}): ConnRow {
  return {
    id,
    device: { id: 3, name: '手机' },
    sourceIp: '10.0.0.5',
    path: 'proxy',
    network: 'tcp',
    host: `${id}.example.com`,
    ip: '',
    port: 443,
    ruleLabel: '默认出口',
    rule: 'auth_user=dev-a => route(node-7)',
    route: node7,
    start: '2026-12-06T10:00:00Z',
    durationSec: 10,
    up: 0,
    down: 0,
    upRate: 0,
    downRate: 0,
    ...o,
  }
}

test('target: host:port, IP:port, IPv6 in brackets, unknown port left out', () => {
  assert.equal(connTarget({ host: 'a.example.com', ip: '1.2.3.4', port: 443 }), 'a.example.com:443')
  assert.equal(connTarget({ host: '', ip: '1.2.3.4', port: 80 }), '1.2.3.4:80')
  assert.equal(connTarget({ host: '', ip: '2001:db8::1', port: 443 }), '[2001:db8::1]:443')
  assert.equal(connTarget({ host: 'a.example.com', ip: '', port: 0 }), 'a.example.com')
  assert.equal(connTarget({ host: '', ip: '', port: 0 }), '未知地址')
  // the destination IP behind a host name and the protocol go into the tooltip
  assert.equal(connTargetTip({ host: 'a.example.com', ip: '1.2.3.4', port: 443, network: 'udp' }), 'a.example.com:443 · IP 1.2.3.4 · UDP')
  assert.equal(connTargetTip({ host: '', ip: '1.2.3.4', port: 80, network: 'tcp' }), '1.2.3.4:80 · TCP')
})

test('rates and totals: null (just appeared) is 「—」, 0 is 0 B/s, 1024 base', () => {
  assert.equal(rateText(null), '—')
  assert.equal(rateText(undefined), '—')
  assert.equal(rateText(0), '0 B/s')
  assert.equal(rateText(512_000), '500.0 KB/s')
  assert.equal(rateText(2 * 1024 * 1024), '2.0 MB/s')
  assert.equal(rateText(-5), '0 B/s')
})

test('durations and relative times', () => {
  assert.equal(durationText(0), '0 秒')
  assert.equal(durationText(47), '47 秒')
  assert.equal(durationText(185), '3 分 05 秒')
  assert.equal(durationText(3720), '1 小时 02 分')
  assert.equal(durationText(2 * 86400 + 3 * 3600 + 5), '2 天 3 小时')
  const now = Date.parse('2026-12-06T10:01:00Z')
  assert.equal(agoText('2026-12-06T10:00:58Z', now), '刚刚')
  assert.equal(agoText('2026-12-06T10:00:48Z', now), '12 秒前')
  assert.equal(agoText('2026-12-06T09:58:00Z', now), '3 分钟前')
  assert.equal(agoText('2026-12-06T07:00:00Z', now), '3 小时前')
  assert.equal(agoText('', now), '')
  assert.equal(agoText('nope', now), '')
})

test('friendly labels: device, rule, 线路 chips like the 节点 page', () => {
  assert.deepEqual(deviceView({ device: { id: 3, name: '手机' }, sourceIp: '10.0.0.5' }), { id: 3, name: '手机', tip: '手机 · 10.0.0.5' })
  const lan = deviceView({ device: null, sourceIp: '10.10.10.77', path: 'gateway' })
  assert.equal(lan.id, null)
  assert.equal(lan.name, '10.10.10.77')
  assert.match(lan.tip, /旁路由.*还没有添加到「设备」里/)
  assert.deepEqual(ruleView({ ruleLabel: '网站 example.com', rule: 'domain_suffix=example.com => route(x)' }), { text: '网站 example.com', tip: 'domain_suffix=example.com => route(x)' })
  assert.equal(ruleView({ ruleLabel: '', rule: '' }).text, '—')

  const n = routeView(node7)
  assert.equal(n.name, '东京')
  assert.deepEqual(n.chip, { text: '经 香港中转', tone: 'accent' })
  assert.match(n.tip, /先连 香港中转 再转过去/)
  assert.match(n.tip, /node-7/)
  assert.deepEqual(routeView({ ...node7, viaId: null, viaName: undefined, text: '东京' }).chip, null)
  assert.deepEqual(routeView(direct).chip, { text: '直连', tone: 'plain' })
  assert.equal(routeView(direct).name, '')
  assert.deepEqual(routeView(block).chip, { text: '拦截', tone: 'bad' })
  const other = routeView({ kind: 'other', ref: 'other', nodeId: null, relayId: null, name: '备用节点组', viaId: null, text: '备用节点组' })
  assert.equal(other.name, '备用节点组')
  assert.equal(other.chip, null)
})

test('request log results: 走节点 / 直连 / 拦截 / 失败 with the reason', () => {
  const base = { error: undefined, errorDetail: undefined } as Pick<RequestLogRow, 'error' | 'errorDetail'>
  assert.deepEqual(logResultView({ ...base, result: 'proxy' }), { label: '走节点', failed: null })
  assert.deepEqual(logResultView({ ...base, result: 'block' }), { label: '拦截', failed: null })
  assert.deepEqual(logResultView({ result: 'failed', error: '对方拒绝连接', errorDetail: 'dial tcp: connection refused' }), {
    label: '失败',
    failed: { text: '失败：对方拒绝连接', tip: '对方拒绝连接（dial tcp: connection refused）' },
  })
  assert.equal(logResultView({ ...base, result: 'failed' }).failed?.text, '失败：连接失败')
})

test('sorting: biggest first, null rates last in both directions, ties by start time then id', () => {
  const rows = [
    row('a', { downRate: 100, start: '2026-12-06T10:00:03Z' }),
    row('b', { downRate: null, start: '2026-12-06T10:00:00Z' }),
    row('c', { downRate: 500 }),
    row('d', { downRate: 100, start: '2026-12-06T10:00:01Z' }),
    row('e', { downRate: 100, start: '2026-12-06T10:00:01Z' }),
    row('f', { downRate: null, start: '2026-12-06T09:00:00Z' }),
  ]
  assert.deepEqual(sortConns(rows, 'downRate', 'descend').map(r => r.id), ['c', 'd', 'e', 'a', 'f', 'b'])
  assert.deepEqual(sortConns(rows, 'downRate', 'ascend').map(r => r.id), ['d', 'e', 'a', 'c', 'f', 'b'])
  // the same order on every poll, whatever order the rows arrive in
  assert.deepEqual(sortConns([...rows].reverse(), 'downRate', 'descend').map(r => r.id), ['c', 'd', 'e', 'a', 'f', 'b'])
  // 0 B/s rows (idle) keep their start order: they don't shuffle every second
  const idle = [row('x', { start: '2026-12-06T10:00:05Z' }), row('y', { start: '2026-12-06T10:00:01Z' }), row('z', { start: '2026-12-06T10:00:03Z' })]
  assert.deepEqual(sortConns(idle, 'downRate', 'descend').map(r => r.id), ['y', 'z', 'x'])
  assert.deepEqual(sortConns(rows, 'duration', 'descend').map(r => r.id)[0], 'f')
  assert.equal(compareConns(row('p', { up: 5 }), row('q', { up: 9 }), 'up', 'descend') > 0, true)
  assert.deepEqual(sortConns(idle, 'start', 'descend').map(r => r.id), ['x', 'z', 'y'])
})

test('filtering: device (or none), 线路, protocol, result, search on host / IP / device', () => {
  const rows = [
    row('a'),
    row('b', { device: null, sourceIp: '10.10.10.77', path: 'gateway', host: '', ip: '1.2.3.4', port: 80, network: 'udp', route: direct }),
    row('c', { device: { id: 4, name: '电脑' }, route: block, host: 'x.doubleclick.net' }),
  ]
  const ids = (f: Parameters<typeof matchConn>[1]) => rows.filter(r => matchConn(r, f)).map(r => r.id)
  assert.deepEqual(ids({}), ['a', 'b', 'c'])
  assert.deepEqual(ids({ device: '3' }), ['a'])
  assert.deepEqual(ids({ device: 'none' }), ['b'])
  assert.deepEqual(ids({ route: 'direct' }), ['b'])
  assert.deepEqual(ids({ network: 'udp' }), ['b'])
  assert.deepEqual(ids({ q: 'DOUBLECLICK' }), ['c'])
  assert.deepEqual(ids({ q: '1.2.3.4:80' }), ['b'])
  assert.deepEqual(ids({ q: '10.10.10' }), ['b'])
  assert.deepEqual(ids({ q: '电脑' }), ['c'])
  assert.deepEqual(ids({ q: '  ' }), ['a', 'b', 'c'])
  const log = [{ ...row('l1'), result: 'failed' }, { ...row('l2'), result: 'proxy' }]
  assert.deepEqual(log.filter(r => matchConn(r, { result: 'failed' })).map(r => r.id), ['l1'])
  assert.equal(isNarrowed({ device: 'all', route: 'all', network: 'all', q: '' }), false)
  assert.equal(isNarrowed({ device: 'all', q: ' x ' }), true)
  assert.equal(isNarrowed({ result: 'block' }), true)
})

test('filter options: busiest first, no-device last, a picked value that is gone stays', () => {
  const rows = [row('a'), row('b'), row('c', { device: { id: 4, name: '电脑' } }), row('d', { device: null, route: direct })]
  assert.deepEqual(deviceOptions(rows), [
    { value: '3', label: '手机', count: 2 },
    { value: '4', label: '电脑', count: 1 },
    { value: 'none', label: '未添加的设备', count: 1 },
  ])
  assert.deepEqual(deviceOptions([], { value: '9', label: '平板' }), [{ value: '9', label: '平板', count: 0 }])
  assert.deepEqual(deviceOptions([], { value: 'all', label: '' }), [])
  assert.deepEqual(routeOptions([...rows, row('e', { route: block })]).map(o => [o.value, o.label, o.count]), [
    ['node:7', '东京 经 香港中转', 3],
    ['direct', '直连', 1],
    ['block', '拦截', 1],
  ])
})

test('summary: the busiest device and the TCP / UDP count', () => {
  const rows = [
    row('a', { downRate: 1000, upRate: 10 }),
    row('b', { downRate: 3000, upRate: null }),
    row('c', { device: { id: 4, name: '电脑' }, downRate: 3500, upRate: 0, network: 'udp' }),
  ]
  const t = topDevice(rows)
  assert.equal(t?.name, '手机')
  assert.equal(t?.downRate, 4000)
  assert.equal(t?.upRate, 10)
  assert.equal(t?.count, 2)
  assert.equal(topDevice([row('x'), row('y', { downRate: null })]), null)
  assert.equal(topDevice([]), null)
  // LAN clients without a device count per address
  const lan = topDevice([row('l', { device: null, sourceIp: '10.10.10.8', downRate: 9 }), row('m', { device: null, sourceIp: '10.10.10.9', downRate: 5 })])
  assert.equal(lan?.name, '10.10.10.8')
  assert.equal(networkSummary(rows), 'TCP 2 · UDP 1')
})

test('incremental lists: newest first, duplicates skipped, reset replaces, capped; old 已结束 rows pruned', () => {
  const r = (seq: number) => ({ seq })
  const prev = [r(3), r(2), r(1)]
  assert.deepEqual(mergeNewestFirst(prev, [r(5), r(4), r(3)], false, 10).map(x => x.seq), [5, 4, 3, 2, 1])
  assert.equal(mergeNewestFirst(prev, [], false, 10), prev)
  assert.equal(mergeNewestFirst(prev, [r(3)], false, 10), prev)
  assert.deepEqual(mergeNewestFirst(prev, [r(2), r(1)], true, 10).map(x => x.seq), [2, 1])
  assert.deepEqual(mergeNewestFirst(prev, [r(6), r(5), r(4)], false, 4).map(x => x.seq), [6, 5, 4, 3])
  assert.deepEqual(mergeNewestFirst([], [r(9), r(8)], false, 10).map(x => x.seq), [9, 8])

  const now = Date.parse('2026-12-06T12:00:00Z')
  const closed = [{ end: '2026-12-06T11:59:00Z' }, { end: '2026-12-06T11:00:00Z' }, { end: '2026-12-06T10:59:59Z' }]
  assert.deepEqual(pruneClosed(closed, now).map(x => x.end), ['2026-12-06T11:59:00Z', '2026-12-06T11:00:00Z'])
  const fresh = closed.slice(0, 1)
  assert.equal(pruneClosed(fresh, now), fresh)
})

test('the page help lists the known limits in plain Chinese', () => {
  const all = CONN_LIMITS.join('\n')
  for (const s of ['经过这台机器', '直接用订阅节点', '分不清是哪个 App', '两次读取之间', '平均值', '2000', '5000', '结束时间是估算的', '可能漏掉', '节点或服务器那头'])
    assert.ok(all.includes(s), s)
  // r20: kept on disk now (长期保存), not 「只存在内存里，重启后清空」
  for (const s of ['长期保存', '7 天', '512 MB'])
    assert.ok(all.includes(s), s)
  for (const s of ['重启后清空', '只存在内存里'])
    assert.ok(!all.includes(s), s)
})

test('server facets: the same order as the row-based options; the picked value stays', () => {
  const devs = [
    { value: 'none', label: '未添加的设备', count: 9 },
    { value: '4', label: '电脑', count: 1 },
    { value: '3', label: '手机', count: 2 },
  ]
  assert.deepEqual(facetOptions(devs, 'device'), [
    { value: '3', label: '手机', count: 2 },
    { value: '4', label: '电脑', count: 1 },
    { value: 'none', label: '未添加的设备', count: 9 },
  ])
  assert.deepEqual(facetOptions([], 'device', { value: '9', label: '平板' }), [{ value: '9', label: '平板', count: 0 }])
  const routes = [
    { value: 'block', label: '拦截', kind: 'block' as const, count: 7 },
    { value: 'direct', label: '直连', kind: 'direct' as const, count: 3 },
    { value: 'node:7', label: '东京 经 香港中转', kind: 'node' as const, count: 1 },
  ]
  assert.deepEqual(facetOptions(routes, 'route').map(o => o.value), ['node:7', 'direct', 'block'])
})

test('the 正在连接 query: only what narrows, device none / id, the search trimmed and capped', () => {
  assert.deepEqual(liveQuery({ device: 'all', route: 'all', network: 'all', q: '  ' }), {})
  assert.deepEqual(liveQuery({ device: 'none', route: 'node:7', network: 'udp', q: ' a.example.com:443 ' }), { device: 'none', route: 'node:7', network: 'udp', q: 'a.example.com:443' })
  assert.deepEqual(liveQuery({ device: '3' }), { device: 3 })
  assert.equal(liveQuery({ q: 'x'.repeat(300) }).q?.length, 200)
})

test('summary from the server: the top device over every connection; TCP / UDP from the totals', () => {
  assert.equal(topView(null), null)
  assert.equal(topView({ device: { id: 3, name: '手机' }, sourceIp: '', downRate: 0, upRate: 0, count: 2 }), null)
  assert.deepEqual(topView({ device: { id: 3, name: '手机' }, sourceIp: '', downRate: 4000, upRate: 10, count: 2 }), { key: '3', name: '手机', id: 3, downRate: 4000, upRate: 10, count: 2 })
  assert.equal(topView({ device: null, sourceIp: '10.10.10.8', downRate: 9, upRate: 0, count: 1 })?.name, '10.10.10.8')
  assert.equal(networkText(12, 3), 'TCP 12 · UDP 3')
})

// ---------------------------------------------------------------------------
// r20 长期保存
// ---------------------------------------------------------------------------

const MB = 1048576
function hist(o: Partial<ConnHistory> = {}): ConnHistory {
  return {
    available: true,
    enabled: true,
    state: 'writing',
    pausedReason: '',
    pausedSince: null,
    error: '',
    keepDays: 7,
    maxMB: 512,
    today: '2026-12-06',
    dir: '/var/lib/switchyard/logs/connections',
    dropped: 0,
    notSaved: 0,
    usage: { bytes: 46 * MB, days: 3, files: 5, oldest: '2026-12-02' },
    disk: { known: true, freeBytes: 21.8e9, totalBytes: 31e9, minFreeBytes: 1073741824, minFreePct: 10 },
    days: [
      { date: '2026-12-06', today: true, closedBytes: 812345, requestsBytes: 3456789, bytes: 4269134, files: 2, compressed: false },
      { date: '2026-12-05', today: false, closedBytes: 0, requestsBytes: 801234, bytes: 801234, files: 1, compressed: true },
      { date: '2026-12-02', today: false, closedBytes: 120 * 1024, requestsBytes: 23 * MB, bytes: 23 * MB + 120 * 1024, files: 2, compressed: true },
    ],
    ...o,
  }
}

test('r20 dayLabel: 今天 / 昨天 / 12月4日 周五, across months and years; isDate / addDays', () => {
  assert.equal(dayLabel('2026-12-06', '2026-12-06'), '今天')
  assert.equal(dayLabel('2026-12-05', '2026-12-06'), '昨天')
  assert.equal(dayLabel('2026-12-04', '2026-12-06'), '12月4日 周五')
  assert.equal(dayLabel('2026-11-30', '2026-12-01'), '昨天')
  assert.equal(dayLabel('2026-11-29', '2026-12-01'), '11月29日 周日')
  assert.equal(dayLabel('2025-12-31', '2026-01-01'), '昨天')
  assert.equal(dayLabel('2025-12-30', '2026-01-01'), '2025年12月30日 周二')
  assert.equal(isDate('2026-02-29'), false)
  assert.equal(isDate('2028-02-29'), true)
  assert.equal(isDate(''), false)
  assert.equal(isDate(['2026-12-06']), false)
  assert.equal(addDays('2026-12-01', -1), '2026-11-30')
  assert.equal(addDays('2026-12-31', 1), '2027-01-01')
})

test('r20 dayOptions: live first, today\'s saved rows only with bytes of that kind, earlier days with sizes', () => {
  assert.deepEqual(dayOptions(null, 'closed'), [{ value: LIVE_DAY, label: '今天（实时）' }])
  assert.deepEqual(dayOptions(hist(), 'closed'), [
    { value: 'live', label: '今天（实时）' },
    { value: '2026-12-06', label: '今天（已保存的全部 · 793.3 KB）' },
    { value: '2026-12-02', label: '12月2日 周三 · 120.0 KB' },
  ])
  assert.deepEqual(dayOptions(hist(), 'log').map(o => o.label), ['今天（实时）', '今天（已保存的全部 · 3.3 MB）', '昨天（12月5日）· 782.5 KB', '12月2日 周三 · 23.0 MB'])
  // nothing saved today: no 「今天（已保存的全部）」
  assert.deepEqual(dayOptions(hist({ days: [] }), 'log'), [{ value: 'live', label: '今天（实时）' }])
})

test('r20 dayQuery: the filters as the server wants them, result only on the log, cursor and limit passed through', () => {
  assert.deepEqual(dayQuery({ device: 'all', route: 'all', network: 'all', q: ' ' }, '2026-12-05', '', 'closed'), { date: '2026-12-05' })
  assert.deepEqual(dayQuery({ device: 'none', route: 'node:7', network: 'udp', q: ' a.example.com ' }, '2026-12-05', '0-731', 'closed', 200), { date: '2026-12-05', device: 'none', route: 'node:7', network: 'udp', q: 'a.example.com', cursor: '0-731', limit: 200 })
  assert.deepEqual(dayQuery({ device: '3', result: 'failed', network: 'tcp' }, '2026-12-05', '', 'log'), { date: '2026-12-05', device: 3, result: 'failed' })
  assert.deepEqual(dayQuery({ result: 'failed' }, '2026-12-05', '', 'closed'), { date: '2026-12-05' })
  assert.deepEqual(dayQuery({ result: 'bogus' }, '2026-12-05', '', 'log'), { date: '2026-12-05' })
  // the server's limit is 200 bytes: 中文 is 3 bytes a character, never cut in half
  assert.equal(dayQuery({ q: 'x'.repeat(300) }, '2026-12-05', '', 'log').q?.length, 200)
  assert.equal(dayQuery({ q: '电'.repeat(100) }, '2026-12-05', '', 'log').q, '电'.repeat(66))
  assert.equal(capBytes('ab电', 4), 'ab')
})

test('r20 day facets: union per day (first label wins), devices by name with 未添加的设备 last, routes nodes first', () => {
  const a = mergeDayFacets(null, {
    devices: [{ value: 'none', label: '未添加的设备' }, { value: '4', label: '电脑' }],
    routes: [{ value: 'direct', label: '直连', kind: 'direct' }, { value: 'block', label: '拦截', kind: 'block' }],
  })
  const b = mergeDayFacets(a, {
    devices: [{ value: '3', label: '手机' }, { value: '4', label: '电脑（新名字）' }],
    routes: [{ value: 'node:7', label: '东京 经 香港中转', kind: 'node' }],
  })
  assert.deepEqual(b.devices.map(d => d.label), ['电脑', '手机', '未添加的设备'])
  assert.deepEqual(b.routes.map(r => r.value), ['node:7', 'direct', 'block'])
  assert.deepEqual(mergeDayFacets(null, undefined), { devices: [], routes: [] })
  assert.deepEqual(dayFacetOptions(b.devices, { value: '9', label: '平板' }).at(-1), { value: '9', label: '平板' })
  assert.equal(dayFacetOptions(b.devices, { value: '4', label: 'x' }).length, 3)
})

test('r20 appendDayRows: a page goes below, rows already shown (same seq) are skipped', () => {
  const r = (seq: number) => ({ seq })
  assert.deepEqual(appendDayRows([r(9), r(8)], [r(8), r(7), r(6), r(6)]).map(x => x.seq), [9, 8, 7, 6])
  const prev = [r(2)]
  assert.equal(appendDayRows(prev, [r(2)]), prev)
  assert.deepEqual(appendDayRows([], [r(5), r(4)]).map(x => x.seq), [5, 4])
})

test('r20 historyState: every state and reason in plain words', () => {
  assert.deepEqual(historyState(hist()), { tone: 'ok', title: '正在保存到硬盘', detail: '保留 7 天，最多 512 MB' })
  assert.equal(historyState(hist({ state: 'off', enabled: false })).title, '长期保存已关闭')
  assert.match(historyState(hist({ state: 'off', enabled: false })).detail, /留到过期或超出上限/)
  assert.equal(historyState(hist({ state: 'off', usage: { bytes: 0, days: 0, files: 0, oldest: null } })).detail, '没有保存的记录')
  const low = historyState(hist({ state: 'paused', pausedReason: 'disk_low', disk: { known: true, freeBytes: 900 * MB, totalBytes: 29 * 1024 * MB, minFreeBytes: 1073741824, minFreePct: 10 } }))
  assert.equal(low.tone, 'warn')
  assert.equal(low.title, '硬盘空间不够，已暂停保存')
  assert.equal(low.detail, '硬盘只剩 900.0 MB（少于 1 GB 或不到 10% 时暂停），空出空间后会自动继续。页面上的实时记录不受影响。')
  const err = historyState(hist({ state: 'paused', pausedReason: 'write_error', error: 'requests-2026-12-06.jsonl: permission denied' }))
  assert.equal(err.tone, 'bad')
  assert.equal(err.title, '写入硬盘出错，已暂停保存')
  assert.match(err.detail, /^requests-2026-12-06\.jsonl: permission denied。稍后会自动重试/)
  assert.deepEqual(historyState(hist({ available: false, state: 'unavailable' })), { tone: 'off', title: '不能长期保存', detail: '这台 Switchyard 没有数据目录（测试或内存模式）' })
  assert.equal(historyState(null).tone, 'off')
  const starting = historyState(hist({ state: 'starting' }))
  assert.equal(starting.tone, 'warn')
  assert.equal(starting.title, '还没开始保存')
})

test('r20 usage, kept days, disk and the skipped counters', () => {
  assert.equal(usageText(hist()), '已用 46.0 MB / 最多 512 MB')
  assert.equal(keptText(hist()), '保存了 3 天，最早 12月2日')
  assert.equal(keptText(hist({ usage: { bytes: 0, days: 0, files: 0, oldest: null } })), '还没有保存的记录')
  assert.equal(keptText(hist({ today: '2027-01-02', usage: { bytes: 1, days: 3, files: 3, oldest: '2026-12-31' } })), '保存了 3 天，最早 2026年12月31日')
  assert.equal(diskText(hist()), '硬盘剩余 20.3 GB（共 28.9 GB）')
  assert.equal(diskText(hist({ disk: { known: false, freeBytes: 0, totalBytes: 0, minFreeBytes: 0, minFreePct: 10 } })), '读不到硬盘剩余空间')
  assert.deepEqual(lossText(hist()), [])
  assert.deepEqual(lossText(hist({ dropped: 12, notSaved: 214 })), ['有 12 条记录因为来不及写入硬盘而跳过（从这次启动算起）', '暂停期间有 214 条记录没有保存（从这次启动算起）'])
})

test('r20 limits: the PUT\'s ranges checked here; lowering them says what is deleted at once', () => {
  assert.deepEqual(historyProblems(7, 512), [])
  assert.deepEqual(historyProblems(1, 64), [])
  assert.deepEqual(historyProblems(30, 4096), [])
  assert.deepEqual(historyProblems(0, 4097), ['保留天数要在 1-30 天之间', '最多占用要在 64-4096 MB 之间'])
  assert.deepEqual(historyProblems(null, 63), ['保留天数要在 1-30 天之间', '最多占用要在 64-4096 MB 之间'])
  assert.deepEqual(historyProblems(2.5, 512), ['保留天数要在 1-30 天之间'])
  const h = hist()
  // 3 days = 12月4日-6日: 12月2日 goes
  assert.equal(shrinkWarning(h, 3, 512), '保存后会马上删掉 12月2日 和更早的记录')
  // 5 days = 12月2日-6日: nothing goes
  assert.equal(shrinkWarning(h, 5, 512), '')
  assert.equal(shrinkWarning(h, 7, 1024), '')
  assert.equal(shrinkWarning(h, 7, 64), '')
  assert.equal(shrinkWarning(hist({ usage: { bytes: 300 * MB, days: 3, files: 5, oldest: '2026-12-02' } }), 7, 256), '保存后会删掉最早的记录，直到不超过 256 MB')
  assert.equal(shrinkWarning(hist({ usage: { bytes: 300 * MB, days: 3, files: 5, oldest: '2026-12-02' } }), 1, 256), '保存后会马上删掉 12月5日 和更早的记录；保存后会删掉最早的记录，直到不超过 256 MB')
})

test('r20 dayPageNote: stopped early, damaged, gone, the end', () => {
  const base = { stopped: '', scannedBytes: 0, damaged: false, gone: false, nextCursor: '' }
  assert.equal(dayPageNote(base), '没有更早的记录了')
  assert.equal(dayPageNote({ ...base, nextCursor: '0-731' }), '')
  assert.equal(dayPageNote({ ...base, stopped: 'bytes', scannedBytes: 256 * MB, nextCursor: '3-1' }), '停在这里：这一天的记录很多，这次查了 256.0 MB 还没找完，点「继续查找」接着往前找')
  assert.match(dayPageNote({ ...base, stopped: 'time', scannedBytes: 187695104, nextCursor: '3-50331648' }), /^停在这里：.*179\.0 MB/)
  assert.equal(dayPageNote({ ...base, damaged: true, nextCursor: 'x' }), '有一段记录文件损坏，已跳过')
  assert.match(dayPageNote({ ...base, gone: true }), /^翻看时有一部分记录被删除了.*；没有更早的记录了$/)
})

test('r20 a saved row: the clock time; a deleted device is not linked and says so', () => {
  const iso = '2026-12-05T10:00:03Z'
  const d = new Date(iso)
  const p = (x: number) => String(x).padStart(2, '0')
  assert.equal(clockText(iso), `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`)
  assert.equal(clockText(''), '')
  assert.equal(clockText('bogus'), '')
  // with the server's offset of that day: its clock, whatever the browser's zone
  assert.equal(clockText('2026-12-05T16:30:03Z', 480), '00:30:03')
  assert.equal(clockText('2026-12-05T16:30:03Z', 0), '16:30:03')
  assert.equal(clockText('2026-12-05T00:10:00Z', -300), '19:10:00')
  assert.equal(clockText('bogus', 480), '')
  assert.deepEqual(deviceView({ device: { id: 4, name: '电脑', missing: true }, sourceIp: '10.0.0.6' }), { id: null, name: '电脑', tip: '这台设备已经删除（当时叫 电脑） · 10.0.0.6' })
  assert.equal(deviceView({ device: { id: 4, name: '电脑' }, sourceIp: '' }).id, 4)
})
