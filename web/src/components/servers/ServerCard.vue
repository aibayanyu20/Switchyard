<script setup lang="ts">
import type { JobKind, Relay, ServerLiveStatus, ServerPing, ServerReportState, UsageServerRow } from '@/api/types'
import type { AlertActionKind } from '@/utils/serverAlerts'
import { CalendarOutlined, CloseCircleFilled, EllipsisOutlined, ExclamationCircleFilled, StarFilled, StarOutlined, WalletOutlined } from '@antdv-next/icons'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import PingStrip from '@/components/servers/PingStrip.vue'
import ServerAlerts from '@/components/servers/ServerAlerts.vue'
import ServerJobLine from '@/components/servers/ServerJobLine.vue'
import ServerStatusBlock from '@/components/servers/ServerStatusBlock.vue'
import LatencyBadge from '@/components/ui/LatencyBadge.vue'
import { useNow } from '@/composables/useNow'
import { useNodesStore } from '@/stores/nodes'
import { relativeTime } from '@/utils/cards'
import { formatTime } from '@/utils/format'
import { expiryBox, REMAINING_WHY, shortBytes, shortRate, uptimeText } from '@/utils/probeDashboard'
import { relayCardState } from '@/utils/relay'
import { serverDeployLabel } from '@/utils/serverDetail'
import { daysLeft } from '@/utils/serverInfo'
import { formatMoney, formatMoneyShort, formatPriceChip, parsePrice, remainingValue } from '@/utils/serverPrice'
import { cardAlerts } from '@/utils/serverAlerts'
import { canCheckServerSSH, liveUptime, osKind, osLabel, probeBadge, probeState, statusSourceHint } from '@/utils/serverStatus'
import { hasRelayRole, isExitServer, serverDisplayAddress, serverRoleChip, viaRelaysLabel } from '@/utils/servers'

/**
 * One of 我的服务器 (v0.31 probe card): status dot, name, the message icon, 收藏, the address line
 * (v0.33 with where the numbers come from: 「服务器上报 · 3 秒前」), one line of chips
 * (在线 N 天, deploy state, role, price…; the ones that do not fit go behind 「+N」), the CPU / 内存
 * / 硬盘 / 本期流量 meters, 实时 / 开机以来 / 到期 boxes, the 「从家里到这台服务器」 strip, one line
 * of per-protocol delay, one status line (the job's current step) and the actions.
 *
 * Fixed layout: every card has the same sections with the same heights in every state (no live
 * data = 「—」 on empty tracks, no ping = grey stubs), every text is one line (ellipsis, the full
 * text in the title). Errors, warnings and hints (部署失败, 离线, 未部署, 采集失败…) are not lines
 * in the card: they are listed behind the flashing icon next to the name (ServerAlerts, cardAlerts).
 *
 * The card is six sections on the page grid's rows (subgrid), so the meters, boxes, strip and
 * footer of the cards in one row line up.
 *
 * One spacing rule (no section borrows height from a taller neighbour or state): every section
 * has a fixed height sized to its own content (listed in the style block), the lines of one block are 4px
 * apart, the sections 12px, the card padding is 12px on all four sides and the panels (boxes,
 * ping) are padded 4px 8px around 18px lines.
 */
const props = defineProps<{
  server: Relay
  testing: boolean
  sshChecking: boolean
  now: number
  /** v0.10 用量: this server's row of GET /api/usage/servers (absent = not loaded) */
  usage?: UsageServerRow
  /** 实时状态: this server's entry of GET /api/servers/status (absent = no live data can exist) */
  live?: ServerLiveStatus
  /** Date.now() when `live` arrived (the uptime ticks on from there) */
  liveAt?: number
  /** v0.31 家到服务器的延迟 (absent = disabled server or an older backend: no strip) */
  ping?: ServerPing
  /** v0.31 收藏 (this browser) */
  favorite?: boolean
  /** v0.33: a 「立即测」 request for this server is out */
  pinging?: boolean
  /** v0.33 kind via: the 主中转's 状态上报 (the strip's help says who dials this server) */
  viaReport?: ServerReportState
}>()
const selected = defineModel<boolean>('selected', { default: false })
const emit = defineEmits<{
  test: []
  sshCheck: []
  deploy: []
  protocols: []
  detail: []
  /** v0.11: open the 购买与到期 tab */
  info: []
  share: []
  nodes: []
  edit: []
  uninstall: []
  remove: []
  adopt: []
  /** v0.31 「查看进度」: the progress dialog on this job (the card shows the current step only) */
  job: [jobId: string, kind: JobKind]
  /** v0.31 toggle 收藏 */
  favorite: []
  /** v0.33 「立即测」: one extra latency round now */
  ping: []
}>()

