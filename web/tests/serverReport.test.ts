// v0.33 servers push their 实时状态 (the 上报程序), SSH only while a page is open: the 状态来源 hint,
// the 状态上报 messages, the kind via help and where the SFCs show them.
import type { Relay, ServerLiveStatus, ServerPing } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { buildRow, pingViaHelp } from '../src/utils/probeDashboard.ts'
import { alertsPulse, cardAlerts } from '../src/utils/serverAlerts.ts'
import { agoText, REPORT_OFF_TEXT, REPORT_OFF_TITLE, REPORT_WAITING_TITLE, reportTip, statusSourceHint } from '../src/utils/serverStatus.ts'

const root = join(dirname(fileURLToPath(import.meta.url)), '..')
const read = (rel: string) => readFileSync(join(root, rel), 'utf8')
const GB = 1024 ** 3
const AT = '2026-12-05T10:00:00Z'
const T = Date.parse(AT)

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
    at: AT,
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

function alertsOf(st: ServerLiveStatus | undefined, s: Relay = server()) {
  const row = buildRow(s, { live: st, age: 0, fav: false, today: new Date(2026, 11, 5, 12, 0) })
  return cardAlerts({ ...row })
}

test('agoText: seconds under a minute, never negative, then minutes / hours / days', () => {
  assert.equal(agoText(AT, T + 3_400), '3 秒前')
  assert.equal(agoText(AT, T + 59_999), '59 秒前')
  assert.equal(agoText(AT, T + 200), '刚刚')
  // the browser's clock a little behind the panel's
  assert.equal(agoText(AT, T - 5_000), '刚刚')
  assert.equal(agoText(AT, T + 61_000), '1 分钟前')
  assert.equal(agoText(AT, T + 2 * 3600_000), '2 小时前')
  assert.equal(agoText(AT, T + 3 * 86400_000), '3 天前')
  assert.equal(agoText(null, T), '')
  assert.equal(agoText('nope', T), '')
})

test('statusSourceHint: 服务器上报 · N 秒前, only for a report', () => {
  const a = statusSourceHint(live({ source: 'agent', agent: '0.2.0', report: 'ok' }), T + 3_000)!
  assert.equal(a.source, 'agent')
  assert.equal(a.text, '服务器上报 · 3 秒前')
  assert.equal(a.short, '上报 · 3 秒前')
  assert.match(a.title, /上报程序（版本 0\.2\.0）/)
  // no version: no 「（版本 ）」
  assert.doesNotMatch(statusSourceHint(live({ source: 'agent' }), T)!.title, /版本/)

  assert.equal(statusSourceHint(live({ source: 'ssh' }), T), null)

  // no entry, no sample yet, an older backend (no source): nothing to say
  assert.equal(statusSourceHint(undefined, T), null)
  assert.equal(statusSourceHint(live({ source: 'agent', at: null }), T), null)
  assert.equal(statusSourceHint(live(), T), null)
})

test('beginner wording: 上报程序, never 「agent」 in visible text', () => {
  const hints = [
    statusSourceHint(live({ source: 'agent', agent: '1.0' }), T)!,
  ]
  const texts = hints.flatMap(h => [h.text, h.short, h.title])
  for (const r of ['none', 'waiting', 'off'] as const) {
    const t = reportTip(r, server())!
    texts.push(t.title, t.text)
  }
  for (const r of [undefined, 'ok', 'none', 'waiting', 'off'] as const)
    texts.push(pingViaHelp('洛杉矶', '的 TCP 443', '每 30 分钟测一轮', r))
  for (const t of texts)
    assert.doesNotMatch(t, /agent/i, t)
  // the Vue templates neither (the field names in script are fine)
  for (const f of ['src/components/servers/ServerCard.vue', 'src/components/servers/ServerTable.vue', 'src/components/servers/PingStrip.vue', 'src/views/ServerDetailView.vue', 'src/views/ServersView.vue']) {
    const src = read(f)
    const tpl = src.slice(src.indexOf('<template>'), src.lastIndexOf('</template>'))
    assert.doesNotMatch(tpl.replace(/<!--[\s\S]*?-->/g, ''), />[^<]*agent[^<]*</i, f)
  }
})

