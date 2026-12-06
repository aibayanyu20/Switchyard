<script setup lang="ts">
import type { ConnDayFacets, ConnDayPage, ConnHistory, ConnList, ConnRow, ConnSettings, ConnSortKey, RequestLogRow } from '@/api/types'
import type { ListView } from '@/components/common/ListToolbar.vue'
import type { ConnFilter, SortOrder } from '@/utils/connections'
import { ApiOutlined, CaretRightOutlined, DeleteOutlined, DisconnectOutlined, HistoryOutlined, PauseOutlined, ProfileOutlined, SettingOutlined, WarningOutlined } from '@antdv-next/icons'
import { computed, onBeforeUnmount, reactive, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ApiError, connectionsApi } from '@/api'
import ListToolbar from '@/components/common/ListToolbar.vue'
import ClosedTable from '@/components/connections/ClosedTable.vue'
import ConnCards from '@/components/connections/ConnCards.vue'
import ConnHelp from '@/components/connections/ConnHelp.vue'
import ConnHistoryDrawer from '@/components/connections/ConnHistoryDrawer.vue'
import ConnSummary from '@/components/connections/ConnSummary.vue'
import ConnTable from '@/components/connections/ConnTable.vue'
import RequestLogTable from '@/components/connections/RequestLogTable.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import ListSkeleton from '@/components/ui/ListSkeleton.vue'
import LoadError from '@/components/ui/LoadError.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useNow } from '@/composables/useNow'
import { useVisiblePoll } from '@/composables/useVisiblePoll'
import { feedback } from '@/utils/feedback'
import {
  appendDayRows,
  bytesText,
  CLOSE_MANY_MAX,
  CLOSED_CAP,
  DAY_MAX_ROWS,
  dayFacetOptions,
  dayLabel,
  dayOptions,
  dayPageNote,
  dayQuery,
  deviceOptions,
  facetOptions,
  historyState,
  isDate,
  isNarrowed,
  LIVE_DAY,
  liveQuery,
  LOG_CAP,
  LOG_RESULTS,
  lossText,
  matchConn,
  mergeDayFacets,
  mergeNewestFirst,
  pruneClosed,
  routeOptions,
  SORT_OPTIONS,
  sortConns,
} from '@/utils/connections'

/**
 * v0.32 连接 (like Clash Verge's Connections + Logs pages): who is using the network, where to and
 * over which 线路. Three tabs — 正在连接 (live, every second), 已结束, 请求日志 — over the same
 * filters (device, 线路, search). Everything is polled over HTTP only while this browser tab is
 * visible and not paused: the backend's 1 s cadence is a lease that runs out about a minute after
 * the page stops asking (then sing-box is read every 10 s again).
 *
 * 正在连接 is filtered and sorted by the server over every live connection (the filter choices
 * and the tiles too), so nothing is missed when there are more than the rows sent; off that tab
 * only the tiles' numbers are asked for (limit 0). A response that left before 暂停 / 清空 is
 * dropped (generation counters), and 已结束 / 请求日志 pass the server's epoch back so a restart
 * starts them over.
 *
 * 长期保存 (r20): 已结束 / 请求日志 are also written to day files on the server. The 日期 select
 * (?day=) shows a saved day instead of today's live list: static (nothing is polled), filtered by
 * the server, newest first, 200 rows a page with 「加载更多」. 「记录设置」 holds the switches, the
 * limits, the usage and 清空历史; a banner says when saving is paused (disk low / write error).
 */
const route = useRoute()
const router = useRouter()
const mobile = useMediaQuery('(max-width: 767px)')
const now = useNow(1000)

type Tab = 'live' | 'closed' | 'log'
const tab = computed<Tab>({
  get: () => (route.query.tab === 'closed' || route.query.tab === 'log' ? route.query.tab : 'live'),
  set: (v) => { void router.replace({ query: { ...route.query, tab: v === 'live' ? undefined : v } }) },
})

/**
 * The 日期 of 已结束 / 请求日志: LIVE_DAY (today, live, polled) or a saved day YYYY-MM-DD (static).
 * In the URL as ?day= (live left out); 正在连接 ignores it.
 */
const day = computed<string>({
  get: () => (isDate(route.query.day) ? route.query.day : LIVE_DAY),
  set: (v) => { void router.replace({ query: { ...route.query, day: v === LIVE_DAY ? undefined : v } }) },
})
/** a saved day is shown (not today's live list) */
const dayView = computed(() => tab.value !== 'live' && day.value !== LIVE_DAY)

/** 暂停刷新, per tab: while paused nothing on that tab changes (and nothing is asked) */
const paused = reactive<Record<Tab, boolean>>({ live: false, closed: false, log: false })
/** the background-recording switch (every answer carries it) */
const recording = ref<boolean | null>(null)

