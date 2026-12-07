// v0.31 我的服务器: a card's errors / warnings / hints behind one flashing icon (cardAlerts).
import type { Relay, ServerLiveStatus, ServerPing, ServerPingRound, UsageServerRow } from '../src/api/types.ts'
import type { ServerRowModel } from '../src/utils/probeDashboard.ts'
import type { ServerAlert } from '../src/utils/serverAlerts.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { buildRow } from '../src/utils/probeDashboard.ts'
import { alertAckKey, alertActionDisabled, alertsLabel, alertSig, alertsPulse, cardAlerts, mergeSeen, readSeen, topLevel, writeSeen } from '../src/utils/serverAlerts.ts'
import { LIVE_STALE_ERROR } from '../src/utils/serverStatus.ts'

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
    statusMessage: '',
    deployedAt: '2026-12-01T00:00:00Z',
    activeJobId: null,
    upgradeAvailable: false,
    inbounds: [{ key: 'a', label: 'VLESS Reality', protocol: 'vless', port: 443, nodeId: 1 }],
    roleRelay: false,
    info: { autoRenew: false },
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
    uptime: 5 * 86400,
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

const round = (ms: number | null, lost = 0, error?: string): ServerPingRound => ({ at: '2026-12-05T10:00:00Z', ms, sent: 3, lost, ...(error ? { error } : {}) })
const ping = (rounds: ServerPingRound[], p: Partial<ServerPing> = {}): ServerPing => ({ kind: 'inbound', port: 443, every: 30, ms: rounds.at(-1)?.ms ?? null, loss: 0, rounds, ...p })

function row(s: Partial<Relay> = {}, o: { live?: ServerLiveStatus | null, usage?: UsageServerRow, ping?: ServerPing, age?: number } = {}): ServerRowModel {
  return buildRow(server(s), { live: o.live === null ? undefined : (o.live ?? live()), usage: o.usage, ping: o.ping, fav: false, age: o.age ?? 0, today })
}
const keys = (a: ServerAlert[]) => a.map(x => x.key)
const find = (a: ServerAlert[], k: string) => a.find(x => x.key === k)

test('alerts: a healthy server has none (no icon)', () => {
  const a = cardAlerts(row({}, { usage: usage(), ping: ping([round(40)]) }))
  assert.deepEqual(a, [])
  assert.equal(topLevel(a), null)
  assert.equal(alertsLabel(a), '')
  assert.equal(alertsPulse(a, null), false)
})

test('alerts: deploy state from the server record', () => {
  const failed = cardAlerts(row({ status: 'failed', statusMessage: '连接超时：无法连到 192.0.2.9:22（检查地址、SSH 端口和服务器防火墙）' }))
  assert.deepEqual(failed[0], { key: 'failed', level: 'error', title: '部署失败', text: '连接超时：无法连到 192.0.2.9:22（检查地址、SSH 端口和服务器防火墙）', sig: '连接超时：无法连到 192.0.2.9:22（检查地址、SSH 端口和服务器防火墙）', action: { kind: 'deploy', label: '重新部署' } })
  // no message: still says what happened
  assert.equal(find(cardAlerts(row({ status: 'failed' })), 'failed')?.text, '上次部署没有完成')

  // 连不上: an SSH problem → 编辑登录信息; otherwise check again
  assert.deepEqual(find(cardAlerts(row({ status: 'unreachable', statusMessage: 'SSH 握手失败' })), 'unreachable')?.action, { kind: 'edit', label: '编辑登录信息' })
  const down = find(cardAlerts(row({ status: 'unreachable', statusMessage: '所有协议都连不上。请确认服务器在运行。' })), 'unreachable')!
  assert.equal(down.level, 'error')
  assert.equal(down.title, '连不上')
  assert.deepEqual(down.action, { kind: 'test', label: '再检测一次' })

  assert.deepEqual(find(cardAlerts(row({ statusMessage: '卸载失败：SSH 连接超时' })), 'uninstall'), { key: 'uninstall', level: 'error', title: '卸载失败', text: 'SSH 连接超时', sig: '卸载失败：SSH 连接超时' })
  // a ready server with a note (1/2 个协议可用, certificate warning): warning
  assert.equal(find(cardAlerts(row({ statusMessage: '1/2 个协议可用' })), 'message')?.level, 'warning')

  // never deployed: a hint with the deploy button's own label
  const fresh = cardAlerts(row({ status: 'new', deployedAt: null }, { live: null }))
  assert.deepEqual(find(fresh, 'undeployed'), { key: 'undeployed', level: 'info', title: '未部署', text: '点「继续部署」把服务装到服务器上', action: { kind: 'deploy', label: '继续部署' } })
  assert.equal(find(cardAlerts(row({ status: 'new', deployedAt: null, inbounds: [] }, { live: null })), 'undeployed')?.action?.label, '部署')
  // 已从服务器卸载 (status new): a plain note
  assert.equal(find(cardAlerts(row({ status: 'new', deployedAt: null, statusMessage: '已从服务器卸载' }, { live: null })), 'message')?.level, 'info')

  const pending = find(cardAlerts(row({ pendingDeploy: true })), 'pending')!
  assert.equal(pending.level, 'warning')
  assert.equal(pending.title, '有改动未部署')
  assert.deepEqual(pending.action, { kind: 'deploy', label: '立即部署' })
})

