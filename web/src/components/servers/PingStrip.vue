<script setup lang="ts">
import type { ServerPing, ServerReportState } from '@/api/types'
import { CheckCircleFilled, CloseCircleFilled, ExclamationCircleFilled, SyncOutlined, WarningFilled } from '@antdv-next/icons'
import { computed, nextTick, ref, shallowRef, watch } from 'vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import { useNow } from '@/composables/useNow'
import { lossText, PING_TIP_NOWRAP_MAX, pingAllLost, pingAria, pingNextText, pingNowTone, pingPathLabel, pingPortLabel, pingScheduleText, pingSkipped, pingSlotText, pingTickHeight, pingTimeSlots, pingTone, pingViaHelp, pingViaName, pingWaitText, pingWindowText } from '@/utils/probeDashboard'

/**
 * 「从家里到这台服务器」 (v0.33): the last 24 hours as time slots, one per scheduled round (48 half
 * hours, or 24 hours when measured hourly), the newest at the right ending now. Each slot shows the
 * newest round inside it (a 「立即测」 round adds to the scheduled one), coloured by latency
 * (green < 150 ms, amber < 300 ms, red from 300 ms or any loss); an answered round is a bar of at least
 * 10 px growing to full height at 300 ms, a slot without a round a short grey stub, and a
 * round with every attempt lost is full height and hatched, so colour is never the only signal.
 * One tooltip follows the hovered tick (time, numbers, 手动测, how many rounds the slot holds);
 * ←/→ move it from the keyboard.
 * Card: header (with the 「立即测」 icon), the strip across the full width, then one line of numbers
 * under it: the newest round · 24 小时丢包 · 下次 10:30 (测量中… while a round runs). Fixed height:
 * the number line never wraps; why a round failed or why nothing is measured is in the card's
 * message icon (ServerAlerts) and in the tick tooltips, not under the strip.
 * The panel measures by itself in the background (every 30 minutes, or every hour): the strip
 * never waits for the page.
 * v0.31.2 kind via: an exit with a 主中转 is measured home → relay → exit; the header names the
 * relay (「经 搬瓦工美国加州 · TCP 26727」, one line, cut with … when long) and each tick's tooltip
 * splits the time into 「家里到中转 · 中转到出口」 when known. A skipped round (sent 0) is a grey stub.
 * v0.33: the 主中转's 上报程序 dials this server (`viaReport` 'ok', or unknown); a 主中转 without
 * 状态上报 is measured over its SSH connection only when one happens to be open (the help says so).
 */
const props = withDefaults(defineProps<{
  ping: ServerPing
  /** only the newest N slots (12 in the table); all of the window when absent */
  slots?: number
  /** table variant: no header, numbers inline */
  compact?: boolean
  /** the server's nodes normally go through a relay (older backends measure the direct path; kind via does not) */
  via?: boolean
  /** card: the number line when nothing is measured (kind none) */
  idle?: string
  /** show the 「立即测」 icon (emits `probe`) */
  runnable?: boolean
  /** a 「立即测」 request for this server is out */
  probing?: boolean
  /** v0.33 kind via: the 主中转's 状态上报 (its live entry); absent = unknown (an older backend, no entry) */
  viaReport?: ServerReportState
}>(), { compact: false, via: false, idle: '没法从家里测', runnable: false, probing: false })
const emit = defineEmits<{
  /** 「立即测」: measure one extra round now */
  probe: []
}>()