// ---- 正在连接 (GET /api/connections every second: renews the 1 s lease) ----
const live = shallowRef<ConnList | null>(null)
const liveAt = ref(0)
/** the query the shown live rows answer ('' = only the tiles were asked for) */
const liveKey = ref('')
/** bumped by 暂停: an answer that left before is dropped */
let liveGen = 0
const LIVE_ROWS = 1000
async function loadLive() {
  const gen = liveGen
  const rows = tab.value === 'live'
  const query = rows ? { ...liveQuery(filter.value), sort: sortKey.value, order: sortOrder.value === 'ascend' ? 'asc' as const : 'desc' as const, limit: LIVE_ROWS } : { limit: 0 }
  const key = rows ? JSON.stringify(query) : ''
  const l = await connectionsApi.list(query)
  if (gen !== liveGen)
    return
  live.value = l
  liveKey.value = key
  liveAt.value = Date.now()
  recording.value = l.recording
  // a connection being closed leaves the dimmed state once it is gone (or after 10 s)
  if (closing.value.size) {
    const ids = new Set(l.connections.map(c => c.id))
    const t = Date.now()
    const left = new Map([...closing.value].filter(([id, at]) => ids.has(id) && t - at < 10_000))
    if (left.size !== closing.value.size)
      closing.value = left
  }
}
const livePoll = useVisiblePoll(loadLive, 1000, () => !paused.live)
/** no answer for a while: the numbers on screen are old */
const liveStale = computed(() => !paused.live && liveAt.value > 0 && now.value - liveAt.value > 5000)

// ---- 已结束 (incremental, ?since=) ----
const closedRows = shallowRef<ConnRow[]>([])
const closedLoaded = ref(false)
const closedTruncated = ref(false)
let closedSeq = 0
let closedEpoch = ''
/** bumped by 清空 and 暂停: an answer that left before is dropped */
let closedGen = 0
async function loadClosed() {
  const gen = closedGen
  const first = !closedLoaded.value
  const r = await connectionsApi.closed(first ? { limit: CLOSED_CAP } : { since: closedSeq, epoch: closedEpoch, limit: CLOSED_CAP })
  if (gen !== closedGen)
    return
  const reset = first || r.reset || (!!closedEpoch && r.epoch !== closedEpoch)
  closedRows.value = pruneClosed(mergeNewestFirst(closedRows.value, r.rows ?? [], reset, CLOSED_CAP), Date.now())
  closedSeq = r.lastSeq
  closedEpoch = r.epoch
  closedTruncated.value = r.truncated
  recording.value = r.recording
  closedLoaded.value = true
}
useVisiblePoll(loadClosed, 2000, () => tab.value === 'closed' && !paused.closed && day.value === LIVE_DAY)

// ---- 请求日志 (incremental, ?since=) ----
const logRows = shallowRef<RequestLogRow[]>([])
const logLoaded = ref(false)
const logReading = ref(true)
let logSeq = 0
let logEpoch = ''
let logGen = 0
async function loadLog() {
  const gen = logGen
  const first = !logLoaded.value
  const r = await connectionsApi.log(first ? { limit: LOG_CAP } : { since: logSeq, epoch: logEpoch, limit: LOG_CAP })
  if (gen !== logGen)
    return
  const reset = first || r.reset || (!!logEpoch && r.epoch !== logEpoch)
  logRows.value = mergeNewestFirst(logRows.value, r.rows ?? [], reset, LOG_CAP)
  logSeq = r.lastSeq
  logEpoch = r.epoch
  logReading.value = r.reading
  recording.value = r.recording
  logLoaded.value = true
}
useVisiblePoll(loadLog, 1500, () => tab.value === 'log' && !paused.log && day.value === LIVE_DAY)

// ---- filters (shared by the tabs; 协议 for the connections, 结果 for the log) ----
const device = ref('all')
const routeRef = ref('all')
const q = ref('')
const network = ref('all')
const result = ref('all')
/** labels of the picked device / 线路: they stay in the select when their last row is gone */
const picked = reactive({ device: '', route: '' })
const filter = computed<ConnFilter>(() => ({
  device: device.value,
  route: routeRef.value,
  q: q.value,
  ...(tab.value === 'log' ? { result: result.value } : { network: network.value }),
}))
const narrowed = computed(() => isNarrowed(filter.value))
function clearFilters() {
  device.value = 'all'
  routeRef.value = 'all'
  q.value = ''
  network.value = 'all'
  result.value = 'all'
}

/** the rows of the last answer that asked for rows (off the live tab only the tiles are asked for) */
const liveRows = computed(() => (live.value?.available && liveKey.value ? live.value.connections ?? [] : []))
/** the shown rows answer the filters on screen (else they are being asked for: ≤ 1 s) */
const liveCurrent = computed(() => liveKey.value !== '' && liveKey.value === JSON.stringify({ ...liveQuery(filter.value), sort: sortKey.value, order: sortOrder.value === 'ascend' ? 'asc' : 'desc', limit: LIVE_ROWS }))
const tabRows = computed<Array<ConnRow | RequestLogRow>>(() => (tab.value === 'live' ? liveRows.value : tab.value === 'closed' ? closedRows.value : logRows.value))