const nodesStore = useNodesStore()
const state = computed(() => relayCardState(props.server))
const exit = computed(() => isExitServer(props.server))
const relayRole = computed(() => hasRelayRole(props.server))
const deployed = computed(() => !!props.server.deployedAt)
const checked = computed(() => (deployed.value ? relativeTime(props.server.lastCheckAt, props.now) : ''))
const busy = computed(() => !!props.server.activeJobId)
const pending = computed(() => !!props.server.pendingDeploy && deployed.value)

/** 实时状态 + the status dot (hidden for disabled servers) */
// the answer's age decides whether it is still trusted (polls failing = no fresh answer)
const clock = useNow(2000)
const probe = computed(() => probeState(props.live, props.server, props.liveAt ? Math.max(0, clock.value - props.liveAt) : 0))
const badge = computed(() => probeBadge(probe.value))
const online = computed(() => probe.value.kind === 'data' && probe.value.online)
const DOT = {
  online: { cls: 'sy-pc-dot-ok', text: '在线' },
  connecting: { cls: 'sy-pc-dot-wait', text: '连接中' },
  offline: { cls: 'sy-pc-dot-bad', text: '离线' },
  none: { cls: 'sy-pc-dot-none', text: '没有实时数据' },
} as const
const dot = computed(() => DOT[badge.value ?? 'none'])
/** v0.33 where the numbers come from (「服务器上报 · 3 秒前」), on the address line */
const source = computed(() => statusSourceHint(props.live, clock.value))
const sourceTitle = computed(() => {
  const h = source.value
  if (!h)
    return ''
  // a narrow card hides 「检测于」 next to it: keep it in the tooltip
  return checked.value ? `${h.title}\n检测于 ${checked.value}` : h.title
})
const stateChip = computed(() => {
  switch (badge.value) {
    case 'online':
      return { cls: 'sy-chip-ok', text: props.live ? uptimeText(liveUptime(props.live, props.liveAt ?? 0, Math.max(clock.value, props.liveAt ?? 0))) : '在线' }
    case 'connecting':
      return { cls: 'sy-chip-signal', text: '连接中' }
    case 'offline':
      return { cls: 'sy-chip-bad', text: '离线' }
  }
  return null
})
const deployChip = computed(() => {
  const s = state.value
  if (s.status === 'ok')
    return null
  return { text: s.pill, cls: s.status === 'warn' ? 'sy-chip-warn' : s.status === 'bad' ? 'sy-chip-bad' : '' }
})

// the saved values come with a deploy; a server never deployed has only the live ones
const os = computed(() => props.server.os || props.live?.os || '')
// a neutral letter (not a coloured badge that reads like an error); the name is in the tooltip
const OS_MARK: Record<string, string> = { ubuntu: 'U', debian: 'D', centos: 'C', alpine: 'A', other: 'L' }
const mark = computed(() => OS_MARK[osKind(os.value)]!)
const osTitle = computed(() => osLabel(os.value, props.server.arch || props.live?.arch || ''))

// ---- price, 到期, 剩余价值 (from 购买与到期) ----
const price = computed(() => parsePrice(props.server.info?.price))
const priceText = computed(() => (price.value ? formatPriceChip(price.value) : (props.server.info?.price ?? '').trim()))
const left = computed(() => daysLeft(props.server.info?.expiresAt))
const box = computed(() => expiryBox(left.value, !!props.server.info?.autoRenew))
/** within the 「即将到期」 chip's 30 days but not yet amber (7 days): an amber calendar icon */
const soon = computed(() => box.value.tone === 'plain' && left.value !== null && left.value <= 30)
const remaining = computed(() => remainingValue(props.server.info))
const remainingText = computed(() => {
  const r = remaining.value
  if (!r)
    return { text: '—', title: REMAINING_WHY.noPrice }
  if ('skip' in r)
    return { text: '—', title: REMAINING_WHY[r.skip] }
  return { text: formatMoneyShort(r.currency, r.amount), title: `剩余价值 ${formatMoney(r.currency, r.amount)}：按剩余 ${r.days} 天估算` }
})
const infoTitle = computed(() => {
  const i = props.server.info
  const parts = ['购买与到期', box.value.long]
  if (i?.provider)
    parts.push(i.provider)
  if (i?.expiresAt)
    parts.push(`到期 ${i.expiresAt}`)
  if (i?.autoRenew)
    parts.push('自动续费')
  return parts.join(' · ')
})

// ---- 实时 / 开机以来 boxes ----
const rate = computed(() => (online.value && props.live
  ? { up: shortRate(props.live.txRate), down: shortRate(props.live.rxRate) }
  : { up: '—', down: '—' }))