// the slots move on every half hour: a coarse clock is enough (a new round lands in the newest slot anyway)
const now = useNow(30_000)
const max = computed(() => (props.compact ? 14 : 18))
const slotList = computed(() => pingTimeSlots(props.ping, now.value, props.slots))
const ticks = computed(() => slotList.value.map(sl => ({
  sl,
  tone: pingTone(sl.round),
  lost: pingAllLost(sl.round),
  h: pingTickHeight(sl.round, max.value),
})))
const count = computed(() => ticks.value.length)
const none = computed(() => props.ping.kind === 'none')
const hasRounds = computed(() => props.ping.rounds.length > 0)
const tone = computed(() => pingNowTone(props.ping))
const port = computed(() => pingPortLabel(props.ping))
/** the header's right side: 「经 <中转> · TCP 443」 (kind via) or 「TCP 443」 */
const path = computed(() => pingPathLabel(props.ping))
const aria = computed(() => pingAria(props.ping))
/** a round runs (the backend says so, or our 「立即测」 is out) */
const measuring = computed(() => props.probing || !!props.ping.measuring)
const canRun = computed(() => props.runnable && !none.value)
const nowText = computed(() => {
  if (!hasRounds.value)
    return measuring.value ? '测量中…' : pingWaitText(props.ping)
  if (pingSkipped(props.ping.rounds.at(-1)))
    return '没测成'
  return props.ping.ms === null ? '无应答' : `${props.ping.ms} ms`
})
/** the last part of the number line: 测量中… while a round runs, else when the next one is */
const nextText = computed(() => (measuring.value ? '测量中…' : pingNextText(props.ping)))
const lossBad = computed(() => (props.ping.loss ?? 0) > 0)
const windowText = computed(() => pingWindowText(props.ping))
const runLabel = computed(() => (measuring.value ? '正在测…' : '立即测一次'))
/** the table cell's number line in full (the loss part is cut when the column is narrow) */
const inlineTitle = computed(() => {
  const parts = [hasRounds.value ? `${nowText.value} · 最近 ${windowText.value}丢包 ${lossText(props.ping.loss)}` : '']
  if (props.ping.kind === 'via')
    parts.push(path.value)
  return parts.filter(Boolean).join(' · ') || undefined
})

const help = computed(() => {
  const p = props.ping
  const what = port.value ? `的 ${port.value}` : ''
  const schedule = pingScheduleText(p)
  if (p.kind === 'via')
    return pingViaHelp(pingViaName(p), what, schedule, props.viaReport)
  if (p.kind === 'none' && p.viaRelayId)
    return `这台的节点经主中转连接，延迟也只经主中转测，不从家里直连。现在测不了：${p.error || '主中转不可用'}`
  const per = p.kind === 'ssh' ? '每轮 1 次' : '每轮 3 次'
  const base = `面板所在的这台网关直接连这台服务器${what}（${per}），不经过代理。${schedule}。一根竖条是一轮，鼠标停在竖条上（手机上点一下竖条）能看到那一轮的数字。`
  return props.via ? `${base}节点平时经中转连接，这里测的是家里直连。` : base
})

// ---- one tooltip that follows the hovered / focused tick ----
const strip = ref<HTMLElement | null>(null)
const tip = shallowRef<{ forceAlign: () => void } | null>(null)
const idx = ref<number | null>(null)
const tipText = computed(() => (idx.value === null ? '' : pingSlotText(ticks.value[idx.value]?.sl, props.ping, now.value)))
/**
 * the tooltip wraps between the 「 · 」 parts (never inside 连接超时 or 58 ms); a part too long for one
 * line (a reason such as 中转机的 SSH 不允许转发…) wraps inside itself, within the 340 px box
 */
const tipParts = computed(() => tipText.value.split(' · '))
function tipWraps(part: string): boolean {
  return part.length > PING_TIP_NOWRAP_MAX
}
const anchorLeft = computed(() => (idx.value === null ? '50%' : `${((idx.value + 0.5) / count.value) * 100}%`))

function onMove(e: PointerEvent) {
  const el = strip.value
  if (!el)
    return
  const rect = el.getBoundingClientRect()
  if (!rect.width)
    return
  idx.value = Math.max(0, Math.min(count.value - 1, Math.floor(((e.clientX - rect.left) / rect.width) * count.value)))
}
function onFocus() {
  if (idx.value === null)
    idx.value = count.value - 1
}
function onKey(e: KeyboardEvent) {
  if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
    e.preventDefault()
    const d = e.key === 'ArrowLeft' ? -1 : 1
    idx.value = Math.max(0, Math.min(count.value - 1, (idx.value ?? count.value - 1) + d))
  }
  else if (e.key === 'Escape') {
    idx.value = null
  }
}
function run() {
  if (canRun.value && !measuring.value)
    emit('probe')
}
watch(idx, async (v) => {
  if (v === null)
    return
  await nextTick()
  tip.value?.forceAlign()
})
</script>