/** the phone's sort picker (the table headers sort on a desktop) */
const sortOptions = SORT_OPTIONS.map(o => ({ value: o.value, label: o.value === 'start' ? '最新的在前' : `按${o.label}排序` }))
const sortKey = ref<ConnSortKey>('downRate')
const sortOrder = ref<SortOrder>('descend')
function onSort(key: ConnSortKey | null, order: SortOrder | null) {
  sortKey.value = key ?? 'downRate'
  sortOrder.value = key && order ? order : 'descend'
}
// the server sent the rows filtered and sorted; filtering again here makes typing in the search
// box narrow the list at once (the server's answer follows within a second)
const liveShown = computed(() => sortConns(liveRows.value.filter(r => matchConn(r, filter.value)), sortKey.value, sortOrder.value))
/** how many live connections match the filters (also the ones past the rows sent) */
const liveMatched = computed(() => (liveCurrent.value && live.value ? live.value.matched : liveShown.value.length))
// another filter or sort on 正在连接: ask at once (debounced for typing)
let refreshTimer: ReturnType<typeof setTimeout> | undefined
watch(() => JSON.stringify([liveQuery(filter.value), sortKey.value, sortOrder.value]), () => {
  if (tab.value !== 'live')
    return
  clearTimeout(refreshTimer)
  refreshTimer = setTimeout(() => void livePoll.refresh(), 250)
})
watch(tab, (t) => {
  if (t === 'live')
    void livePoll.refresh()
})
onBeforeUnmount(() => clearTimeout(refreshTimer))
/** the 正在连接 tab waits for rows (after a tab switch only the tiles' numbers were asked for) */
const liveWaiting = computed(() => !live.value || (live.value.available && !liveKey.value))
/** the filters' key: tables go back to page 1 when it changes */
const holdKey = computed(() => JSON.stringify(filter.value))
const closedShown = computed(() => closedRows.value.filter(r => matchConn(r, filter.value)))
const logShown = computed(() => logRows.value.filter(r => matchConn(r, filter.value)))
const shown = computed<Array<ConnRow | RequestLogRow>>(() => (tab.value === 'live' ? liveShown.value : tab.value === 'closed' ? closedShown.value : logShown.value))

// 正在连接: the choices are the server's (over every live connection); the logs: from their rows;
// a saved day: the choices seen in the pages read so far (no counts)
const facets = computed(() => (tab.value === 'live' && live.value?.available ? live.value.facets : null))
type Opt = { value: string, label: string, count?: number }
function devOptions(keep?: { value: string, label: string }): Opt[] {
  if (dayView.value)
    return dayFacetOptions(dayFacetsNow.value?.devices ?? [], keep)
  return facets.value ? facetOptions(facets.value.devices, 'device', keep) : deviceOptions(tabRows.value, keep)
}
function rtOptions(keep?: { value: string, label: string }): Opt[] {
  if (dayView.value)
    return dayFacetOptions(dayFacetsNow.value?.routes ?? [], keep)
  return facets.value ? facetOptions(facets.value.routes, 'route', keep) : routeOptions(tabRows.value, keep)
}
const optLabel = (o: Opt) => (o.count === undefined ? o.label : `${o.label}（${o.count}）`)
const deviceOpts = computed(() => [
  { value: 'all', label: '所有设备' },
  ...devOptions({ value: device.value, label: picked.device }).map(o => ({ value: o.value, label: optLabel(o) })),
])
const routeOpts = computed(() => [
  { value: 'all', label: '所有线路' },
  ...rtOptions({ value: routeRef.value, label: picked.route }).map(o => ({ value: o.value, label: optLabel(o) })),
])
watch(device, (v) => { picked.device = devOptions().find(o => o.value === v)?.label ?? picked.device })
watch(routeRef, (v) => { picked.route = rtOptions().find(o => o.value === v)?.label ?? picked.route })

/** the toolbar's segmented filter: 协议 on the connection tabs, 结果 on the log (with counts) */
const segFilter = computed({
  get: () => (tab.value === 'log' ? result.value : network.value),
  set: (v: string) => {
    if (tab.value === 'log')
      result.value = v
    else network.value = v
  },
})
const segOptions = computed(() => {
  if (dayView.value) {
    // a saved day: the server filters, the counts are unknown
    return tab.value === 'log'
      ? [{ label: '全部', value: 'all' }, ...LOG_RESULTS.map(x => ({ label: x.label, value: x.value }))]
      : [{ label: '全部', value: 'all' }, { label: 'TCP', value: 'tcp' }, { label: 'UDP', value: 'udp' }]
  }
  const base = { ...filter.value, network: 'all', result: 'all' }
  const rows = tabRows.value.filter(r => matchConn(r, base))
  if (tab.value === 'log') {
    return [{ label: '全部', value: 'all' }, ...LOG_RESULTS.map(x => ({ label: x.label, value: x.value, count: rows.filter(r => (r as RequestLogRow).result === x.value).length }))]
  }
  if (facets.value) {
    return [
      { label: '全部', value: 'all' },
      { label: 'TCP', value: 'tcp', count: facets.value.networks.tcp },
      { label: 'UDP', value: 'udp', count: facets.value.networks.udp },
    ]
  }
  return [
    { label: '全部', value: 'all' },
    { label: 'TCP', value: 'tcp', count: rows.filter(r => r.network === 'tcp').length },
    { label: 'UDP', value: 'udp', count: rows.filter(r => r.network === 'udp').length },
  ]
})
// ListToolbar needs a view and a selection; this page has neither
const view = ref<ListView>('table')
const noSelection = ref<number[]>([])