const total = computed(() => (probe.value.kind === 'data' && props.live
  ? { up: shortBytes(props.live.txTotal), down: shortBytes(props.live.rxTotal) }
  : { up: '—', down: '—' }))
const TOTAL_TIP = '开机以来所有网卡的上传 / 下载总量，服务器重启后从 0 开始；和「本期流量」不是一回事'

const deployLabel = computed(() => serverDeployLabel(props.server))

// ---- messages: behind the icon next to the name, not lines in the card ----
const alerts = computed(() => cardAlerts({ server: props.server, probe: probe.value, live: props.live, usage: exit.value ? props.usage : undefined, ping: props.ping, daysLeft: left.value }))
function onAlert(kind: AlertActionKind) {
  switch (kind) {
    case 'deploy':
      return emit('deploy')
    case 'edit':
      return emit('edit')
    case 'info':
      return emit('info')
    case 'test':
      return emit('test')
  }
}

/** no ping (disabled server, older backend): the same panel with grey stubs */
const pingShown = computed<ServerPing>(() => props.ping ?? { kind: 'none', every: 1800, window: 86400, ms: null, loss: null, rounds: [], error: props.server.enabled ? '' : '服务器已停用，不测延迟' })
const pingIdle = computed(() => (!props.server.enabled ? '已停用，不测' : props.ping?.viaRelayId ? '没法经中转测' : '没法从家里测'))

/**
 * the status line when no job runs: short and neutral, never what the chips and the icon already
 * say (未部署 / 部署失败): a server never deployed shows when it was added
 */
const idleLine = computed(() => {
  const s = props.server
  if (!s.enabled)
    return '服务器已停用'
  if (!deployed.value) {
    const added = relativeTime(s.createdAt, props.now)
    return added ? `添加于 ${added}` : ''
  }
  const when = relativeTime(s.deployedAt, props.now)
  return [s.singBoxVersion ? `sing-box ${s.singBoxVersion}` : '', when ? `部署于 ${when}` : ''].filter(Boolean).join(' · ')
})
/** the latency line shows LAT_SHOWN protocols, the rest as 「+N」 (all of them in the title) */
const LAT_SHOWN = 2
const latShown = computed(() => protocols.value.slice(0, LAT_SHOWN))
const latMore = computed(() => Math.max(0, protocols.value.length - LAT_SHOWN))
const latTitle = computed(() => protocols.value.map(p => `${p.label} ${p.ms === null || p.ms === undefined ? '未测速' : p.ms < 0 ? '超时' : `${p.ms} ms`}`).join(' · '))
/**
 * r14 the least a protocol name gives way to: about its own width (CJK 1em, others 0.55em a
 * character), at most 4.5em — 「SS」 / 「TUIC」 stay whole, 「Hysteria2」 keeps 「Hyster…」. A
 * narrow card shows one protocol, not two squeezed ones (.sy-pc-extra's container query).
 */
function latMin(label: string): string {
  let em = 0
  for (const ch of label)
    em += ch.codePointAt(0)! >= 0x2E80 ? 1 : 0.55
  return `${Math.min(4.5, em).toFixed(2)}em`
}

// ---- chips: one line, in priority order; the ones that wrap are hidden behind 「+N」 ----
interface Chip {
  key: string
  text: string
  cls: string
  /** a button: 购买与到期 / 立即部署 */
  act?: 'info' | 'deploy'
  title?: string
}
const chipList = computed<Chip[]>(() => {
  const s = props.server
  const out: Chip[] = []
  if (stateChip.value)
    out.push({ key: 'state', ...stateChip.value })
  if (deployChip.value)
    out.push({ key: 'deploy', ...deployChip.value })
  if (pending.value)
    out.push({ key: 'pending', text: '有改动未部署', cls: 'sy-chip-warn', act: 'deploy', title: '有改动还没部署：点这里立即部署' })
  out.push({ key: 'role', text: serverRoleChip(s), cls: 'sy-chip-accent' })
  if (priceText.value)
    out.push({ key: 'price', text: priceText.value, cls: 'sy-pc-price', act: 'info', title: s.info?.price })
  const via = viaRelaysLabel(s)
  if (via)
    out.push({ key: 'via', text: via, cls: 'sy-chip-signal' })
  if (s.upgradeAvailable)
    out.push({ key: 'upgrade', text: '有新版本', cls: 'sy-chip-signal' })
  if (relayRole.value && s.nodeCount)
    out.push({ key: 'nodes', text: `${s.nodeCount} 个节点经由`, cls: '' })
  if (probe.value.kind !== 'data' && (s.os || s.arch))
    out.push({ key: 'os', text: [s.os, s.arch].filter(Boolean).join(' · '), cls: '' })
  return out
})
const chipRow = ref<HTMLElement | null>(null)
/** keys of the chips that do not fit the line (they wrap to the hidden second line) */
const hiddenKeys = ref<string[]>([])
/** 「+N」 sits right after the last chip that fits */
const moreLeft = ref(0)
/** room kept for 「+N」 while a chip is hidden (= .sy-pc-chips-more padding-right) */
const MORE_ROOM = 40
const hiddenText = computed(() => chipList.value.filter(c => hiddenKeys.value.includes(c.key)).map(c => c.text))
/**
 * Decided from the chip widths, not from where they wrapped: the 「+N」 room (padding) is applied
 * while something is hidden, so reading the wrap back would keep a chip hidden after the card
 * got wider. All of them fit the full line: none hidden; otherwise fill (line − 「+N」 room) in order.
 */
