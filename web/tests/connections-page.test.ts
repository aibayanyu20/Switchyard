// v0.32 连接 page: source-level checks of the SFCs, the route / nav wiring and the polling (the
// views import stores and antd, so they can't be loaded under node:test directly).
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { test } from 'node:test'

const src = (p: string) => readFileSync(new URL(`../src/${p}`, import.meta.url), 'utf8')
const tpl = (s: string) => s.slice(s.indexOf('<template>'), s.indexOf('<style'))
const style = (s: string) => s.slice(s.indexOf('<style')).replace(/\/\*[\s\S]*?\*\//g, '')
const VIEW = src('views/ConnectionsView.vue')
const COMPONENTS = readdirSync(new URL('../src/components/connections/', import.meta.url)).filter(f => f.endsWith('.vue'))

test('route: /connections 「连接」, a wide dashboard page in the main nav right after 流量与用量', () => {
  const router = src('router/index.ts')
  assert.match(router, /path: 'connections', name: 'connections', component: \(\) => import\('@\/views\/ConnectionsView\.vue'\), meta: \{ title: '连接', nav: 'main', order: 8, icon: ApiOutlined, wide: true \}/)
  const order = (n: string) => Number(new RegExp(`path: '${n}', name: '${n}'[^\\n]*order: (\\d+)`).exec(router)?.[1])
  assert.equal(order('connections'), order('usage') + 1)
  assert.ok(order('rules') > order('connections'))
  const nav = src('components/common/nav.ts')
  assert.match(nav, /\{ name: 'connections', label: '连接', icon: ApiOutlined, group: 'main', section: 'ops', tab: false \}/)
  assert.ok(nav.indexOf('name: \'usage\'') < nav.indexOf('name: \'connections\'') && nav.indexOf('name: \'connections\'') < nav.indexOf('name: \'rules\''))
})

test('page: header with the subtitle and the (?) help, summary tiles, the three tabs', () => {
  assert.match(VIEW, /<PageHeader title="连接" sub="谁在用网、连到哪里、走哪条线路">/)
  assert.match(VIEW, /<template #title-extra>\s*<ConnHelp \/>/)
  // phones have no title row: the help sits where the primary button would
  assert.match(VIEW, /<template v-if="mobile" #primary>\s*<ConnHelp \/>/)
  assert.match(src('components/connections/ConnHelp.vue'), /v-for="\(t, i\) in CONN_LIMITS"/)
  assert.match(VIEW, /<ConnSummary :list="live"/)
  for (const t of ['正在连接 ', '已结束', '请求日志'])
    assert.ok(VIEW.includes(`'${t}`) || VIEW.includes(`\`${t}`), t)
  const tiles = src('components/connections/ConnSummary.vue')
  for (const l of ['总下载速度', '总上传速度', '连接数', '最占带宽的设备'])
    assert.ok(tiles.includes(`'${l}'`), l)
})

test('polling: only while the browser tab is visible and not paused; the log / 已结束 only on their tab', () => {
  const poll = src('composables/useVisiblePoll.ts')
  assert.match(poll, /document\.visibilityState === 'visible' && toValue\(active\)/)
  assert.match(poll, /addEventListener\('visibilitychange', onVisibility\)/)
  assert.match(poll, /removeEventListener\('visibilitychange', onVisibility\)/)
  // hidden: the planned call is dropped (the server lease runs out by itself)
  assert.match(poll, /else \{\s*clearTimeout\(timer\)/)
  assert.match(VIEW, /useVisiblePoll\(loadLive, 1000, \(\) => !paused\.live\)/)
  // r20: a saved day is static, the live lists are polled only for today's live view
  assert.match(VIEW, /useVisiblePoll\(loadClosed, 2000, \(\) => tab\.value === 'closed' && !paused\.closed && day\.value === LIVE_DAY\)/)
  assert.match(VIEW, /useVisiblePoll\(loadLog, 1500, \(\) => tab\.value === 'log' && !paused\.log && day\.value === LIVE_DAY\)/)
  // no setInterval of its own, no WebSocket topic: the contract is HTTP polling
  assert.doesNotMatch(VIEW, /setInterval|useLiveTopic/)
  // incremental with the cursor, capped client-side
  // (v0.32 review: the server's epoch goes back too, so a restart starts the lists over)
  assert.match(VIEW, /\{ since: closedSeq, epoch: closedEpoch, limit: CLOSED_CAP \}/)
  assert.match(VIEW, /\{ since: logSeq, epoch: logEpoch, limit: LOG_CAP \}/)
  assert.match(VIEW, /const reset = first \|\| r\.reset \|\| \(!!logEpoch && r\.epoch !== logEpoch\)/)
  assert.match(VIEW, /mergeNewestFirst\(logRows\.value, r\.rows \?\? \[\], reset, LOG_CAP\)/)
  // the background GETs never raise the global error toast
  const api = src('api/connections.ts')
  for (const m of ['list', 'closed', 'log', 'settings'])
    assert.match(api, new RegExp(`${m}: [^\\n]*\\{ silent: true \\}`), m)
  assert.match(api, /fast: o\.fast === false \? 0 : undefined/)
})

test('断开: one row asks nothing, 断开筛选出的全部 confirms with the count (≤ 500 ids)', () => {
  const one = VIEW.slice(VIEW.indexOf('async function closeOne'), VIEW.indexOf('const closingMany'))
  assert.doesNotMatch(one, /confirm/)
  assert.match(one, /feedback\.message\.success\('已断开'\)/)
  assert.match(one, /e\.status === 404/)
  const many = VIEW.slice(VIEW.indexOf('async function closeShown'), VIEW.indexOf('// ---- 清空'))
  assert.match(many, /\.slice\(0, CLOSE_MANY_MAX\)/)
  assert.match(many, /feedback\.confirm\(\{\s*title: `断开筛选出的 \$\{ids\.length\} 条连接？`/)
  assert.match(many, /danger: true/)
  assert.match(VIEW, /v-if="tab === 'live' && narrowed && liveShown\.length"/)
})

test('empty states: sing-box not running links to 系统设置; no connections; recording off', () => {
  assert.match(VIEW, /title="sing-box 没有运行"/)
  assert.match(VIEW, /<RouterLink :to="\{ name: 'system' \}">/)
  assert.match(VIEW, /title="现在没有连接"/)
  assert.match(VIEW, /title="后台记录已关闭"/)
  assert.match(VIEW, /@click="setRecording\(true\)"/)
  assert.match(VIEW, /connectionsApi\.saveSettings\(\{ record: v \}\)/)
})

test('phones: cards (no table), filters in the ListToolbar drawer, no 全选', () => {
  assert.match(VIEW, /<ConnCards v-if="mobile" mode="live"/)
  assert.match(VIEW, /<ConnTable v-else /)
  assert.match(VIEW, /:selectable="false"/)
  const lt = src('components/common/ListToolbar.vue')
  assert.match(lt, /v-if="selectable"/)
  assert.match(lt, /selectable: true \}\)/)
})

test('numbers: the body font with equal-width figures, never the mono font', () => {
  for (const f of [...COMPONENTS.map(c => `components/connections/${c}`), 'views/ConnectionsView.vue']) {
    const s = src(f)
    assert.doesNotMatch(tpl(s), /class="[^"]*\bmono\b/, f)
    assert.doesNotMatch(style(s), /font-family:\s*var\(--sy-font-mono\)/, f)
    assert.doesNotMatch(s, /font-mono-sy/, f)
  }
  for (const f of ['ConnTable', 'ClosedTable', 'ConnSummary', 'ConnCards'])
    assert.match(tpl(src(`components/connections/${f}.vue`)), /sy-num/, f)
})

test('colour only for meaning, tokens only: 经 X accent, 直连 outlined, 拦截 red background + icon', () => {
  const r = src('components/connections/ConnRoute.vue')
  assert.match(r, /const CHIP = \{ accent: 'sy-chip-accent', plain: 'sy-chip-plain', bad: 'sy-cr-bad' \}/)
  assert.match(r, /\.sy-cr-bad \{ background: var\(--sy-bad-soft\); color: var\(--sy-fg\); \}/)
  for (const f of [...COMPONENTS.map(c => `components/connections/${c}`), 'views/ConnectionsView.vue']) {
    const css = style(src(f))
    assert.doesNotMatch(css, /#[0-9a-f]{3,8}\b|rgba?\(/i, f)
    for (const m of css.matchAll(/var\(--([\w-]+)\)/g))
      assert.match(m[1]!, /^sy-/, `${f}: ${m[0]}`)
  }
})

test('the 节点 page takes ?q= (the 线路 links)', () => {
  const nv = src('views/NodesView.vue')
  assert.match(nv, /watch\(\(\) => route\.query\.q, \(v\) => \{/)
  assert.match(src('components/connections/ConnRoute.vue'), /\{ name: 'nodes', query: \{ q: props\.route\.name \} \}/)
})

test('review fixes: stale answers dropped, epoch passed back, server-side filters for 正在连接', () => {
  // a poll that left before 暂停 / 清空 never lands
  assert.match(VIEW, /if \(gen !== liveGen\)\s*return/)
  assert.match(VIEW, /if \(gen !== closedGen\)\s*return/)
  assert.match(VIEW, /if \(gen !== logGen\)\s*return/)
  assert.match(VIEW, /closedGen\+\+ \/\/ a poll on its way/)
  assert.match(VIEW, /function togglePause\(\) \{[\s\S]*?liveGen\+\+/)
  // a restart of the server starts the lists over
  assert.match(VIEW, /\{ since: closedSeq, epoch: closedEpoch, limit: CLOSED_CAP \}/)
  assert.match(VIEW, /\{ since: logSeq, epoch: logEpoch, limit: LOG_CAP \}/)
  assert.match(VIEW, /r\.epoch !== closedEpoch/)
  // 正在连接: filters, sort and order go to the server; off that tab only the tiles (limit 0)
  assert.match(VIEW, /\.\.\.liveQuery\(filter\.value\), sort: sortKey\.value/)
  assert.match(VIEW, /: \{ limit: 0 \}/)
  assert.match(VIEW, /facetOptions\(facets\.value\.devices, 'device', keep\)/)
  const tiles = src('components/connections/ConnSummary.vue')
  assert.match(tiles, /topView\(l\?\.top\)/)
  assert.match(tiles, /networkText\(t\.tcp \?\? 0, t\.udp \?\? 0\)/)
  assert.match(tiles, /全部连接共/)
})

test('review fixes: tables fit 1024 px, 断开 pinned, named action column, AA idle numbers, keyboard tooltips', () => {
  const t = src('components/connections/ConnTable.vue')
  assert.match(t, /\{ title: '操作', key: 'action', width: 56, align: 'right', fixed: 'right' \}/)
  assert.match(t, /<span v-if="column\.key === 'action'" class="sr-only">操作<\/span>/)
  assert.match(t, /:scroll="\{ x: scrollX \}"/)
  assert.match(t, /width\.value >= TOTALS_MIN/)
  for (const f of ['ConnTable', 'ClosedTable', 'RequestLogTable']) {
    const c = src(`components/connections/${f}.vue`)
    assert.match(c, /usePageHold\(/, f)
    assert.match(c, /<ConnHoldNote v-if="hold\.holding\.value"/, f)
    assert.match(c, /<a-tooltip :title="connTargetTip\(record\)" placement="topLeft">\s*<span class="sy-ct-target" tabindex="0">/, f)
    assert.doesNotMatch(style(c), /\.sy-ct-idle \{ color: var\(--sy-faint\)/, f)
  }
  // no fixed table wider than a 1024 px window with the sider folded (~900 px)
  const width = (f: string, min: string) => {
    const c = src(`components/connections/${f}.vue`)
    const cols = c.slice(c.indexOf('const columns'), c.indexOf('const scrollX'))
    return [...cols.matchAll(/width: (\d+)/g)].reduce((n, m) => n + Number(m[1]), Number(new RegExp(`const TARGET_MIN = (\\d+)`).exec(c)?.[1] ?? min))
  }
  assert.ok(width('ClosedTable', '0') <= 900)
  assert.ok(width('RequestLogTable', '0') <= 900)
  const r = src('components/connections/ConnRoute.vue')
  assert.match(r, /if \(props\.route\.missing\)\s*return null/)
  assert.match(src('components/connections/ConnResult.vue'), /<a-tooltip v-if="v\.failed" :title="v\.failed\.tip">/)
  // phones: the target opens the card's details (no hover there)
  const cards = src('components/connections/ConnCards.vue')
  assert.match(cards, /<button type="button" class="sy-cc-top" :aria-expanded="open\.has\(keyOf\(r\)\)"/)
  assert.match(cards, /<dl v-if="open\.has\(keyOf\(r\)\)" class="sy-cc-detail">/)
})

// ---------------------------------------------------------------------------
// r20 长期保存: day select, saved-day view, 记录设置 drawer, paused banner
// ---------------------------------------------------------------------------

const DRAWER = src('components/connections/ConnHistoryDrawer.vue')

test('r20 day select: ?day= in the URL, on 已结束 / 请求日志 only, desktop toolbar and the phone bar', () => {
  assert.match(VIEW, /get: \(\) => \(isDate\(route\.query\.day\) \? route\.query\.day : LIVE_DAY\)/)
  assert.match(VIEW, /day: v === LIVE_DAY \? undefined : v/)
  assert.match(VIEW, /const dayView = computed\(\(\) => tab\.value !== 'live' && day\.value !== LIVE_DAY\)/)
  // twice: the desktop toolbar and the phone's bar (not hidden in the 筛选 drawer)
  assert.equal(tpl(VIEW).match(/aria-label="选择日期"/g)?.length, 2)
  assert.match(VIEW, /dayOptions\(history\.value, tab\.value === 'log' \? 'log' : 'closed'\)/)
  assert.match(VIEW, /const showDaySelect = computed\(\(\) => tab\.value !== 'live' && !!history\.value\?\.available/)
  // a day that is gone sends the page back to today
  assert.match(VIEW, /feedback\.message\.info\('那一天的记录已经删除'\)/)
  // the history is polled every 15 s (silent); the live today view links to today's saved rows
  assert.match(VIEW, /useVisiblePoll\(loadHistory, 15000\)/)
  assert.match(VIEW, /查看今天的全部记录/)
})

test('r20 saved day: static, server-side filters, 加载更多 / 继续查找, stale answers dropped, no 暂停 / 清空', () => {
  const load = VIEW.slice(VIEW.indexOf('async function loadDay'), VIEW.indexOf('const dayNote'))
  assert.match(load, /dayQuery\(filter\.value, day\.value, dayCursor\.value, kind, DAY_LIMIT\)/)
  assert.match(load, /connectionsApi\.closedDay\(query\)/)
  assert.match(load, /connectionsApi\.logDay\(query\)/)
  assert.match(load, /if \(gen !== dayGen\)\s*return/)
  assert.match(load, /appendDayRows<DayRow>\(dayRows\.value, p\.rows \?\? \[\]\)/)
  assert.match(load, /mergeDayFacets\(/)
  assert.match(load, /e\.code === 'busy' \? '正在读取别的记录，稍后再试'/)
  // typing in the search waits 300 ms; nothing else in the day view is on a timer
  assert.match(load, /setTimeout\(\(\) => void loadDay\(true\), 300\)/)
  assert.doesNotMatch(load, /useVisiblePoll/)
  const t = tpl(VIEW)
  assert.match(t, /dayPage\?\.stopped \? '继续查找' : '加载更多'/)
  assert.match(t, /<a-button v-if="!dayView" size="small" :aria-label="paused\[tab\] \? '继续刷新' : '暂停刷新'"/)
  assert.match(t, /<a-button v-if="!mobile && tab !== 'live' && !dayView" size="small" :loading="clearing"/)
  // phones: 清空 sits in the 日期 bar (no saved day either), not on a toolbar line of its own
  assert.match(t, /class="sy-cv-daybar"[\s\S]*?<a-button v-if="!dayView" :loading="clearing"[\s\S]*?<\/div>/)
  assert.match(t, /'这一天没有符合条件的记录' : '这一天没有保存的记录'/)
  assert.match(t, /<ClosedTable v-else-if="tab === 'closed'" :rows="dayClosedRows" :now="now" :live="false" :offset-min="dayOffset" \/>/)
  assert.match(t, /<RequestLogTable v-else :rows="dayLogRows" :now="now" :live="false" :offset-min="dayOffset" \/>/)
  assert.match(t, /<ConnCards v-if="mobile" :mode="tab" :rows="dayRows" :now="now" :live="false" :offset-min="dayOffset" \/>/)
  // filter choices of a saved day carry no counts
  assert.match(VIEW, /return dayFacetOptions\(dayFacetsNow\.value\?\.devices \?\? \[\], keep\)/)
})

test('r20 记录设置: button opens the drawer; switches, limits, usage, per day delete, privacy, 清空历史', () => {
  assert.match(tpl(VIEW), /<ConnHistoryDrawer\s+v-model:open="historyOpen"\s+:history="history"\s+:mobile="mobile"\s+:recording="recording"\s+@changed="onSettingsChanged"\s+@cleared="onHistoryCleared"\s+@deleted="onDayDeleted"\s+\/>/)
  assert.match(tpl(VIEW), /@click="historyOpen = true"[\s\S]*?记录设置/)
  for (const s of ['title="记录设置"', '后台记录', '长期保存到硬盘', '保留天数', '最多占用', '清空历史', '按天', '不会放进备份', '关掉后不再写入硬盘'])
    assert.ok(DRAWER.includes(s), s)
  assert.match(DRAWER, /connectionsApi\.saveSettings\(\{ history: v \}\)/)
  assert.match(DRAWER, /connectionsApi\.saveSettings\(\{ record: v \}\)/)
  assert.match(DRAWER, /connectionsApi\.saveSettings\(\{ historyDays: days\.value!, historyMaxMB: mb\.value! \}\)/)
  assert.match(DRAWER, /connectionsApi\.clearHistory\(d\.date\)/)
  assert.match(DRAWER, /connectionsApi\.clearHistory\(\)/)
  // both deletes confirm, red
  const clear = DRAWER.slice(DRAWER.indexOf('async function clearAll'), DRAWER.indexOf('const PRIVACY'))
  assert.match(clear, /feedback\.confirm\(\{\s*title: '清空全部连接记录？'/)
  assert.match(clear, /danger: true/)
  const del = DRAWER.slice(DRAWER.indexOf('async function deleteDay'), DRAWER.indexOf('async function clearAll'))
  assert.match(del, /feedback\.confirm\(/)
  assert.match(del, /danger: true/)
  assert.match(DRAWER, /:min="HISTORY_DAYS\.min"/)
  assert.match(DRAWER, /:max="HISTORY_MB\.max"/)
  assert.match(DRAWER, /:disabled="!dirty \|\| !!problems\.length"/)
  assert.match(DRAWER, /shrinkWarning\(/)
  // desktop right side, phone bottom sheet
  assert.match(DRAWER, /:placement="mobile \? 'bottom' : 'right'" :size="mobile \? '85%' : 420"/)
  // after 清空历史 the page drops its lists and goes back to today's live view
  const cleared = VIEW.slice(VIEW.indexOf('function onHistoryCleared'), VIEW.indexOf('/** a chosen day that is gone'))
  for (const s of ['closedGen++', 'closedRows.value = []', 'logGen++', 'logRows.value = []', 'day.value = LIVE_DAY'])
    assert.ok(cleared.includes(s), s)
})

test('r20 wording: nothing says the logs live only in memory; the paused banner uses historyState', () => {
  assert.doesNotMatch(VIEW, /只存在内存里|重启后清空/)
  assert.match(VIEW, /const REC_TIP = '[^']*在「记录设置」里设置。'/)
  assert.match(VIEW, /<a-alert v-if="history\?\.state === 'paused'"/)
  assert.match(VIEW, /const histState = computed\(\(\) => historyState\(history\.value\)\)/)
  // the skipped / not saved counters are shown
  assert.match(VIEW, /lossText\(history\.value\)/)
  assert.match(DRAWER, /lossText\(h\.value\)/)
})

test('r20 api client: the history GETs are silent; never an empty date', () => {
  const api = src('api/connections.ts')
  for (const m of ['history', 'closedDay', 'logDay'])
    assert.match(api, new RegExp(`${m}: [^\\n]*\\{ silent: true \\}`), m)
  assert.match(api, /clearHistory: \(date\?: string\) => http\.del<\{ files: number, bytes: number \}>\(`\/connections\/history\$\{qs\(\{ date \}\)\}`\)/)
  assert.match(api, /if \(v !== undefined && v !== ''\)/)
  assert.match(api, /saveSettings: \(s: Partial<ConnSettings>\)/)
})

test('r20 tables / cards: live false = no hold, no pages, the clock time', () => {
  for (const f of ['ClosedTable', 'RequestLogTable']) {
    const c = src(`components/connections/${f}.vue`)
    assert.match(c, /live\?: boolean, offsetMin\?: number \}>\(\), \{ live: true \}\)/, f)
    assert.match(c, /usePageHold\(\(\) => props\.rows, \(\) => props\.holdKey \?\? '', \(\) => props\.live\)/, f)
    assert.match(c, /props\.live \? \{ current: hold\.page\.value[^}]*\} : false as const/, f)
    assert.match(c, /live \? agoText\(record\.\w+, now\) : clockText\(record\.\w+, offsetMin\)/, f)
  }
  const cards = src('components/connections/ConnCards.vue')
  // a boolean prop left out is false in Vue: live must default to true
  assert.match(cards, /\}>\(\), \{ live: true \}\)/)
  assert.match(cards, /props\.live \? props\.rows\.slice\(0, shown\.value\) : props\.rows/)
  assert.match(cards, /props\.live \? agoText\(iso, props\.now\) : clockText\(iso, props\.offsetMin\)/)
  assert.match(src('composables/usePageHold.ts'), /page\.value > 1 && toValue\(enabled\)/)
})

test('r20 alerts: connlog_paused is labelled and links to the 连接 page', () => {
  const sub = src('utils/subscriptions.ts')
  assert.match(sub, /connlog_paused: '连接记录暂停保存'/)
  assert.match(src('views/UsageView.vue'), /target\.kind === 'connlog'[\s\S]*?alertLink\('connlog'\)/)
})

test('r20 review fixes on the page: day offset, row cap, deleted day, drawer follows the toolbar', () => {
  // N2: a saved day's times in the server's zone of that day
  assert.match(VIEW, /const dayOffset = computed\(\(\) => dayPage\.value\?\.utcOffsetMin\)/)
  for (const c of ['<ConnCards v-if="mobile" :mode="tab" :rows="dayRows"', '<ClosedTable v-else-if="tab === \'closed\'" :rows="dayClosedRows"', '<RequestLogTable v-else :rows="dayLogRows"'])
    assert.ok(VIEW.includes(`${c} :now="now" :live="false" :offset-min="dayOffset" />`), c)
  // N1: at most DAY_MAX_ROWS rows, then a note instead of 加载更多
  assert.match(VIEW, /const dayFull = computed\(\(\) => dayRows\.value\.length >= DAY_MAX_ROWS\)/)
  assert.match(VIEW, /dayLoading\.value \|\| !dayCursor\.value \|\| dayFull\.value/)
  assert.match(VIEW, /<p v-if="dayCursor && dayFull"[^>]*>\s*已经列出 \{\{ DAY_MAX_ROWS \}\} 条/)
  assert.match(VIEW, /<a-button v-else-if="dayCursor" :loading="dayLoading"/)
  // N9: deleting the shown day reads it again from the newest
  assert.match(VIEW, /function onDayDeleted\(date: string\) \{\s*if \(dayView\.value && date === day\.value\)\s*void loadDay\(true\)/)
  assert.match(VIEW, /@deleted="onDayDeleted"/)
  assert.match(DRAWER, /emit\('deleted', d\.date\)/)
  // N11: the drawer's 后台记录 follows the toolbar's
  assert.match(VIEW, /:recording="recording"/)
  assert.match(DRAWER, /watch\(\(\) => props\.recording, \(r\) => \{[\s\S]*?settings\.value = \{ \.\.\.s, record: r \}/)
  // N10: the file wording
  assert.doesNotMatch(DRAWER, /每天一个文件/)
  assert.match(DRAWER, /已结束和请求日志每天各一个文件（超过 \{\{ partMB\(h\) \}\} MB 接着写下一个）/)
})