test('alerts: a running job holds the deploy messages back (the job line says it)', () => {
  const a = cardAlerts(row({ activeJobId: 'j1', status: 'failed', statusMessage: 'SSH 握手失败', deployedAt: null }, { live: null }))
  assert.deepEqual(keys(a).filter(k => ['failed', 'undeployed', 'pending', 'message'].includes(k)), [])
})

test('alerts: live status — none (info), offline / no answer (error), connecting (nothing)', () => {
  const off = cardAlerts(row({ enabled: false }, { live: null }))
  assert.deepEqual(find(off, 'nolive'), { key: 'nolive', level: 'info', title: '已停用', text: '服务器已停用，不显示实时状态', sig: '服务器已停用，不显示实时状态' })
  const nocred = find(cardAlerts(row({ hasCredentials: false }, { live: null })), 'nolive')!
  // deployed: 状态上报 needs no saved login (v0.33)
  assert.equal(nocred.text, '保存 SSH 凭据后显示实时状态；也可以重新部署一次，改成服务器主动上报（要先在「系统设置」里填好 https 的订阅地址）')
  assert.deepEqual(nocred.action, { kind: 'edit', label: '编辑登录信息' })
  assert.equal(nocred.level, 'info')

  const offline = find(cardAlerts(row({}, { live: live({ online: false, error: 'SSH 连接超时' }) })), 'offline')!
  assert.equal(offline.level, 'error')
  assert.equal(offline.title, '已离线')
  assert.equal(offline.text, 'SSH 连接超时（显示的是最后一次数据）')
  assert.equal(find(cardAlerts(row({}, { live: live({ online: false }) })), 'offline')?.text, '显示的是最后一次数据')
  // the panel's polls fail: the answer is stale
  assert.equal(find(cardAlerts(row({}, { live: live(), age: 60_000 })), 'offline')?.text, `${LIVE_STALE_ERROR}（显示的是最后一次数据）`)
  // no sample yet, with an error
  const never = find(cardAlerts(row({}, { live: live({ at: '', online: false, error: '认证失败' }) })), 'nolive-error')!
  assert.equal(never.level, 'error')
  // the chip says 离线: the same word
  assert.equal(never.title, '已离线')
  assert.equal(never.text, '认证失败（还没有拿到过数据）')

  // connecting (first poll, reconnecting): no message, the dot says 连接中
  assert.deepEqual(cardAlerts(row({}, { live: null })), [])
  assert.deepEqual(cardAlerts(row({}, { live: live({ online: false, connecting: true }) })), [])
})

test('alerts: high load names the meters over the line', () => {
  const a = find(cardAlerts(row({}, { live: live({ cpu: 93, memUsed: 7 * GB, diskUsed: 95 * GB }) })), 'load')!
  assert.equal(a.level, 'warning')
  assert.equal(a.text, 'CPU 93% · 硬盘 95%')
  // offline: not 高负载 (the numbers are old)
  assert.equal(find(cardAlerts(row({}, { live: live({ cpu: 93, online: false }) })), 'load'), undefined)
})