<template>
  <div class="sy-ps" :class="{ 'sy-ps-compact': compact }">
    <div v-if="!compact" class="sy-ps-head">
      <span class="text-caption text-sy-muted">从家里到这台服务器<InfoTip :text="help" /></span>
      <span v-if="path" class="sy-ps-path text-caption text-sy-faint sy-num" :title="path">{{ path }}</span>
      <button v-if="canRun" type="button" class="sy-ps-run" :class="{ 'sy-ps-run-on': measuring }" :disabled="measuring" :aria-label="runLabel" :title="runLabel" @click="run">
        <SyncOutlined :spin="measuring" aria-hidden="true" />
      </button>
    </div>
    <div class="sy-ps-body" :class="{ 'sy-ps-body-one': !compact }">
      <div
        ref="strip"
        class="sy-ps-strip"
        role="img"
        :tabindex="hasRounds ? 0 : -1"
        :aria-label="aria"
        @pointermove="onMove"
        @pointerleave="idx = null"
        @focus="onFocus"
        @blur="idx = null"
        @keydown="onKey"
      >
        <span
          v-for="(t, i) in ticks"
          :key="i"
          class="sy-ps-tick"
          :class="[`sy-ps-${t.tone}`, { 'sy-ps-lost': t.lost, 'sy-ps-cur': i === idx }]"
          :style="{ height: `${t.h}px` }"
        />
        <a-tooltip ref="tip" :open="idx !== null && hasRounds" placement="top" :mouse-enter-delay="0" :styles="{ root: { maxWidth: '340px' } }">
          <template #title>
            <span v-for="(part, i) in tipParts" :key="i" :style="{ display: 'inline-block', maxWidth: '100%', whiteSpace: tipWraps(part) ? 'normal' : 'nowrap', overflowWrap: 'anywhere', marginInlineEnd: i < tipParts.length - 1 ? '.35em' : 0 }">{{ i < tipParts.length - 1 ? `${part} ·` : part }}</span>
          </template>
          <span class="sy-ps-anchor" :style="{ left: anchorLeft }" aria-hidden="true" />
        </a-tooltip>
      </div>
      <div v-if="none && compact" class="sy-ps-why text-caption text-sy-faint" :title="ping.error">
        没法测
      </div>
      <div v-else-if="compact && !none" class="sy-ps-inline sy-num" :title="inlineTitle">
        <span class="sy-ps-inline-ms" :class="hasRounds ? 'text-sy-fg' : 'text-sy-faint'">{{ hasRounds || measuring ? nowText : '等第一轮' }}</span>
        <span v-if="hasRounds" class="sy-ps-inline-loss text-sy-muted"><span class="text-sy-faint"> · </span>{{ lossText(ping.loss) }}</span>
      </div>
      <button v-if="compact && canRun" type="button" class="sy-ps-run" :class="{ 'sy-ps-run-on': measuring }" :disabled="measuring" :aria-label="runLabel" :title="runLabel" @click="run">
        <SyncOutlined :spin="measuring" aria-hidden="true" />
      </button>
    </div>
    <div v-if="none && !compact" class="sy-ps-nums sy-num" :title="ping.error || undefined">
      <span class="sy-ps-ms sy-ps-wait sy-ps-idle">{{ idle }}</span>
    </div>
    <div v-else-if="!compact" class="sy-ps-nums sy-num">
      <span class="sy-ps-ms" :class="{ 'sy-ps-wait': !hasRounds }">
        <CheckCircleFilled v-if="tone === 'ok'" class="sy-ps-i-ok" aria-hidden="true" />
        <ExclamationCircleFilled v-else-if="tone === 'warn'" class="sy-ps-i-warn" aria-hidden="true" />
        <CloseCircleFilled v-else-if="tone === 'bad'" class="sy-ps-i-bad" aria-hidden="true" />
        {{ nowText }}
      </span>
      <span v-if="hasRounds" class="sy-ps-loss" :title="`最近 ${windowText}所有轮次的丢包`">
        <WarningFilled v-if="lossBad" class="sy-ps-i-warn" aria-hidden="true" />
        {{ windowText }}丢包 {{ lossText(ping.loss) }}
      </span>
      <span v-if="hasRounds && nextText" class="sy-ps-next">{{ nextText }}</span>
    </div>
  </div>
</template>