function measureChips() {
  const el = chipRow.value
  if (!el)
    return
  const items = Array.from(el.querySelectorAll<HTMLElement>('[data-chip]'))
  const cs = getComputedStyle(el)
  const gap = Number.parseFloat(cs.columnGap) || 6
  const line = el.clientWidth - (Number.parseFloat(cs.paddingLeft) || 0)
  const widths = items.map(x => x.getBoundingClientRect().width)
  const all = widths.reduce((n, w, i) => n + w + (i ? gap : 0), 0)
  let fit = items.length
  let used = all
  if (all > line + 0.5) {
    const room = line - MORE_ROOM
    fit = 0
    used = 0
    for (const w of widths) {
      const next = used + (fit ? gap : 0) + w
      if (next > room + 0.5)
        break
      used = next
      fit++
    }
  }
  const keys = items.slice(fit).map(x => x.dataset.chip ?? '')
  if (keys.join('|') !== hiddenKeys.value.join('|'))
    hiddenKeys.value = keys
  moreLeft.value = (Number.parseFloat(cs.paddingLeft) || 0) + used + (fit ? gap : 0)
}
let chipObserver: ResizeObserver | undefined
onMounted(() => {
  measureChips()
  if (typeof ResizeObserver !== 'undefined' && chipRow.value) {
    // the card width changed (the 「+N」 room changes it too: same answer, it does not depend on it)
    chipObserver = new ResizeObserver(() => measureChips())
    chipObserver.observe(chipRow.value)
  }
  // the chip widths change once the web font is in
  void document.fonts?.ready.then(() => measureChips())
})
onBeforeUnmount(() => chipObserver?.disconnect())
watch(() => chipList.value.map(c => c.text).join('|'), () => void nextTick(measureChips))
function chipAct(c: Chip) {
  if (c.act === 'info')
    emit('info')
  else if (c.act === 'deploy')
    emit('deploy')
}

const protocols = computed(() => (props.server.inbounds ?? []).map((ib) => {
  const n = ib.nodeId ? nodesStore.nodes.find(x => x.id === ib.nodeId) : undefined
  return { key: ib.key, label: ib.label, ms: deployed.value && ib.nodeId ? (n?.latencyMs ?? ib.lastDelayMs) : null }
}))

const menuItems = computed(() => [
  { key: 'detail', label: '详情' },
  { key: 'sshCheck', label: props.sshChecking ? 'SSH 检测中…' : 'SSH 检测', disabled: props.sshChecking || !canCheckServerSSH(props.server) },
  { key: 'adopt', label: '接管旧安装', disabled: busy.value },
  { key: 'edit', label: '编辑登录信息', disabled: busy.value },
  ...(relayRole.value ? [{ key: 'nodes', label: '选择经由它的节点' }] : []),
  { key: 'uninstall', label: '卸载服务', disabled: busy.value || !deployed.value },
  { type: 'divider' as const },
  { key: 'remove', label: '删除', danger: true, disabled: busy.value },
])
function onMenu({ key }: { key: string | number }) {
  switch (key) {
    case 'detail':
      return emit('detail')
    case 'sshCheck':
      return emit('sshCheck')
    case 'edit':
      return emit('edit')
    case 'nodes':
      return emit('nodes')
    case 'uninstall':
      return emit('uninstall')
    case 'remove':
      return emit('remove')
    case 'adopt':
      return emit('adopt')
  }
}
</script>