const tabItems = computed(() => [
  { key: 'live', label: live.value?.available ? `正在连接 ${live.value.totals.count}` : '正在连接' },
  { key: 'closed', label: closedLoaded.value && closedRows.value.length ? `已结束 ${closedRows.value.length}` : '已结束' },
  { key: 'log', label: '请求日志' },
])
const TITLES: Record<Tab, string> = { live: '连接', closed: '已结束', log: '请求' }

// ---- sing-box state ----
const reason = computed(() => (live.value && !live.value.available ? live.value.reason || '读不到 sing-box 的连接列表' : ''))
const singboxDown = computed(() => reason.value.includes('没有运行'))
const reading = computed(() => reason.value.startsWith('正在读取'))

// ---- 断开 ----
/** id → when 断开 was clicked (the row is dimmed until it is gone) */
const closing = shallowRef(new Map<string, number>())
const closingIds = computed(() => new Set(closing.value.keys()))
async function closeOne(r: ConnRow) {
  closing.value = new Map(closing.value).set(r.id, Date.now())
  try {
    await connectionsApi.close(r.id)
    feedback.message.success('已断开')
  }
  catch (e) {
    const m = new Map(closing.value)
    m.delete(r.id)
    closing.value = m
    if (e instanceof ApiError && e.status === 404)
      feedback.message.info('这条连接已经结束')
    else feedback.message.error(e instanceof Error ? e.message : String(e))
  }
  void livePoll.refresh()
}
const closingMany = ref(false)
async function closeShown() {
  const ids = liveShown.value.map(r => r.id).slice(0, CLOSE_MANY_MAX)
  if (!ids.length)
    return
  const total = Math.max(liveMatched.value, liveShown.value.length)
  const more = total > ids.length ? `（一共 ${total} 条，一次最多 ${CLOSE_MANY_MAX} 条，先断开前 ${ids.length} 条）` : ''
  const ok = await feedback.confirm({
    title: `断开筛选出的 ${ids.length} 条连接？`,
    content: `正在进行的下载、视频、通话会中断，App 一般会自己重新连上。${more}`,
    okText: '断开',
    danger: true,
  })
  if (!ok)
    return
  closingMany.value = true
  const t = Date.now()
  closing.value = new Map([...closing.value, ...ids.map(id => [id, t] as [string, number])])
  try {
    const r = await connectionsApi.closeMany(ids)
    const extra = [r.missing.length ? `${r.missing.length} 条已经结束` : '', r.failed ? `${r.failed} 条没断开` : ''].filter(Boolean).join('，')
    feedback.message[r.failed ? 'warning' : 'success'](`已断开 ${r.closed} 条${extra ? `；${extra}` : ''}`)
  }
  catch (e) {
    closing.value = new Map([...closing.value].filter(([id]) => !ids.includes(id)))
    feedback.message.error(e instanceof Error ? e.message : String(e))
  }
  finally {
    closingMany.value = false
  }
  void livePoll.refresh()
}

// ---- 清空 ----
const clearing = ref(false)
async function clearTab() {
  clearing.value = true
  try {
    if (tab.value === 'closed') {
      await connectionsApi.clearClosed()
      closedGen++ // a poll on its way still has the old rows
      closedRows.value = []
    }
    else {
      await connectionsApi.clearLog()
      logGen++
      logRows.value = []
    }
    feedback.message.success('已清空')
  }
  catch {}
  finally {
    clearing.value = false
  }
}

// ---- 后台记录 ----
const savingRec = ref(false)
async function setRecording(v: boolean) {
  savingRec.value = true
  try {
    const r = await connectionsApi.saveSettings({ record: v })
    recording.value = r.record
    feedback.message.success(r.record ? '已打开后台记录' : '已关闭后台记录：只在这个页面打开时记录')
  }
  catch {}
  finally {
    savingRec.value = false
  }
}
const REC_TIP = '开着时，没打开这个页面也会记下「已结束」和「请求日志」。关掉后只在这个页面打开时记录。要不要保存到硬盘，在「记录设置」里设置。'

// ---- 长期保存: the saved days (GET /api/connections/history every 15 s) ----
const history = shallowRef<ConnHistory | null>(null)
async function loadHistory() {
  history.value = await connectionsApi.history()
}
useVisiblePoll(loadHistory, 15000)
const histState = computed(() => historyState(history.value))
const histLoss = computed(() => lossText(history.value))
const historyOpen = ref(false)
function onSettingsChanged(s?: ConnSettings) {
  if (s)
    recording.value = s.record
  void loadHistory()
}
/** a day deleted in 记录设置 is the one shown (today: its files start over): read it again from the newest */
function onDayDeleted(date: string) {
  if (dayView.value && date === day.value)
    void loadDay(true)
}
/** 清空历史 emptied the files and the page's lists: start over from today's live view */
function onHistoryCleared() {
  closedGen++
  closedRows.value = []
  logGen++
  logRows.value = []
  dayFacets.value = new Map()
  day.value = LIVE_DAY
}
/** a chosen day that is gone (deleted, aged out, over the limit): back to today */
watch(history, (h) => {
  if (!h || day.value === LIVE_DAY)
    return
  if (!h.available || !h.days.some(d => d.date === day.value)) {
    day.value = LIVE_DAY
    feedback.message.info('那一天的记录已经删除')
  }
})

