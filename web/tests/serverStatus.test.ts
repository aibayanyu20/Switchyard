// 服务器实时状态: the probe block's formatting and view model.
import type { ServerLiveStatus } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { barLevel, formatUptime, LIVE_STALE_ERROR, LIVE_STALE_MS, liveUptime, osKind, osLabel, percentText, probeBadge, probeBytes, canCheckServerSSH, probeRate, probeState, usedPercent } from '../src/utils/serverStatus.ts'

const GB = 1024 ** 3
const st = (p: Partial<ServerLiveStatus> = {}): ServerLiveStatus => ({
  online: true,
  at: '2026-12-04T10:00:00Z',
  cpu: 12.3,
  memUsed: 7.4 * GB,
  memTotal: 30.83 * GB,
  diskUsed: 90 * GB,
  diskTotal: 100 * GB,
  rxTotal: 2 * GB,
  txTotal: 512 * 1024 ** 2,
  rxRate: 47.56 * 1024,
  txRate: 1000,
  uptime: 100,
  load1: 0.5,
  ...p,
})

test('probeBytes uses 1024 units with 2 decimals', () => {
  assert.equal(probeBytes(0), '0 B')
  assert.equal(probeBytes(-1), '0 B')
  assert.equal(probeBytes(Number.NaN), '0 B')
  assert.equal(probeBytes(undefined), '0 B')
  assert.equal(probeBytes(512), '512 B')
  assert.equal(probeBytes(1024), '1.00 KB')
  assert.equal(probeBytes(7.4 * GB), '7.40 GB')
  assert.equal(probeBytes(30.83 * GB), '30.83 GB')
  assert.equal(probeBytes(3 * 1024 ** 4), '3.00 TB')
  assert.equal(probeRate(47.56 * 1024), '47.56 KB/s')
  assert.equal(probeRate(0), '0 B/s')
})

test('formatUptime drops leading zero units', () => {
  assert.equal(formatUptime(0), '0 秒')
  assert.equal(formatUptime(-5), '0 秒')
  assert.equal(formatUptime(undefined), '0 秒')
  assert.equal(formatUptime(51.9), '51 秒')
  assert.equal(formatUptime(185), '3 分 5 秒')
  assert.equal(formatUptime(3600), '1 时 0 分 0 秒')
  assert.equal(formatUptime(6 * 86400 + 2 * 3600 + 2 * 60 + 51), '6 天 2 时 2 分 51 秒')
  assert.equal(formatUptime(86400), '1 天 0 时 0 分 0 秒')
})

test('bars: percent, levels and text', () => {
  assert.equal(usedPercent(1, 0), 0)
  assert.equal(usedPercent(0, 10), 0)
  assert.equal(usedPercent(5, 10), 50)
  assert.equal(usedPercent(20, 10), 100)
  assert.equal(barLevel(0), 'ok')
  assert.equal(barLevel(69.9), 'ok')
  assert.equal(barLevel(70), 'warn')
  assert.equal(barLevel(89.9), 'warn')
  assert.equal(barLevel(90), 'bad')
  assert.equal(percentText(0), '0%')
  assert.equal(percentText(Number.NaN), '0%')
  assert.equal(percentText(3.04), '3.0%')
  assert.equal(percentText(9.96), '10.0%')
  assert.equal(percentText(23.6), '24%')
  assert.equal(percentText(140), '100%')
})

test('osKind and osLabel', () => {
  assert.equal(osKind('ubuntu'), 'ubuntu')
  assert.equal(osKind('Debian'), 'debian')
  assert.equal(osKind('rocky'), 'centos')
  assert.equal(osKind('centos'), 'centos')
  assert.equal(osKind('alpine'), 'alpine')
  assert.equal(osKind('arch'), 'other')
  assert.equal(osKind(''), 'other')
  assert.equal(osKind(undefined), 'other')
  assert.equal(osLabel('ubuntu', 'amd64'), 'Ubuntu / amd64')
  assert.equal(osLabel('rocky', ''), 'Rocky Linux')
  assert.equal(osLabel('nixos', 'arm64'), 'Nixos / arm64')
  assert.equal(osLabel('', 'amd64'), 'Linux / amd64')
})

test('liveUptime ticks only while online', () => {
  assert.equal(liveUptime(st({ uptime: 100 }), 1000, 1000), 100)
  assert.equal(liveUptime(st({ uptime: 100 }), 1000, 4999), 103)
  assert.equal(liveUptime(st({ uptime: 100 }), 5000, 1000), 100)
  assert.equal(liveUptime(st({ online: false, uptime: 100 }), 1000, 60_000), 100)
})

const ok = { enabled: true, hasCredentials: true, hostKeyFingerprint: 'SHA256:x' }

test('manual SSH availability is independent of the reporting badge', () => {
  const noCredentials = { ...ok, hasCredentials: false }
  assert.equal(canCheckServerSSH(ok), true)
  assert.equal(canCheckServerSSH({ ...ok, enabled: false }), false)
  assert.equal(canCheckServerSSH(noCredentials), false)
  assert.equal(canCheckServerSSH({ ...ok, hostKeyFingerprint: '' }), false)
  assert.equal(canCheckServerSSH({ ...ok, activeJobId: 'deploy' }), false)
  assert.equal(probeBadge(probeState(undefined, ok)), 'offline')
  assert.equal(probeBadge(probeState(undefined, noCredentials)), 'offline')
  assert.equal(probeBadge(probeState(st({ source: 'agent' }), noCredentials)), 'online')
  assert.equal(probeBadge(probeState(st({ source: 'ssh' }), ok)), 'offline')
})