test('alerts: 从家里到这台服务器', () => {
  const at = Date.parse('2026-12-05T10:00:00Z')
  const hm = new Date(at).toTimeString().slice(0, 5)
  const lost = find(cardAlerts({ ...row({}, { ping: ping([round(40), round(null, 3, '连接超时')], { error: '连接超时', loss: 50 }) }), now: at + 10 * 60_000 }), 'ping-lost')!
  assert.equal(lost.level, 'error')
  assert.equal(lost.title, '从家里连不上')
  // rounds run every 30 min: which round it was, and how to check now
  assert.equal(lost.text, `${hm} 那一轮测 TCP 443 都没有应答：连接超时。点「立即测」看看现在怎么样`)
  // a day later: 昨天
  assert.match(find(cardAlerts({ ...row({}, { ping: ping([round(null, 3)]) }), now: at + 86_400_000 }), 'ping-lost')!.text, new RegExp(`^昨天 ${hm} 那一轮`))
  // one lost attempt of three: the strip shows it, no message
  assert.equal(find(cardAlerts(row({}, { ping: ping([round(40, 1)]) })), 'ping-lost'), undefined)
  // measuring (no round yet): nothing
  assert.deepEqual(cardAlerts(row({}, { ping: ping([]) })), [])
  const none = find(cardAlerts(row({}, { ping: { kind: 'none', every: 30, ms: null, loss: null, rounds: [], error: '这台服务器没有能从家里直接测的 TCP 端口' } })), 'ping-none')!
  assert.equal(none.level, 'info')
  assert.equal(none.text, '这台服务器没有能从家里直接测的 TCP 端口')
})

test('alerts: v0.31.2 经中转测 (kind via)', () => {
  const via = (rounds: ServerPingRound[], p: Partial<ServerPing> = {}) => ping(rounds, { kind: 'via', port: 26727, viaRelayId: 4, viaRelayName: '搬瓦工美国加州', ...p })
  const lost = find(cardAlerts(row({}, { ping: via([round(null, 3, '连接超时')], { error: '连接超时' }) })), 'ping-lost')!
  assert.equal(lost.level, 'error')
  assert.equal(lost.title, '经 搬瓦工美国加州 连不上')
  assert.match(lost.text, /那一轮测 TCP 26727 都没有应答：连接超时。点「立即测」看看现在怎么样$/)
  assert.equal(find(cardAlerts(row({}, { ping: via([round(371)]) })), 'ping-lost'), undefined)
  // a skipped round: forwarding not allowed is a setting to fix (warning), no session is a hint
  const skip = (error: string): ServerPingRound => ({ at: '2026-12-05T10:00:00Z', ms: null, sent: 0, lost: 0, error })
  const fwd = find(cardAlerts(row({}, { ping: via([skip('中转机的 SSH 不允许转发（AllowTcpForwarding），没法经它测')], { ms: null, loss: null }) })), 'ping-skip')!
  assert.equal(fwd.level, 'warning')
  assert.equal(fwd.title, '经 搬瓦工美国加州 没测成')
  assert.match(fwd.text, /AllowTcpForwarding/)
  const conn = find(cardAlerts(row({}, { ping: via([skip('到中转机的 SSH 连接还没建立，这一轮没测')], { ms: null, loss: null }) })), 'ping-skip')!
  assert.equal(conn.level, 'info')
  // never 从家里连不上 for a skipped round
  assert.equal(find(cardAlerts(row({}, { ping: via([skip('x')]) })), 'ping-lost'), undefined)
  // kind none because of the 主中转
  const none = find(cardAlerts(row({}, { ping: { kind: 'none', every: 30, ms: null, loss: null, rounds: [], viaRelayId: 4, viaRelayName: '搬瓦工美国加州', error: '主中转「搬瓦工美国加州」没有保存 SSH 登录（或还没确认主机指纹），没法经它测' } })), 'ping-none')!
  assert.equal(none.title, '没法经中转测延迟')
  assert.match(none.text, /没有保存 SSH 登录/)
})

test('alerts: 本期流量 — 采集失败 (error), 快用完 / 已超出 (warning)', () => {
  const err = find(cardAlerts(row({}, { usage: usage({ lastError: 'ssh: timeout' }) })), 'quota-error')!
  assert.equal(err.level, 'error')
  assert.equal(err.title, '流量采集失败')
  assert.match(err.text, /ssh: timeout/)
  assert.equal(find(cardAlerts(row({}, { usage: usage({ periodUsed: 850 * GB }) })), 'quota-near')?.level, 'warning')
  const over = find(cardAlerts(row({}, { usage: usage({ periodUsed: 1100 * GB, level: 'crit' }) })), 'quota-over')!
  assert.equal(over.title, '本期流量已超出')
  // statistics off: the meter says 用量统计已关闭 itself, no message
  assert.deepEqual(cardAlerts(row({}, { usage: usage({ statsEnabled: false }) })), [])
})

