// v0.33 我的服务器: 实时状态 and 延迟 are pushed over /api/live (topics servers / serverPing) instead of
// a 3 s poll that held a lease; the latency strip is 24 h of 30-minute rounds with 「立即测」.
// Wiring checks on the sources (the SFCs and the store need Vue / aliases node:test cannot load).
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'

const root = join(dirname(fileURLToPath(import.meta.url)), '..')
const read = (rel: string) => readFileSync(join(root, rel), 'utf8')
const script = (src: string) => src.slice(0, src.indexOf('</script>'))

test('v0.33 ServersView: live topics, no 3 s serversApi.status poll, cached value at once', () => {
  const v = read('src/views/ServersView.vue')
  const js = script(v)
  assert.doesNotMatch(js, /serversApi\.status\(/, 'the page no longer polls the status endpoint')
  assert.doesNotMatch(js, /setInterval\(\(\) => void loadStatus\(\), 3_?000\)/)
  assert.doesNotMatch(js, /\?live=1/)
  assert.match(js, /useLiveTopic<ServersLive>\('servers'\)/)
  assert.match(js, /useLiveTopic<ServerPingLive>\('serverPing'\)/)
  // the age of the shown value is when the topic received it (the store keeps it between visits)
  assert.match(js, /liveView\(serversLive\.data\.value\?\.servers, liveStore\.receivedAt\.servers, waitFrom\.value\)/)
  assert.match(js, /pingView\(pingLive\.data\.value\?\.ping, pingPatch\.value, liveStore\.receivedAt\.serverPing\)/)
  // the tab coming back starts a new wait (an old value shows as 连接中 until the snapshot)
  assert.match(js, /function onVisibility\(\) \{\s*if \(document\.visibilityState === 'visible'\)\s*waitFrom\.value = Date\.now\(\)/)
  // the list reload every 15 s stays, only while the tab is visible
  assert.match(js, /if \(document\.visibilityState === 'visible'\)\s*void reload\(\)\s*\}, 15_000\)/)
})