<template>
  <article class="sy-pc" :class="{ 'sy-pc-selected': selected, 'sy-pc-muted': !server.enabled }">
    <!-- 1. head, address, chips (fixed height: one line each) -->
    <div class="sy-pc-top">
      <header class="sy-pc-head">
        <a-checkbox :checked="selected" :aria-label="`选择 ${server.name}`" @change="(e: any) => (selected = !!e.target.checked)" />
        <span class="sy-pc-dot" :class="dot.cls" :title="dot.text"><span class="sr-only">{{ dot.text }}</span></span>
        <button type="button" class="sy-pc-name" :title="server.name" @click="emit('detail')">
          {{ server.name }}
        </button>
        <ServerAlerts :server-id="server.id" :alerts="alerts" inline :busy="busy" :testing="testing" @action="onAlert" />
        <span class="flex-1" />
        <a-tooltip :title="favorite ? '取消收藏' : '收藏（只存在这个浏览器里）'">
          <a-button type="text" size="small" class="sy-pc-star" :class="{ 'sy-pc-star-on': favorite }" :aria-pressed="!!favorite" :aria-label="`收藏 ${server.name}`" @click="emit('favorite')">
            <template #icon>
              <StarFilled v-if="favorite" />
              <StarOutlined v-else />
            </template>
          </a-button>
        </a-tooltip>
        <a-tooltip v-if="os" :title="osTitle">
          <span class="sy-pc-os" role="img" tabindex="0" :aria-label="osTitle">{{ mark }}</span>
        </a-tooltip>
      </header>

      <!-- address · 状态来源 (v0.33) · 检测于: one line; a narrow card drops 检测于, then 「服务器」 / 「（打开页面时）」 -->
      <div class="sy-pc-meta text-caption" :class="{ 'sy-pc-meta-src': source }">
        <span class="mono truncate" :title="serverDisplayAddress(server)">{{ serverDisplayAddress(server) }}</span>
        <span v-if="source" class="sy-pc-src flex-none sy-num" :title="sourceTitle">
          <span class="sr-only">状态来源：{{ source.text }}</span><span class="sy-pc-src-long" aria-hidden="true">{{ source.text }}</span><span class="sy-pc-src-short" aria-hidden="true">{{ source.short }}</span>
        </span>
        <span v-if="checked" class="sy-pc-checked flex-none" :title="server.lastCheckAt ? formatTime(server.lastCheckAt) : undefined">检测于 {{ checked }}</span>
      </div>

      <div ref="chipRow" class="sy-pc-chips" :class="{ 'sy-pc-chips-more': hiddenKeys.length }">
        <template v-for="c in chipList" :key="c.key">
          <button
            v-if="c.act"
            type="button"
            class="sy-chip sy-pc-chipbtn sy-num"
            :class="c.cls"
            :data-chip="c.key"
            :title="c.title ?? c.text"
            :disabled="c.act === 'deploy' && busy"
            :tabindex="hiddenKeys.includes(c.key) ? -1 : undefined"
            @click="chipAct(c)"
          >
            {{ c.text }}
          </button>
          <span v-else class="sy-chip sy-num" :class="c.cls" :data-chip="c.key" :title="c.title ?? c.text">{{ c.text }}</span>
        </template>
        <a-tooltip v-if="hiddenKeys.length">
          <template #title>
            <div v-for="t in hiddenText" :key="t">
              {{ t }}
            </div>
          </template>
          <span class="sy-chip sy-pc-more" :style="{ left: `${moreLeft}px` }" tabindex="0" :aria-label="`另外 ${hiddenKeys.length} 个：${hiddenText.join('、')}`">+{{ hiddenKeys.length }}</span>
        </a-tooltip>
      </div>
    </div>

    <!-- 2. meters (「—」 without live data) -->
    <ServerStatusBlock :state="probe" :status="live" :usage="exit ? usage : undefined" />

    <!-- 3. 实时 / 开机以来 / 到期 (always three boxes) -->
    <div class="sy-pc-boxes">
      <div class="sy-pc-boxgrid">
        <div class="sy-pc-box sy-num" title="现在每秒的上传 / 下载速度">
          <span class="sy-pc-boxlabel">实时<span class="sr-only">速度</span></span>
          <span class="sy-pc-boxline"><span class="sy-pc-up" aria-hidden="true">↑</span><span class="sr-only">上传</span> {{ rate.up }}</span>
          <span class="sy-pc-boxline"><span class="sy-pc-down" aria-hidden="true">↓</span><span class="sr-only">下载</span> {{ rate.down }}</span>
        </div>
        <div class="sy-pc-box sy-num" :title="TOTAL_TIP">
          <span class="sy-pc-boxlabel">开机以来</span>
          <span class="sy-pc-boxline"><span class="sy-pc-up" aria-hidden="true">↑</span><span class="sr-only">上传</span> {{ total.up }}</span>
          <span class="sy-pc-boxline"><span class="sy-pc-down" aria-hidden="true">↓</span><span class="sr-only">下载</span> {{ total.down }}</span>
        </div>
        <button type="button" class="sy-pc-box sy-pc-boxbtn sy-num" :title="infoTitle" @click="emit('info')">
          <span class="sy-pc-boxlabel" aria-hidden="true">到期</span>
          <span class="sy-pc-boxline" :class="[`sy-pc-t-${box.tone}`, { 'sy-pc-t-soon': soon }]">
            <CloseCircleFilled v-if="box.tone === 'bad'" aria-hidden="true" />
            <ExclamationCircleFilled v-else-if="box.tone === 'warn'" aria-hidden="true" />
            <CalendarOutlined v-else aria-hidden="true" />
            <span class="sr-only">{{ box.long }}</span><span aria-hidden="true">{{ box.text }}</span>
          </span>
          <span class="sy-pc-boxline" :title="remainingText.title">
            <WalletOutlined class="text-sy-faint" aria-hidden="true" /><span class="sr-only">剩余价值</span> {{ remainingText.text }}
          </span>
        </button>
      </div>
    </div>

    <!-- 4. 从家里到这台服务器 (grey stubs when nothing is measured) -->
    <div class="sy-pc-pingrow">
      <div class="sy-pc-ping">
        <PingStrip :ping="pingShown" :via="!!server.viaRelayId" :via-report="viaReport" :idle="pingIdle" :runnable="!!ping && server.enabled" :probing="pinging" @probe="emit('ping')" />
      </div>
    </div>

    <!-- 5. per-protocol delay (one line) and the status line (one line, always reserved) -->
    <div class="sy-pc-extra">
      <div v-if="exit" class="sy-pc-lat text-caption" :title="latTitle || undefined">
        <span class="flex-none text-sy-muted">节点测速</span>
        <a-spin v-if="testing" size="small" />
        <template v-else>
          <span v-for="p in latShown" :key="p.key" class="sy-pc-latitem">
            <span class="truncate text-sy-muted" :style="{ minWidth: latMin(p.label) }">{{ p.label }}</span>
            <LatencyBadge :ms="p.ms" />
          </span>
          <!-- two 「+N」s: the wide card's (after two protocols) and the narrow card's (after one) -->
          <span v-if="latMore" class="sy-chip sy-pc-latmore sy-pc-latmore-wide" :title="latTitle">+{{ latMore }}<span class="sr-only"> 个协议：{{ protocols.slice(LAT_SHOWN).map(p => p.label).join('、') }}</span></span>
          <span v-if="protocols.length > 1" class="sy-chip sy-pc-latmore sy-pc-latmore-narrow" :title="latTitle">+{{ protocols.length - 1 }}<span class="sr-only"> 个协议：{{ protocols.slice(1).map(p => p.label).join('、') }}</span></span>
        </template>
      </div>
      <div v-else class="sy-pc-lat text-caption">
        <a-spin v-if="testing" size="small" />
        <span v-else class="sy-pc-latitem text-sy-muted">经中转延迟 <LatencyBadge :ms="deployed ? server.lastDelayMs : null" /></span>
      </div>

      <div class="sy-pc-slot">
        <ServerJobLine :server="server" plain @open="(id, k) => emit('job', id, k)" />
        <span class="sy-pc-idle text-caption" :title="idleLine">{{ idleLine }}</span>
      </div>
    </div>

    <!-- 6. actions -->
    <footer class="sy-pc-foot">
      <a-button type="link" size="small" class="px-0!" :disabled="busy" @click="emit('deploy')">
        {{ deployLabel }}
      </a-button>
      <a-button type="link" size="small" class="px-0!" :disabled="busy" @click="emit('protocols')">
        {{ exit ? '修改协议' : '添加出口协议' }}
      </a-button>
      <a-button type="link" size="small" class="px-0!" :disabled="testing || !deployed || busy" @click="emit('test')">
        检测
      </a-button>
      <a-button v-if="exit" type="link" size="small" class="px-0!" :disabled="!deployed" @click="emit('share')">
        分享
      </a-button>
      <span class="flex-1" />
      <a-dropdown :menu="{ items: menuItems, onClick: onMenu }" :trigger="['click']" placement="bottomRight">
        <a-tooltip title="更多操作">
          <a-button type="text" size="small" aria-label="更多操作">
            <template #icon>
              <EllipsisOutlined />
            </template>
          </a-button>
        </a-tooltip>
      </a-dropdown>
    </footer>
  </article>