test('alerts: 到期 — expired (error), within 7 days without auto-renew (warning), else nothing', () => {
  const exp = find(cardAlerts(row({ info: { expiresAt: '2026-12-02', autoRenew: false } })), 'expired')!
  assert.equal(exp.level, 'error')
  assert.equal(exp.title, '已过期 3 天')
  assert.deepEqual(exp.action, { kind: 'info', label: '购买与到期' })
  const soon = find(cardAlerts(row({ info: { expiresAt: '2026-12-10', autoRenew: false } })), 'expiring')!
  assert.equal(soon.level, 'warning')
  assert.equal(soon.text, '剩余 5 天（2026-12-10），没开自动续费')
  assert.deepEqual(cardAlerts(row({ info: { expiresAt: '2026-12-10', autoRenew: true } })), [])
  assert.deepEqual(cardAlerts(row({ info: { expiresAt: '2027-02-10', autoRenew: false } })), [])
})

test('alerts: sorted error > warning > info, the label names the first', () => {
  const a = cardAlerts(row(
    { pendingDeploy: true, info: { expiresAt: '2026-12-08', autoRenew: false } },
    { live: live({ online: false, error: 'SSH 连接超时' }), usage: usage({ lastError: 'x' }) },
  ))
  assert.deepEqual(a.map(x => x.level), ['error', 'error', 'warning', 'warning'])
  assert.deepEqual(keys(a), ['offline', 'quota-error', 'pending', 'expiring'])
  assert.equal(topLevel(a), 'error')
  assert.equal(alertsLabel(a), '4 条提示：已离线 等')
  assert.equal(alertsLabel(a.slice(0, 1)), '1 条提示：已离线')
  // info only: never pulses
  const info = cardAlerts(row({ hasCredentials: false, status: 'new', deployedAt: null }, { live: null }))
  assert.deepEqual(info.map(x => x.level), ['info', 'info'])
  assert.equal(topLevel(info), 'info')
  assert.equal(alertsPulse(info, null), false)
})

test('alerts: the pulse stops once opened, a new or changed error pulses again; numbers do not count', () => {
  const a = cardAlerts(row({ status: 'failed', statusMessage: 'SSH 握手失败' }))
  assert.equal(alertsPulse(a, null), true)
  const seen = mergeSeen(null, a)
  assert.equal(alertsPulse(a, seen), false)
  // the same messages again: read
  assert.equal(alertsPulse(cardAlerts(row({ status: 'failed', statusMessage: 'SSH 握手失败' })), seen), false)
  // a changed error text
  assert.equal(alertsPulse(cardAlerts(row({ status: 'failed', statusMessage: '上传失败' })), seen), true)
  // one more message
  assert.equal(alertsPulse(cardAlerts(row({ status: 'failed', statusMessage: 'SSH 握手失败' }, { live: live({ online: false }) })), seen), true)
  // CPU 93% → 94%: the same 负载高
  const l1 = cardAlerts(row({}, { live: live({ cpu: 93 }) }))
  const l2 = cardAlerts(row({}, { live: live({ cpu: 94 }) }))
  assert.notEqual(l1[0]!.text, l2[0]!.text)
  assert.equal(alertSig(l1[0]!), alertSig(l2[0]!))
  assert.equal(alertsPulse(l2, mergeSeen(null, l1)), false)
  assert.equal(alertAckKey(7), 'sy-alert-ack:7')
})

test('alerts: a message that goes away does not make the others pulse again', () => {
  // 有改动未部署 + one lost ping round, opened; then the ping answers again
  const both = cardAlerts(row({ pendingDeploy: true }, { ping: ping([round(null, 3, '连接超时')]) }))
  assert.deepEqual(keys(both), ['ping-lost', 'pending'])
  const seen = mergeSeen(null, both)
  const later = cardAlerts(row({ pendingDeploy: true }, { ping: ping([round(40)]) }))
  assert.deepEqual(keys(later), ['pending'])
  assert.equal(alertsPulse(later, seen), false)
  // an info message coming or going next to a read error: still read
  const failed = cardAlerts(row({ status: 'failed', statusMessage: 'x' }))
  const withInfo = cardAlerts(row({ status: 'failed', statusMessage: 'x', hasCredentials: false }, { live: null }))
  assert.ok(withInfo.some(x => x.level === 'info'))
  assert.equal(alertsPulse(withInfo, mergeSeen(null, failed)), false)
  assert.equal(alertsPulse(failed, mergeSeen(null, withInfo)), false)
  // 负载高 comes back after it was read once: no pulse
  const hot = cardAlerts(row({}, { live: live({ cpu: 95 }) }))
  const s2 = mergeSeen(mergeSeen(null, hot), cardAlerts(row({}, { live: live({ cpu: 10 }) })))
  assert.equal(alertsPulse(hot, s2), false)
})