test('probeState: waiting, online, offline', () => {
  assert.deepEqual(probeState(st({ online: false, at: null }), ok), { kind: 'waiting', error: '' })
  assert.deepEqual(probeState(st({ online: false, at: null, error: 'SSH 登录失败' }), ok), { kind: 'waiting', error: 'SSH 登录失败' })

  const on = probeState(st(), ok)
  assert.equal(on.kind, 'data')
  if (on.kind !== 'data')
    return
  assert.equal(on.online, true)
  assert.equal(on.error, '')
  assert.equal(on.cpu.text, '12%')
  assert.equal(on.cpu.level, 'ok')
  assert.equal(on.cpu.caption, '')
  assert.equal(on.mem.caption, '(7.40 GB / 30.83 GB)')
  assert.equal(on.mem.text, '24%')
  assert.equal(on.disk.level, 'bad')
  assert.deepEqual(on.total, { up: '512.00 MB', down: '2.00 GB' })
  assert.deepEqual(on.rate, { up: '1000 B/s', down: '47.56 KB/s' })

  const off = probeState(st({ online: false, error: '连接断开' }), ok)
  assert.equal(off.kind, 'data')
  if (off.kind !== 'data')
    return
  assert.equal(off.online, false)
  assert.equal(off.error, '连接断开')
  assert.deepEqual(off.rate, { up: '0 B/s', down: '0 B/s' })
  // an error never shows while online
  const on2 = probeState(st({ error: 'stale' }), ok)
  assert.equal(on2.kind === 'data' && on2.error, '')
})

test('probeState clamps a bad cpu value', () => {
  const s = probeState(st({ cpu: 140 }), ok)
  assert.equal(s.kind === 'data' && s.cpu.text, '100%')
  const n = probeState(st({ cpu: -3 }), ok)
  assert.equal(n.kind === 'data' && n.cpu.text, '0%')
})

test('probeBytes moves up a unit instead of printing 1024.00', () => {
  assert.equal(probeBytes(1048575), '1.00 MB')
  assert.equal(probeBytes(1073741823), '1.00 GB')
  assert.equal(probeBytes(1023), '1023 B')
  assert.equal(probeBytes(1024 * 1023), '1023.00 KB')
  assert.equal(probeBytes(1024 ** 6 * 2), '2048.00 PB')
})

test('a stale answer is not trusted: offline, no speeds, uptime stops', () => {
  const p = probeState(st(), ok, LIVE_STALE_MS + 1)
  assert.equal(p.kind, 'data')
  if (p.kind !== 'data')
    return
  assert.equal(p.online, false)
  assert.equal(p.error, LIVE_STALE_ERROR)
  assert.deepEqual(p.rate, { up: '0 B/s', down: '0 B/s' })
  assert.equal(probeBadge(p), 'offline')
  const fresh = probeState(st(), ok, LIVE_STALE_MS)
  assert.equal(fresh.kind === 'data' && fresh.online, true)
  assert.equal(liveUptime(st({ uptime: 100 }), 0, LIVE_STALE_MS + 1), 100)
  assert.deepEqual(probeState(st({ online: false, at: null }), ok, LIVE_STALE_MS + 1), { kind: 'waiting', error: LIVE_STALE_ERROR })
})

test('connecting is not 离线', () => {
  assert.equal(probeBadge(probeState(undefined, ok)), 'offline')
  assert.equal(probeBadge(probeState(st({ online: false, at: null }), ok)), 'offline')
  assert.equal(probeBadge(probeState(st({ online: false, at: null, error: '登录失败' }), ok)), 'offline')
  assert.equal(probeBadge(probeState(undefined, { enabled: false })), null)
  assert.equal(probeBadge(probeState(st(), ok)), 'online')
  const c = probeState(st({ online: false, connecting: true, error: '旧的错误' }), ok)
  assert.equal(c.kind === 'data' && c.connecting, true)
  assert.equal(c.kind === 'data' && c.error, '')
  assert.equal(probeBadge(c), 'connecting')
  assert.equal(probeBadge(probeState(st({ online: false, error: '连接断开' }), ok)), 'offline')

})

test('the bar colour follows the rounded percent', () => {
  const p = probeState({ online: true, at: new Date().toISOString(), cpu: 1, memUsed: 1, memTotal: 2, diskUsed: 696, diskTotal: 1000, rxTotal: 0, txTotal: 0, rxRate: 0, txRate: 0, uptime: 1, load1: 0 } as never, ok)
  assert.ok('disk' in p)
  assert.equal((p as { disk: { text: string, level: string } }).disk.text, '70%')
  assert.equal((p as { disk: { level: string } }).disk.level, 'warn')
})

test('a cached report after returning to the servers page stays offline when stale', () => {
  const report = st({ source: 'agent', rxRate: 500 })
  const receivedAt = 1_000_000
  const reopenedAt = receivedAt + 5 * 60_000
  const view = probeState(report, ok, reopenedAt - receivedAt)
  assert.equal(probeBadge(view), 'offline')
  assert.equal(view.kind === 'data' && view.rate.down, '0 B/s')
})