/** the 日期 select: today live, today's saved rows, each earlier day with rows of this kind */
const dayOpts = computed(() => {
  const o = dayOptions(history.value, tab.value === 'log' ? 'log' : 'closed')
  if (day.value !== LIVE_DAY && !o.some(x => x.value === day.value))
    o.push({ value: day.value, label: dayLabel(day.value, history.value?.today ?? '') })
  return o
})
const showDaySelect = computed(() => tab.value !== 'live' && !!history.value?.available && (history.value.days.length > 0 || day.value !== LIVE_DAY))
/** bytes saved today of this tab's kind (the 「查看今天的全部记录」 link under the live list) */
const todaySaved = computed(() => {
  const h = history.value
  const d = h?.days.find(x => x.date === h.today)
  return d ? (tab.value === 'closed' ? d.closedBytes : d.requestsBytes) : 0
})
const dayCaption = computed(() => {
  const h = history.value
  const d = h?.days.find(x => x.date === day.value)
  const size = d ? (tab.value === 'closed' ? d.closedBytes : d.requestsBytes) : 0
  const name = dayLabel(day.value, h?.today ?? '')
  return `${name}的${tab.value === 'closed' ? '已结束连接' : '请求日志'}（${size ? `硬盘上 ${bytesText(size)}` : '保存在硬盘上'}），不会自动刷新`
})

// ---- a saved day: one page at a time (200 rows), newest first, filtered by the server ----
type DayRow = ConnRow | RequestLogRow
const DAY_LIMIT = 200
const dayRows = shallowRef<DayRow[]>([])
const dayCursor = ref('')
const dayLoaded = ref(false)
const dayLoading = ref(false)
const dayError = ref('')
const dayPage = shallowRef<Pick<ConnDayPage<DayRow>, 'stopped' | 'scannedBytes' | 'damaged' | 'gone' | 'nextCursor' | 'utcOffsetMin'> | null>(null)
/** the server's UTC offset of the shown day: its times in the zone that cut the day */
const dayOffset = computed(() => dayPage.value?.utcOffsetMin)
/** enough rows listed: 加载更多 stops (the filters narrow the day instead) */
const dayFull = computed(() => dayRows.value.length >= DAY_MAX_ROWS)
/** the filter choices seen so far, per (tab, day) */
const dayFacets = shallowRef(new Map<string, ConnDayFacets>())
const dayFacetsNow = computed(() => dayFacets.value.get(`${tab.value}|${day.value}`) ?? null)
/** bumped by every new query: an answer of an older one is dropped */
let dayGen = 0
async function loadDay(reset: boolean) {
  if (reset || !dayView.value) {
    dayGen++
    dayRows.value = []
    dayCursor.value = ''
    dayPage.value = null
    dayError.value = ''
    dayLoaded.value = false
    dayLoading.value = false
  }
  else if (dayLoading.value || !dayCursor.value || dayFull.value) {
    return
  }
  if (!dayView.value)
    return
  const gen = dayGen
  const kind = tab.value === 'log' ? 'log' : 'closed'
  const fkey = `${tab.value}|${day.value}`
  dayLoading.value = true
  dayError.value = ''
  try {
    const query = dayQuery(filter.value, day.value, dayCursor.value, kind, DAY_LIMIT)
    const p = kind === 'closed' ? await connectionsApi.closedDay(query) : await connectionsApi.logDay(query)
    if (gen !== dayGen)
      return
    dayRows.value = appendDayRows<DayRow>(dayRows.value, p.rows ?? [])
    dayCursor.value = p.nextCursor
    dayPage.value = p
    dayFacets.value = new Map(dayFacets.value).set(fkey, mergeDayFacets(dayFacets.value.get(fkey) ?? null, p.facets))
  }
  catch (e) {
    if (gen !== dayGen)
      return
    dayError.value = e instanceof ApiError && e.code === 'busy' ? '正在读取别的记录，稍后再试' : e instanceof Error ? e.message : String(e)
  }
  finally {
    if (gen === dayGen) {
      dayLoading.value = false
      dayLoaded.value = true
    }
  }
}
// another day, tab or filter: start over (the search is debounced while typing)
let dayTimer: ReturnType<typeof setTimeout> | undefined
watch(() => JSON.stringify([tab.value, day.value, device.value, routeRef.value, network.value, result.value]), () => {
  clearTimeout(dayTimer)
  void loadDay(true)
}, { immediate: true })
watch(q, () => {
  if (!dayView.value)
    return
  clearTimeout(dayTimer)
  dayTimer = setTimeout(() => void loadDay(true), 300)
})
onBeforeUnmount(() => clearTimeout(dayTimer))
const dayNote = computed(() => (dayPage.value ? dayPageNote(dayPage.value) : ''))
const dayClosedRows = computed(() => dayRows.value as ConnRow[])
const dayLogRows = computed(() => dayRows.value as RequestLogRow[])

function togglePause() {
  paused[tab.value] = !paused[tab.value]
  // an answer that left before 暂停 must not change the paused list
  if (tab.value === 'live')
    liveGen++
  else if (tab.value === 'closed')
    closedGen++
  else logGen++
}
</script>