</template>

<style scoped>
/*
 * Six sections on six rows of the page grid (subgrid): the meters, boxes, strip and footer of
 * the cards in one row start at the same height. No container-type here: layout containment
 * would turn the subgrid off (the boxes and meters are their own containers).
 *
 * Spacing: 4 between the lines of one block, 8 between panels side by side, 12 between sections
 * and around the card. Fixed section heights (every state draws the same lines):
 *   head 24 + 4 + address 18 + 4 + chips 22 = 72 · meters 108 · boxes 62 · ping 70
 *   · latency 20 + 4 + status 20 = 44 · footer 1 + 8 + 24 = 33
 */
.sy-pc {
  position: relative;
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  grid-row: span 6;
  grid-template-rows: subgrid;
  row-gap: 0;
  min-width: 0;
  margin-bottom: 12px;
  padding: 12px;
  background: var(--sy-surface);
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  transition: border-color .15s ease-out, box-shadow .15s ease-out;
}
.sy-pc > * + * { margin-top: 12px; }
.sy-pc > :empty { margin-top: 0; }
.sy-pc:hover {
  box-shadow: var(--sy-e1);
  border-color: var(--sy-line-strong);
}
.sy-pc-selected,
.sy-pc-selected:hover {
  border-color: var(--sy-accent);
  box-shadow: 0 0 0 1px var(--sy-accent) inset;
}
.sy-pc-muted::before {
  content: '';
  position: absolute;
  inset: 0 auto 0 0;
  width: 3px;
  border-radius: var(--sy-radius-lg) 0 0 var(--sy-radius-lg);
  background: var(--sy-faint);
  opacity: .5;
}
.sy-pc-muted .sy-pc-name { color: var(--sy-muted); }