test('v0.33 ServersView: 立即测 per server, 全部测一次 and the interval setting', () => {
  const v = read('src/views/ServersView.vue')
  assert.match(v, /const r = await serversApi\.ping\(ids\)/)
  assert.match(v, /@click="pingNow\(\)"/)
  assert.match(v, /@ping="pingNow\(\[r\.id\]\)"/)
  assert.match(v, /@ping="\(r: Relay\) => pingNow\(\[r\.id\]\)"/)
  assert.match(v, /:pinging="pinging\.has\(r\.id\)"/)
  assert.match(v, /serversApi\.pingSettings\(\)/)
  assert.match(v, /serversApi\.setPingSettings\(v\)/)
  assert.match(v, /\{ label: '每 30 分钟', value: 30 \}/)
  assert.match(v, /\{ label: '每 1 小时', value: 60 \}/)
  // phones: the same behind one 「延迟」 button (the toolbar row does not wrap)
  assert.match(v, /<a-popover v-else v-model:open="pingPopOpen"/)
  // the answer is merged right away (until a newer push)
  assert.match(v, /pingPatch\.value = \{ at: Date\.now\(\), ping: \{ \.\.\.prev, \.\.\.\(r\?\.ping \?\? \{\}\) \} \}/)
  // the message follows the answer (still measuring, skipped), not a blind 「全部测完了」
  assert.match(v, /const note = pingNowNote\(r\?\.ping, ids, sentAt\)/)
  assert.doesNotMatch(v, /'全部测完了'/)
  // the interval changed elsewhere (another tab): the select follows the push
  assert.match(v, /const pushedEvery = computed\(\(\) => pingEveryMinOf\(pingLive\.data\.value\?\.ping\)\)/)
  assert.match(v, /watch\(pushedEvery, \(v\) => \{\s*if \(v !== null && !pingEverySaving\.value && pingEvery\.value !== null\)\s*pingEvery\.value = v/)
})

test('v0.33 api + live store: the endpoints, both topics from one fallback request', () => {
  const api = read('src/api/servers.ts')
  // v0.33: the fallback says someone is looking (3 s reports, SSH for servers without 状态上报)
  assert.match(api, /status: \(\) => http\.get<ServerStatusResponse>\('\/servers\/status\?live=1', \{ silent: true \}\)/)
  assert.match(api, /ping: \(ids\?: number\[\]\) => http\.post<ServerPingNowResponse>\('\/servers\/ping', ids\?\.length \? \{ ids \} : \{\}/)
  assert.match(api, /http\.get<ServerPingSettings>\('\/servers\/ping\/settings'/)
  assert.match(api, /http\.put<ServerPingSettings>\('\/servers\/ping\/settings', \{ everyMin \}/)
  const store = read('src/stores/live.ts')
  assert.match(store, /servers: 'servers',\s*serverPing: 'servers',/)
  assert.match(store, /const r = await serversApi\.status\(\)/)
  assert.match(store, /set\('servers', \{ servers: r\?\.servers \?\? \{\} \}\)/)
  assert.match(store, /set\('serverPing', \{ ping: r\.ping \}\)/)
  assert.match(store, /const FETCH_KEYS: readonly FetchKey\[\] = \['devices', 'traffic', 'host', 'failover', 'alerts', 'servers'\]/)
  assert.match(store, /return \{[^}]*receivedAt[^}]*\}/)
  const types = read('src/api/types.ts')
  assert.match(types, /export type LiveTopic = [^\n]*'servers' \| 'serverPing'/)
  assert.match(types, /window\?: number/)
  assert.match(types, /nextAt\?: string/)
  assert.match(types, /measuring\?: boolean/)
  assert.match(types, /manual\?: boolean/)
})

test('v0.33 strip: time slots, 立即测 icon, no 30 秒 / 只在打开 anywhere', () => {
  const ps = read('src/components/servers/PingStrip.vue')
  assert.match(ps, /pingTimeSlots\(props\.ping, now\.value, props\.slots\)/)
  assert.match(ps, /pingSlotText\(ticks\.value\[idx\.value\]\?\.sl, props\.ping, now\.value\)/)
  assert.match(ps, /const schedule = pingScheduleText\(p\)/)
  // the header icon (18px, fits the fixed 18px header line) and the table's
  assert.equal([...ps.matchAll(/class="sy-ps-run"/g)].length, 2)
  assert.match(ps, /<SyncOutlined :spin="measuring" aria-hidden="true" \/>/)
  assert.match(ps, /:aria-label="runLabel"/)
  assert.match(ps, /\{\{ windowText \}\}丢包 \{\{ lossText\(ping\.loss\) \}\}/)
  assert.match(ps, /<span v-if="hasRounds && nextText" class="sy-ps-next">/)
  for (const f of ['src/components/servers/PingStrip.vue', 'src/utils/probeDashboard.ts', 'src/utils/serverAlerts.ts', 'src/components/servers/ServerCard.vue', 'src/components/servers/ServerTable.vue', 'src/views/ServersView.vue']) {
    const src = read(f)
    assert.doesNotMatch(src, /每 \$\{every\} 秒|每 30 秒|只在打开「我的服务器」时测|最近 15 分钟/, f)
  }
  // card and table hand the click up; the table shows the newest 12 slots
  const card = read('src/components/servers/ServerCard.vue')
  assert.match(card, /:runnable="!!ping && server\.enabled" :probing="pinging" @probe="emit\('ping'\)"/)
  const table = read('src/components/servers/ServerTable.vue')
  assert.match(table, /compact :slots="12" :runnable="record\.server\.enabled" :probing="!!pinging\?\.has\(record\.server\.id\)" @probe="emit\('ping', record\.server\)"/)
})