<template>
  <div class="sy-stack">
    <PageHeader title="连接" sub="谁在用网、连到哪里、走哪条线路">
      <template #title-extra>
        <ConnHelp />
      </template>
      <template v-if="mobile" #primary>
        <ConnHelp />
      </template>
    </PageHeader>

    <a-alert v-if="history?.state === 'paused'" :type="histState.tone === 'bad' ? 'error' : 'warning'" show-icon role="status">
      <template #title>
        {{ histState.title }}
      </template>
      <template #description>
        {{ histState.detail }}
        <div v-if="mobile" class="sy-cv-alertbtn">
          <a-button size="small" @click="historyOpen = true">
            记录设置
          </a-button>
        </div>
      </template>
      <!-- phones: the button goes under the text (beside it, it squeezes the text into a narrow column) -->
      <template v-if="!mobile" #action>
        <a-button size="small" @click="historyOpen = true">
          记录设置
        </a-button>
      </template>
    </a-alert>

    <ConnSummary :list="live" :class="{ 'sy-stale': liveStale }" />

    <div class="sy-cv-body">
      <a-tabs v-model:active-key="tab" :items="tabItems" class="sy-cv-tabs" />

      <a-alert v-if="tab !== 'live' && !dayView && reason && !reading" type="warning" show-icon class="sy-cv-alert">
        <template #title>
          {{ reason }}：下面是之前记下的
        </template>
      </a-alert>

      <ListToolbar
        v-model:view="view"
        v-model:filter="segFilter"
        v-model:selected="noSelection"
        v-model:query="q"
        :title="TITLES[tab]"
        :count="tab === 'live' ? liveMatched : dayView ? dayRows.length : shown.length"
        :total="narrowed && !dayView ? (tab === 'live' ? live?.totals.count : tabRows.length) : undefined"
        :filter-options="segOptions"
        :visible-ids="[]"
        :selectable="false"
        hide-view-toggle
        search-placeholder="搜索网站、IP、设备"
        storage-key="connections"
      >
        <template #filters>
          <a-select v-model:value="device" :options="deviceOpts" size="small" class="sy-cv-select" aria-label="按设备筛选" :popup-match-select-width="false" />
          <a-select v-model:value="routeRef" :options="routeOpts" size="small" class="sy-cv-select" aria-label="按线路筛选" :popup-match-select-width="false" />
          <a-select v-if="mobile && tab === 'live'" v-model:value="sortKey" :options="sortOptions" size="small" class="sy-cv-select" aria-label="排序" @change="sortOrder = 'descend'" />
          <label v-if="mobile && tab !== 'live'" class="sy-cv-rec">
            <a-switch size="small" :checked="!!recording" :loading="savingRec" @change="(v: any) => setRecording(!!v)" />
            <span>后台记录</span>
            <InfoTip :text="REC_TIP" />
          </label>
        </template>
        <template #extra>
          <a-select
            v-if="!mobile && showDaySelect"
            v-model:value="day"
            :options="dayOpts"
            size="small"
            class="sy-cv-day"
            aria-label="选择日期"
            :popup-match-select-width="false"
          />
          <span v-if="paused[tab] && !dayView" class="sy-cv-paused text-caption">已暂停</span>
          <a-button v-if="!dayView" size="small" :aria-label="paused[tab] ? '继续刷新' : '暂停刷新'" :title="paused[tab] ? '继续刷新' : '暂停刷新：列表停在现在的样子'" @click="togglePause">
            <template #icon>
              <CaretRightOutlined v-if="paused[tab]" />
              <PauseOutlined v-else />
            </template>
            <template v-if="!mobile">
              {{ paused[tab] ? '继续' : '暂停' }}
            </template>
          </a-button>
          <a-button
            v-if="tab === 'live' && narrowed && liveShown.length"
            size="small"
            danger
            :loading="closingMany"
            @click="closeShown"
          >
            <template #icon>
              <DisconnectOutlined />
            </template>
            断开筛选出的全部
          </a-button>
          <a-button v-if="!mobile && tab !== 'live' && !dayView" size="small" :loading="clearing" :disabled="tab === 'closed' ? !closedRows.length : !logRows.length" :aria-label="tab === 'closed' ? '清空已结束' : '清空请求日志'" @click="clearTab">
            <template #icon>
              <DeleteOutlined />
            </template>
            <template v-if="!mobile">
              清空
            </template>
          </a-button>
          <label v-if="!mobile && tab !== 'live'" class="sy-cv-rec">
            <a-switch size="small" :checked="!!recording" :loading="savingRec" @change="(v: any) => setRecording(!!v)" />
            <span>后台记录</span>
            <InfoTip :text="REC_TIP" />
          </label>
          <a-button v-if="!mobile && tab !== 'live'" size="small" @click="historyOpen = true">
            <template #icon>
              <SettingOutlined />
            </template>
            记录设置
          </a-button>
        </template>
      </ListToolbar>

      <!-- phones: the 日期 and 记录设置 stay on the page (not in the 筛选 drawer) -->
      <div v-if="mobile && tab !== 'live'" class="sy-cv-daybar">
        <a-select
          v-if="showDaySelect"
          v-model:value="day"
          :options="dayOpts"
          class="sy-cv-daysel"
          aria-label="选择日期"
        />
        <a-button aria-label="记录设置" @click="historyOpen = true">
          <template #icon>
            <SettingOutlined />
          </template>
          <template v-if="!showDaySelect">
            记录设置
          </template>
        </a-button>
        <!-- phones: 清空 sits here too (in the toolbar it wrapped onto a line of its own) -->
        <a-button v-if="!dayView" :loading="clearing" :disabled="tab === 'closed' ? !closedRows.length : !logRows.length" :aria-label="tab === 'closed' ? '清空已结束' : '清空请求日志'" @click="clearTab">
          <template #icon>
            <DeleteOutlined />
          </template>
        </a-button>
      </div>

      <p v-if="tab !== 'live' && histLoss.length" class="sy-cv-note text-caption" role="status">
        {{ histLoss.join('；') }}
      </p>

      <!-- 正在连接 -->
      <template v-if="tab === 'live'">
        <ListSkeleton v-if="liveWaiting || reading" variant="row" :rows="4" />
        <EmptyState
          v-else-if="singboxDown"
          framed
          tone="warn"
          :icon="DisconnectOutlined"
          title="sing-box 没有运行"
          description="连接列表是从 sing-box 读的，到「系统设置」看看它为什么没启动"
        >
          <template #action>
            <RouterLink :to="{ name: 'system' }">
              <a-button type="primary">
                去系统设置
              </a-button>
            </RouterLink>
          </template>
        </EmptyState>
        <EmptyState
          v-else-if="reason"
          framed
          tone="warn"
          :icon="WarningOutlined"
          title="暂时读不到连接"
          :description="reason"
        >
          <template #action>
            <a-button @click="livePoll.refresh()">
              重试
            </a-button>
          </template>
        </EmptyState>
        <EmptyState
          v-else-if="!live?.totals.count"
          framed
          tone="neutral"
          :icon="ApiOutlined"
          title="现在没有连接"
          description="有设备通过这台机器上网时，连接会出现在这里，每秒刷新"
        />
        <a-empty v-else-if="!shown.length" description="没有符合条件的连接" class="py-10">
          <a-button type="link" @click="clearFilters">
            清除筛选
          </a-button>
        </a-empty>
        <template v-else>
          <ConnCards v-if="mobile" mode="live" :rows="liveShown" :now="now" :closing="closingIds" @close="closeOne" />
          <ConnTable v-else :rows="liveShown" :sort-key="sortKey" :sort-order="sortOrder" :closing="closingIds" :hold-key="holdKey" @sort="onSort" @close="closeOne" />
          <p v-if="liveMatched > liveRows.length" class="sy-cv-note text-caption">
            符合条件的连接有 {{ liveMatched }} 条，只列出了排在最前面的 {{ liveRows.length }} 条（换个排序或缩小筛选就能看到其余的）
          </p>
          <p v-else-if="live?.truncated" class="sy-cv-note text-caption">
            连接太多，只统计了最占带宽的 8192 条
          </p>
        </template>
      </template>

      <!-- a saved day of 已结束 / 请求日志 (static: nothing is polled) -->
      <template v-else-if="dayView">
        <p class="sy-cv-note sy-cv-daycap text-caption">
          <span>{{ dayCaption }}</span>
          <a-button type="link" size="small" class="sy-cv-linkbtn" @click="day = LIVE_DAY">
            回到今天（实时）
          </a-button>
        </p>
        <ListSkeleton v-if="!dayLoaded" variant="row" :rows="4" />
        <LoadError v-else-if="dayError && !dayRows.length && !dayCursor" :message="dayError" :loading="dayLoading" @retry="loadDay(true)" />
        <EmptyState
          v-else-if="!dayRows.length && !dayCursor"
          framed
          tone="neutral"
          :icon="HistoryOutlined"
          :title="narrowed ? '这一天没有符合条件的记录' : '这一天没有保存的记录'"
          :description="narrowed ? '换个筛选条件试试' : undefined"
        >
          <template v-if="narrowed" #action>
            <a-button @click="clearFilters">
              清除筛选
            </a-button>
          </template>
        </EmptyState>
        <template v-else>
          <template v-if="dayRows.length">
            <ConnCards v-if="mobile" :mode="tab" :rows="dayRows" :now="now" :live="false" :offset-min="dayOffset" />
            <ClosedTable v-else-if="tab === 'closed'" :rows="dayClosedRows" :now="now" :live="false" :offset-min="dayOffset" />
            <RequestLogTable v-else :rows="dayLogRows" :now="now" :live="false" :offset-min="dayOffset" />
          </template>
          <div class="sy-cv-more">
            <p v-if="dayNote" class="sy-cv-morenote text-caption" role="status">
              {{ dayNote }}
            </p>
            <p v-if="dayError" class="sy-cv-moreerr text-caption" role="alert">
              {{ dayError }}
            </p>
            <p v-if="dayCursor && dayFull" class="sy-cv-morenote text-caption" role="status">
              已经列出 {{ DAY_MAX_ROWS }} 条，再多页面会变慢。用上面的设备、线路或搜索缩小范围，就能看到更早的记录。
            </p>
            <a-button v-else-if="dayCursor" :loading="dayLoading" :block="mobile" @click="loadDay(false)">
              {{ dayError ? '重试' : dayPage?.stopped ? '继续查找' : '加载更多' }}
            </a-button>
          </div>
        </template>
      </template>

      <!-- 已结束 / 请求日志 -->
      <template v-else>
        <ListSkeleton v-if="tab === 'closed' ? !closedLoaded : !logLoaded" variant="row" :rows="4" />
        <template v-else-if="!(tab === 'closed' ? closedRows.length : logRows.length)">
          <EmptyState
            v-if="recording === false"
            framed
            tone="neutral"
            :icon="HistoryOutlined"
            title="后台记录已关闭"
            :description="tab === 'closed' ? '现在只记录这个页面打开期间结束的连接。打开后台记录，没打开这个页面时也会记下。' : '现在只记录这个页面打开期间的请求。打开后台记录，没打开这个页面时也会记下。'"
          >
            <template #action>
              <a-button type="primary" :loading="savingRec" @click="setRecording(true)">
                打开后台记录
              </a-button>
            </template>
          </EmptyState>
          <EmptyState
            v-else
            framed
            tone="neutral"
            :icon="tab === 'closed' ? HistoryOutlined : ProfileOutlined"
            :title="tab === 'closed' ? '还没有结束的连接' : '还没有请求'"
            :description="tab === 'closed' ? '连接断开后会出现在这里，保留最近 1 小时、最多 2000 条' : (logReading ? '设备每访问一个网站，这里就多一行，保留最近 5000 条' : '正在连接 sing-box 的日志…')"
          />
        </template>
        <a-empty v-else-if="!shown.length" :description="tab === 'closed' ? '没有符合条件的连接' : '没有符合条件的请求'" class="py-10">
          <a-button type="link" @click="clearFilters">
            清除筛选
          </a-button>
        </a-empty>
        <template v-else>
          <p v-if="recording === false" class="sy-cv-note text-caption">
            后台记录已关闭：只记录这个页面打开期间的{{ tab === 'closed' ? '连接' : '请求' }}
          </p>
          <p v-else-if="tab === 'log' && !logReading" class="sy-cv-note text-caption">
            正在重新连接 sing-box 的日志，新的请求稍后出现
          </p>
          <ConnCards v-if="mobile" :mode="tab" :rows="shown" :now="now" />
          <ClosedTable v-else-if="tab === 'closed'" :rows="closedShown" :now="now" :hold-key="holdKey" />
          <RequestLogTable v-else :rows="logShown" :now="now" :hold-key="holdKey" />
        </template>
        <p v-if="todaySaved > 0 && history" class="sy-cv-note sy-cv-daycap text-caption">
          <span>这里只显示最近的{{ tab === 'closed' ? '连接' : '请求' }}，今天更早的已经保存到硬盘：</span>
          <a-button type="link" size="small" class="sy-cv-linkbtn" @click="day = history.today">
            查看今天的全部记录
          </a-button>
        </p>
      </template>
    </div>

    <ConnHistoryDrawer
      v-model:open="historyOpen"
      :history="history"
      :mobile="mobile"
      :recording="recording"
      @changed="onSettingsChanged"
      @cleared="onHistoryCleared"
      @deleted="onDayDeleted"
    />
  </div>