/* 1. head */
.sy-pc-top {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}
.sy-pc-head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  height: 24px;
}
.sy-pc-dot {
  flex: none;
  width: 8px;
  height: 8px;
  border-radius: 50%;
}
.sy-pc-dot-ok { background: var(--sy-ok); box-shadow: 0 0 0 3px var(--sy-ok-soft); }
.sy-pc-dot-bad { background: var(--sy-bad); box-shadow: 0 0 0 3px var(--sy-bad-soft); }
.sy-pc-dot-wait {
  background: var(--sy-signal);
  animation: sy-pc-pulse 1.6s ease-in-out infinite;
}
.sy-pc-dot-none {
  background: transparent;
  border: 1.5px solid var(--sy-line-strong);
}
@keyframes sy-pc-pulse {
  0%, 100% { opacity: 1; }
  50% { opacity: .35; }
}
@media (prefers-reduced-motion: reduce) {
  .sy-pc-dot-wait { animation: none; }
}
.sy-pc-name {
  min-width: 0;
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  font-size: 15px;
  line-height: 22px;
  font-weight: 600;
  color: var(--sy-fg);
  text-align: left;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  cursor: pointer;
}
.sy-pc-name:hover { color: var(--sy-accent); }
.sy-pc-star { color: var(--sy-faint); }
/* the small antdv button is 27px: 24 like the rest of the head line */
.sy-pc-head > .sy-pc-star.ant-btn {
  flex: none;
  width: 24px;
  min-width: 24px;
  height: 24px;
}
.sy-pc-star-on,
.sy-pc-star-on:hover { color: var(--sy-warn) !important; }
/* OS: a small neutral letter, the name in the tooltip */
.sy-pc-os {
  flex: none;
  width: 16px;
  height: 16px;
  border: 1px solid var(--sy-line-strong);
  border-radius: 50%;
  font-size: 9px;
  line-height: 14px;
  font-weight: 600;
  text-align: center;
  color: var(--sy-faint);
  cursor: default;
  user-select: none;
}

/* meta + chips */
.sy-pc-meta {
  display: flex;
  align-items: baseline;
  gap: 8px;
  min-width: 0;
  height: 18px;
  overflow: hidden;
  white-space: nowrap;
  color: var(--sy-faint);
}
.sy-pc-meta > .mono {
  flex: 1;
  min-width: 0;
  font-size: 12px;
}
/* v0.33 状态来源: its own width decides what is left out (the card is no container: subgrid) */
.sy-pc-meta { container-type: inline-size; }
.sy-pc-src-short { display: none; }
@container (max-width: 400px) {
  .sy-pc-meta-src > .sy-pc-checked { display: none; }
}
@container (max-width: 250px) {
  .sy-pc-src-long { display: none; }
  .sy-pc-src-short { display: inline; }
}
/* one line: chips that do not fit wrap to a second line that is cut off (listed behind 「+N」) */
.sy-pc-chips {
  position: relative;
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  min-width: 0;
  height: 22px;
  overflow: hidden;
}
/* every chip is capped (ellipsis, the full text in its title): one long chip cannot push the
   role and the price behind 「+N」 */