test('reportTip: waiting = warning (address / 反代), none on a deployed server = info (redeploy)', () => {
  const w = reportTip('waiting', server())!
  assert.equal(w.level, 'warning')
  assert.equal(w.title, '最近没有收到服务器的状态上报')
  assert.match(w.text, /订阅公网地址/)
  assert.match(w.text, /https/)
  assert.match(w.text, /反向代理/)
  assert.match(w.text, /\/sub\//)
  const n = reportTip('none', server())!
  assert.equal(n.level, 'info')
  assert.equal(n.text, '重新部署一次即可启用服务器主动上报')
  // not deployed / disabled: redeploying is not the point; ok / older backend: nothing
  assert.equal(reportTip('none', server({ deployedAt: null })), null)
  assert.equal(reportTip('none', server({ enabled: false })), null)
  assert.equal(reportTip('ok', server()), null)
  assert.equal(reportTip(undefined, server()), null)
})

test('reportTip / statusSourceHint: off = fill in the subscription address first, a redeploy alone would not help', () => {
  const why = '先在设置里填订阅的公网地址（https）才能用状态上报'
  const o = reportTip('off', server(), why)!
  assert.equal(o.key, 'report-off')
  assert.equal(o.level, 'info')
  assert.equal(o.title, REPORT_OFF_TITLE)
  assert.ok(o.text.startsWith(why))
  assert.ok(o.text.endsWith(REPORT_OFF_TEXT))
  assert.match(o.text, /系统设置/)
  assert.equal(reportTip('off', server())!.text, REPORT_OFF_TEXT)
  assert.equal(reportTip('off', server({ deployedAt: null })), null)
  assert.equal(reportTip('off', server({ enabled: false })), null)
  // the card: no deploy link (deploying alone does nothing), the detail page links to 系统设置
  const off = alertsOf(live({ source: 'ssh', report: 'off', reportWhy: why })).find(a => a.key === 'report-off')!
  assert.equal(off.level, 'info')
  assert.equal(off.action, undefined)
  assert.ok(off.text.startsWith(why))
  const detail = read('src/views/ServerDetailView.vue')
  assert.match(detail, /reportTip\(liveEntry\.value\?\.report, s\.value, liveEntry\.value\?\.reportWhy\)/)
  assert.match(detail, /v-else-if="report\.key === 'report-off'" #action>\s*<RouterLink :to="\{ name: 'system', query: \{ focus: 'subscriptionBaseUrl' \} \}">/)
})

test('cardAlerts: the 状态上报 messages (card and table share them)', () => {
  const waiting = alertsOf(live({ source: 'ssh', report: 'waiting' })).find(a => a.key === 'report-waiting')!
  assert.equal(waiting.level, 'warning')
  assert.equal(waiting.title, REPORT_WAITING_TITLE)
  // a warning the user has not seen pulses; the info one never does
  assert.equal(alertsPulse([waiting], []), true)
  const none = alertsOf(live({ source: 'ssh', report: 'none' })).find(a => a.key === 'report-none')!
  assert.equal(none.level, 'info')
  assert.deepEqual(none.action, { kind: 'deploy', label: '重新部署' })
  assert.equal(alertsPulse([none], []), false)
  // ok, an older backend, a job running (the deploy changes it), not deployed: none of them
  assert.ok(!alertsOf(live({ source: 'agent', report: 'ok' })).some(a => a.key.startsWith('report-')))
  assert.ok(!alertsOf(live({ source: 'ssh' })).some(a => a.key.startsWith('report-')))
  assert.ok(!alertsOf(live({ report: 'waiting' }), server({ activeJobId: 'j1' })).some(a => a.key.startsWith('report-')))
  assert.ok(!alertsOf(live({ report: 'none' }), server({ deployedAt: null, status: 'new' })).some(a => a.key === 'report-none'))
  // 有改动未部署 keeps the deploy link (more severe); the info one loses it
  const both = alertsOf(live({ report: 'none' }), server({ pendingDeploy: true }))
  assert.ok(both.find(a => a.key === 'pending')!.action)
  assert.equal(both.find(a => a.key === 'report-none')!.action, undefined)
})

test('pingViaHelp: the 主中转\'s 上报程序 dials the exit when reporting', () => {
  const ok = pingViaHelp('洛杉矶', '的 TCP 443', '每 30 分钟测一轮', 'ok')
  assert.match(ok, /家里 → 洛杉矶 → 这台/)
  assert.match(ok, /「洛杉矶」上的上报程序去连这台服务器的 TCP 443/)
  assert.match(ok, /中转端口/)
  assert.doesNotMatch(ok, /SSH/)
  for (const r of ['none', 'off', 'waiting'] as const) {
    const fb = pingViaHelp('洛杉矶', '', '每 30 分钟测一轮', r)
    assert.match(fb, /恢复上报后才会继续测/)
    assert.doesNotMatch(fb, /SSH/)
    assert.doesNotMatch(fb, /上报程序去连/)
  }
  assert.match(pingViaHelp('洛杉矶', '', '', 'none'), /重新部署「洛杉矶」一次就会装上/)
  assert.match(pingViaHelp('洛杉矶', '', '', 'off'), /先在「系统设置」里填好 https 的订阅地址，再重新部署「洛杉矶」一次就会装上/)
  assert.doesNotMatch(pingViaHelp('洛杉矶', '', '', 'none'), /系统设置/)
  assert.match(pingViaHelp('洛杉矶', '', '', 'waiting'), /没有发来状态上报/)
  // No live entry: describe how reporting measures the route.
  const unknown = pingViaHelp('洛杉矶', '', '', undefined)
  assert.match(unknown, /上报程序去连这台服务器/)
  assert.doesNotMatch(unknown, /SSH/)
})

test('buildRow: the 主中转\'s 状态上报 for kind via only', () => {
  const lives = new Map<number, ServerLiveStatus>([[7, live({ source: 'agent', report: 'ok' })], [8, live({ source: 'ssh', report: 'none' })]])
  const via = (id: number): ServerPing => ({ kind: 'via', port: 443, viaRelayId: id, viaRelayName: 'r', every: 1800, ms: null, loss: null, rounds: [] })
  const liveOf = (id: number) => lives.get(id)
  assert.equal(buildRow(server(), { age: 0, fav: false, ping: via(7), liveOf }).viaReport, 'ok')
  assert.equal(buildRow(server(), { age: 0, fav: false, ping: via(8), liveOf }).viaReport, 'none')
  assert.equal(buildRow(server(), { age: 0, fav: false, ping: via(9), liveOf }).viaReport, undefined)
  assert.equal(buildRow(server(), { age: 0, fav: false, ping: { ...via(7), kind: 'inbound' }, liveOf }).viaReport, undefined)
})

test('SFCs: the card\'s address line, the table\'s state cell, the detail page, the strip', () => {
  const card = read('src/components/servers/ServerCard.vue')
  assert.match(card, /const source = computed\(\(\) => statusSourceHint\(props\.live, clock\.value\)\)/)
  assert.match(card, /cardAlerts\(\{ server: props\.server, probe: probe\.value, live: props\.live,/)
  assert.match(card, /<span v-if="source" class="sy-pc-src flex-none sy-num" :title="sourceTitle">/)
  assert.match(card, /:via-report="viaReport"/)
  // fixed height: the address line stays one 18px line; a narrow card drops 检测于, then the long words
  const css = card.slice(card.indexOf('<style'))
  assert.match(css, /\.sy-pc-meta \{ container-type: inline-size; \}/)
  assert.match(css, /@container \(max-width: 400px\) \{\s*\.sy-pc-meta-src > \.sy-pc-checked \{ display: none; \}/)
  assert.match(css, /@container \(max-width: 250px\) \{\s*\.sy-pc-src-long \{ display: none; \}\s*\.sy-pc-src-short \{ display: inline; \}/)
  // the card itself never becomes a container (it is a subgrid)
  assert.doesNotMatch(css, /\.sy-pc \{[^}]*container-type/)

  const table = read('src/components/servers/ServerTable.vue')
  assert.match(table, /return statusSourceHint\(r\.live, clock\.value\)/)
  assert.match(table, /<div v-else-if="sourceOf\(record\)" class="sy-st-src text-caption text-sy-faint sy-num" :title="sourceOf\(record\)!\.title">/)

  const view = read('src/views/ServersView.vue')
  assert.match(view, /liveOf: id => liveStatus\.value\.get\(id\)/)
  assert.match(view, /v-for="\{ server: r, ping: pg, fav, viaReport \} in filtered"/)

  const detail = read('src/views/ServerDetailView.vue')
  assert.match(detail, /useLiveTopic<ServersLive>\('servers'\)/)
  assert.match(detail, /<dt>状态来源<\/dt>/)
  assert.match(detail, /reportTip\(liveEntry\.value\?\.report, s\.value, liveEntry\.value\?\.reportWhy\)/)
  assert.match(detail, /<a-alert v-if="report" :type="report\.level"/)

  const strip = read('src/components/servers/PingStrip.vue')
  assert.match(strip, /viaReport\?: ServerReportState/)
})