</template>

<style scoped>
/* tabs → toolbar → list: one group (8 / 12 apart); the page groups are 16 apart (sy-stack) */
.sy-cv-body {
  display: flex;
  flex-direction: column;
  min-width: 0;
}
.sy-cv-tabs :deep(.ant-tabs-nav) { margin-bottom: 12px; }
.sy-cv-alert { margin-bottom: 12px; }
.sy-cv-alertbtn { margin-top: 8px; }
.sy-cv-select {
  width: 160px;
  max-width: 100%;
}
@media (max-width: 767px) {
  .sy-cv-select { width: 100%; }
}
.sy-cv-rec {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  line-height: 20px;
  color: var(--sy-muted);
  cursor: pointer;
}
.sy-cv-paused { color: var(--sy-muted); }
.sy-cv-note {
  margin: 0 0 8px;
  color: var(--sy-muted);
}
.sy-cv-note:last-child { margin: 8px 0 0; }
.sy-cv-day {
  width: 220px;
  max-width: 100%;
}
.sy-cv-daybar {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 12px;
}
/* :deep — antdv's Select root does not carry this component's scope attribute */
.sy-cv-daybar > :deep(.sy-cv-daysel) {
  flex: 1 1 auto;
  min-width: 0;
}
/* no 日期 picker yet: the buttons sit on the right */
.sy-cv-daybar > :first-child:not(.sy-cv-daysel) { margin-inline-start: auto; }
.sy-cv-daycap {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0 4px;
}
.sy-cv-linkbtn {
  height: 18px;
  padding: 0;
  font-size: 12px;
}
.sy-cv-more {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 8px;
  margin-top: 12px;
}
.sy-cv-morenote,
.sy-cv-moreerr {
  margin: 0;
  color: var(--sy-muted);
}
.sy-cv-moreerr { color: var(--sy-bad); }
</style>