test('alerts: the ping reason changing from round to round (连接超时 → 连接失败) is not a new message', () => {
  const t = cardAlerts(row({}, { ping: ping([round(null, 3, '连接超时')], { error: '连接超时' }) }))
  const f = cardAlerts(row({}, { ping: ping([round(null, 3, '连接失败')], { error: '连接失败' }) }))
  assert.match(find(f, 'ping-lost')!.text, /连接失败。/)
  assert.equal(alertSig(find(t, 'ping-lost')!), alertSig(find(f, 'ping-lost')!))
  assert.equal(alertsPulse(f, mergeSeen(null, t)), false)
})

test('alerts: 卸载失败 wins over the status it kept (failed / unreachable)', () => {
  for (const status of ['failed', 'unreachable'] as const) {
    const a = cardAlerts(row({ status, statusMessage: '卸载失败：SSH 握手失败' }))
    assert.deepEqual(keys(a).filter(k => ['failed', 'unreachable', 'uninstall'].includes(k)), ['uninstall'], status)
    assert.equal(find(a, 'uninstall')!.text, 'SSH 握手失败')
    assert.equal(find(a, 'uninstall')!.action, undefined)
  }
})

test('alerts: each action shows once (部署失败 on a server never deployed, 部署失败 + 有改动未部署)', () => {
  const fresh = cardAlerts(row({ status: 'failed', statusMessage: '目标机没有运行 systemd', deployedAt: null }, { live: null }))
  assert.equal(find(fresh, 'undeployed'), undefined)
  assert.deepEqual(fresh.filter(x => x.action?.kind === 'deploy').map(x => x.key), ['failed'])
  const both = cardAlerts(row({ status: 'failed', statusMessage: 'x', pendingDeploy: true }))
  assert.deepEqual(keys(both), ['failed', 'pending'])
  assert.deepEqual(both.filter(x => x.action?.kind === 'deploy').map(x => x.key), ['failed'])
  // pending keeps its text without the link
  assert.equal(find(both, 'pending')!.title, '有改动未部署')
  // 连不上 (SSH) + no saved login: 编辑登录信息 once, on the error
  const edit = cardAlerts(row({ status: 'unreachable', statusMessage: 'SSH 握手失败', hasCredentials: false }, { live: null }))
  assert.deepEqual(edit.filter(x => x.action?.kind === 'edit').map(x => x.key), ['unreachable'])
})

test('alerts: the links are off where the card turns the same action off', () => {
  assert.equal(alertActionDisabled('edit', { busy: true, testing: false }), true)
  assert.equal(alertActionDisabled('deploy', { busy: true, testing: false }), true)
  assert.equal(alertActionDisabled('test', { busy: false, testing: true }), true)
  assert.equal(alertActionDisabled('test', { busy: false, testing: false }), false)
  assert.equal(alertActionDisabled('info', { busy: true, testing: true }), false)
})

test('alerts: the acknowledgement store (merge, cap, broken or failing storage)', () => {
  const mem = new Map<string, string>()
  const store = { getItem: (k: string) => mem.get(k) ?? null, setItem: (k: string, v: string) => void mem.set(k, v) }
  const a = cardAlerts(row({ status: 'failed', statusMessage: 'SSH 握手失败' }))
  assert.equal(readSeen(store, 3), null)
  writeSeen(store, 3, mergeSeen(null, a))
  assert.equal(mem.has('sy-alert-ack:3'), true)
  assert.deepEqual(readSeen(store, 3), a.map(alertSig))
  assert.equal(alertsPulse(a, readSeen(store, 3)), false)
  // merging the same list again changes nothing; many lists keep the newest 40
  assert.deepEqual(mergeSeen(readSeen(store, 3), a), a.map(alertSig))
  let seen: string[] = []
  for (let n = 0; n < 60; n++)
    seen = mergeSeen(seen, cardAlerts(row({ status: 'failed', statusMessage: `e${n}` })))
  assert.equal(seen.length, 40)
  assert.ok(seen.includes('error|failed|e59'))
  assert.ok(!seen.includes('error|failed|e0'))
  // broken JSON, not a list: nothing stored
  mem.set('sy-alert-ack:4', '{')
  assert.equal(readSeen(store, 4), null)
  mem.set('sy-alert-ack:4', '"x"')
  assert.equal(readSeen(store, 4), null)
  // storage off (Safari private mode, quota): no throw
  const broken = { getItem: () => { throw new Error('SecurityError') }, setItem: () => { throw new Error('QuotaExceededError') } }
  assert.equal(readSeen(broken, 1), null)
  assert.doesNotThrow(() => writeSeen(broken, 1, ['x']))
  assert.equal(readSeen(undefined, 1), null)
})