<style scoped>
.sy-ps {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}
.sy-ps-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
  min-width: 0;
  white-space: nowrap;
}
.sy-ps-head > :first-child { flex: none; }
/* 「经 <中转名> · TCP 443」: one line, cut with … (the card height never changes) */
.sy-ps-path {
  margin-inline-start: auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/* 「立即测」: an 18px icon button (the header line stays 18px; a 24px antdv button would not) */
.sy-ps-run {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 18px;
  padding: 0;
  border: 0;
  border-radius: var(--sy-radius-sm);
  background: none;
  color: var(--sy-muted);
  font-size: 12px;
  cursor: pointer;
}
.sy-ps-run:hover:not(:disabled) { color: var(--sy-fg); background: var(--sy-line); }
.sy-ps-run:focus-visible { outline: 2px solid var(--sy-accent); outline-offset: 1px; }
.sy-ps-run:disabled { cursor: default; }
.sy-ps-run-on { color: var(--sy-accent); }
.sy-ps-head > .sy-ps-run:nth-child(2) { margin-inline-start: auto; }
.sy-ps-body {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  align-items: end;
  gap: 10px;
}
.sy-ps-body-one { grid-template-columns: minmax(0, 1fr); }
.sy-ps-strip {
  position: relative;
  display: flex;
  align-items: flex-end;
  gap: 2px;
  height: 18px;
  min-width: 0;
  border-radius: 2px;
  cursor: default;
  touch-action: pan-y;
}
/* table only: the newest 12 slots, 12 ticks × 3px + 11 gaps × 2px; the card strip fills its column */
.sy-ps-compact .sy-ps-strip {
  flex: none;
  width: 58px;
  height: 14px;
}
.sy-ps-tick {
  flex: 1 1 0;
  min-width: 2px;
  border-radius: 1px 1px 0 0;
  transition: height .3s ease-out;
}
.sy-ps-compact .sy-ps-tick {
  flex: 0 0 3px;
  min-width: 0;
}
.sy-ps-ok { background: var(--sy-ok); }
.sy-ps-warn { background: var(--sy-warn); }
.sy-ps-bad { background: var(--sy-bad); }
.sy-ps-none { background: var(--sy-line-strong); }
.sy-ps-lost {
  background: repeating-linear-gradient(45deg, var(--sy-bad) 0 2px, var(--sy-bad-soft) 2px 4px);
}
.sy-ps-cur {
  outline: 1px solid var(--sy-fg);
  outline-offset: 1px;
}
.sy-ps-anchor {
  position: absolute;
  top: 0;
  width: 1px;
  height: 100%;
  pointer-events: none;
}
/* one line, always (the card height does not depend on it) */
.sy-ps-nums {
  display: flex;
  flex-wrap: nowrap;
  align-items: center;
  gap: 0 12px;
  min-width: 0;
  height: 18px;
  overflow: hidden;
}
.sy-ps-ms {
  display: inline-flex;
  white-space: nowrap;
  align-items: center;
  gap: 4px;
  font-size: 13px;
  line-height: 18px;
  font-weight: 600;
  color: var(--sy-fg);
}
.sy-ps-ms :deep(.anticon) { font-size: 12px; }
.sy-ps-wait {
  font-weight: 400;
  color: var(--sy-faint);
}
.sy-ps-loss {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 12px;
  line-height: 18px;
  white-space: nowrap;
  color: var(--sy-muted);
}
/* 「下次 10:30」 / 「测量中…」: last on the line, the first part cut when the card is narrow */
.sy-ps-next {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  font-size: 12px;
  line-height: 18px;
  white-space: nowrap;
  color: var(--sy-faint);
}
.sy-ps-idle {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}
.sy-ps-i-ok { color: var(--sy-ok); }
.sy-ps-i-warn { color: var(--sy-warn); }
.sy-ps-i-bad { color: var(--sy-bad); }
.sy-ps-why {
  max-width: 180px;
  text-align: right;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sy-ps-compact .sy-ps-body {
  display: flex;
  align-items: center;
  gap: 8px;
}
.sy-ps-compact .sy-ps-why { max-width: 100px; }
/* the number line takes what is left between the strip and the 立即测 icon: the ms always shows,
   the loss is cut (full text in the title) so the icon never spills into the next column */
.sy-ps-inline {
  display: flex;
  flex: 0 1 auto;
  min-width: 0;
  font-size: 12px;
  line-height: 18px;
  white-space: nowrap;
}
.sy-ps-inline-ms { flex: none; }
.sy-ps-inline-loss {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}
.sy-ps-compact .sy-ps-run { flex: none; }
</style>