.sy-pc-chips > .sy-chip { flex: none; max-width: 144px; }
.sy-pc-chips-more { padding-right: 40px; } /* = MORE_ROOM */
.sy-pc-more {
  position: absolute;
  top: 0;
  cursor: default;
}
.sy-pc-chipbtn {
  border: none;
  font-family: inherit;
  cursor: pointer;
}
.sy-pc-chipbtn:disabled { cursor: default; opacity: .6; }
.sy-pc-price { color: var(--sy-fg); }
.sy-pc-price:hover { color: var(--sy-accent); }

/* 3. boxes */
.sy-pc-boxes { container-type: inline-size; }
.sy-pc-boxgrid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}
.sy-pc-box {
  display: flex;
  flex-direction: column;
  justify-content: flex-start;
  min-width: 0;
  padding: 4px 8px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-fg);
  text-align: left;
}
.sy-pc-boxbtn {
  border: 0;
  cursor: pointer;
  transition: background-color .15s;
}
.sy-pc-boxbtn:hover { background: var(--sy-neutral-soft); box-shadow: inset 0 0 0 1px var(--sy-line-strong); }
.sy-pc-box :deep(.anticon) { font-size: 12px; margin-inline-end: 2px; }
.sy-pc-boxlabel {
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-faint);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
/* every line of a box is one line (the boxes keep their height) */
.sy-pc-boxline {
  min-width: 0;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.sy-pc-up { color: var(--sy-up); }
.sy-pc-down { color: var(--sy-down); }
.sy-pc-t-bad { color: var(--sy-bad); }
/* amber text is below AA on the light theme: the icon carries the colour, the text is bold */
.sy-pc-t-warn { font-weight: 600; }
.sy-pc-t-warn :deep(.anticon),
.sy-pc-t-soon :deep(.anticon) { color: var(--sy-warn); }
.sy-pc-t-plain:not(.sy-pc-t-soon) :deep(.anticon) { color: var(--sy-faint); }
.sy-pc-t-none { color: var(--sy-faint); }
@container (max-width: 240px) {
  .sy-pc-boxgrid { grid-template-columns: minmax(0, 1fr); }
}

/* 4. ping */
.sy-pc-ping {
  padding: 4px 8px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
}

/* 5. protocol latency (one line) + the status line (one line, always reserved) */
.sy-pc-extra {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
  container-type: inline-size;
}
.sy-pc-lat {
  display: flex;
  flex-wrap: nowrap;
  align-items: center;
  gap: 8px;
  min-width: 0;
  height: 20px;
  overflow: hidden;
  white-space: nowrap;
}
/* the name and the badge are the line's own flex items (a wrapper's min-content would be the
   whole name): a name gives way down to its floor (latMin, inline), never to one letter, and the
   longer name gives way more. 4px between a name and its badge, 8px between protocols */
.sy-pc-latitem { display: contents; }
.sy-pc-latitem > .truncate { flex: 0 1 auto; }
.sy-pc-latitem :deep(.sy-lat) { flex: none; margin-left: -4px; }
.sy-pc-latmore { flex: none; line-height: 18px; cursor: default; }
.sy-pc-latmore-narrow { display: none; }
/* two protocols + 「+N」 need ~340px: below that one protocol and 「+(N+1)」 (all of them in the title) */
@container (max-width: 339px) {
  .sy-pc-latitem + .sy-pc-latitem,
  .sy-pc-latmore-wide { display: none; }
  .sy-pc-latmore-narrow { display: inline-flex; }
}
/* = the plain ServerJobLine's height: the job line replaces the neutral line without moving anything */
.sy-pc-slot {
  display: flex;
  flex-direction: column;
  justify-content: center;
  height: 20px;
  min-width: 0;
  overflow: hidden;
}
.sy-pc-slot > :deep(.sy-jl) { height: 20px; }
.sy-pc-slot > :deep(.sy-jl) + .sy-pc-idle { display: none; }
.sy-pc-idle {
  color: var(--sy-faint);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 6. footer */
.sy-pc-foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0 12px;
  margin-top: auto;
  padding-top: 8px;
  border-top: 1px solid var(--sy-line);
  font-size: 13px;
}
.sy-pc > .sy-pc-foot { margin-top: 12px; }
/* the small antdv buttons are 27px: 24 (the footer is 1 + 8 + 24) */
.sy-pc-foot :deep(.ant-btn.ant-btn-sm) { height: 24px; }
.sy-pc-foot :deep(.ant-btn-icon-only.ant-btn-sm) { width: 24px; min-width: 24px; }
</style>
