<script setup lang="ts">
import type { ServerPing } from '@/api/types'
import { CheckCircleFilled, CloseCircleFilled, ExclamationCircleFilled, WarningFilled } from '@antdv-next/icons'
import { computed, nextTick, ref, shallowRef, watch } from 'vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import { lossText, pingAllLost, pingAria, pingNowTone, pingPortLabel, pingSlots, pingTickHeight, pingTickText, pingTone } from '@/utils/probeDashboard'

/**
 * v0.31 「从家里到这台服务器」: one tick per 30 s round (newest at the right), colour by latency
 * (green < 150 ms, amber < 300 ms, red from 300 ms or any loss); an answered round is a bar of at least
 * 10 px growing to full height at 300 ms, a slot without a round a short grey stub, and a
 * round with every attempt lost is full height and hatched, so colour is never the only signal.
 * One tooltip follows the hovered tick; ←/→ move it from the keyboard.
 * Card: header, the strip across the full width, then one line of numbers under it (no empty
 * band above the bars next to a two-line number column). Fixed height: the number line never
 * wraps; why a round failed or why nothing is measured is in the card's message icon
 * (ServerAlerts) and in the tick tooltips, not under the strip.
 */
const props = withDefaults(defineProps<{
  ping: ServerPing
  /** ticks drawn (30 on cards, 10 in the table) */
  slots?: number
  /** table variant: no header, numbers inline */
  compact?: boolean
  /** the server's nodes normally go through a relay (the tooltip says this is the direct path) */
  via?: boolean
  /** card: the number line when nothing is measured (kind none) */
  idle?: string
}>(), { slots: 30, compact: false, via: false, idle: '没法从家里测' })

const max = computed(() => (props.compact ? 14 : 18))
const ticks = computed(() => pingSlots(props.ping, props.slots).map(r => ({
  r,
  tone: pingTone(r),
  lost: pingAllLost(r),
  h: pingTickHeight(r, max.value),
})))
const none = computed(() => props.ping.kind === 'none')
const hasRounds = computed(() => props.ping.rounds.length > 0)
const tone = computed(() => pingNowTone(props.ping))
const port = computed(() => pingPortLabel(props.ping))
const aria = computed(() => pingAria(props.ping))
const nowText = computed(() => {
  if (!hasRounds.value)
    return '测量中…'
  return props.ping.ms === null ? '无应答' : `${props.ping.ms} ms`
})
const lossBad = computed(() => (props.ping.loss ?? 0) > 0)

const help = computed(() => {
  const what = port.value ? `的 ${port.value}` : ''
  const per = props.ping.kind === 'ssh' ? '每轮 1 次' : '每轮 3 次'
  const base = `面板所在的这台网关直接连这台服务器${what}，每 ${props.ping.every || 30} 秒测一轮（${per}），只在打开「我的服务器」时测，不经过代理。`
  return props.via ? `${base}节点平时经中转连接，这里测的是家里直连。` : base
})

// ---- one tooltip that follows the hovered / focused tick ----
const strip = ref<HTMLElement | null>(null)
const tip = shallowRef<{ forceAlign: () => void } | null>(null)
const idx = ref<number | null>(null)
const tipText = computed(() => (idx.value === null ? '' : pingTickText(ticks.value[idx.value]?.r)))
/** the tooltip wraps between the 「 · 」 parts only (never inside 连接超时) */
const tipParts = computed(() => tipText.value.split(' · '))
const anchorLeft = computed(() => (idx.value === null ? '50%' : `${((idx.value + 0.5) / props.slots) * 100}%`))

function onMove(e: PointerEvent) {
  const el = strip.value
  if (!el)
    return
  const rect = el.getBoundingClientRect()
  if (!rect.width)
    return
  idx.value = Math.max(0, Math.min(props.slots - 1, Math.floor(((e.clientX - rect.left) / rect.width) * props.slots)))
}
function onFocus() {
  if (idx.value === null)
    idx.value = props.slots - 1
}
function onKey(e: KeyboardEvent) {
  if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
    e.preventDefault()
    const d = e.key === 'ArrowLeft' ? -1 : 1
    idx.value = Math.max(0, Math.min(props.slots - 1, (idx.value ?? props.slots - 1) + d))
  }
  else if (e.key === 'Escape') {
    idx.value = null
  }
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
      <span v-if="port" class="text-caption text-sy-faint sy-num">{{ port }}</span>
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
            <span v-for="(part, i) in tipParts" :key="i" :style="{ display: 'inline-block', whiteSpace: 'nowrap', marginInlineEnd: i < tipParts.length - 1 ? '.35em' : 0 }">{{ i < tipParts.length - 1 ? `${part} ·` : part }}</span>
          </template>
          <span class="sy-ps-anchor" :style="{ left: anchorLeft }" aria-hidden="true" />
        </a-tooltip>
      </div>
      <div v-if="none && compact" class="sy-ps-why text-caption text-sy-faint" :title="ping.error">
        没法测
      </div>
      <div v-else-if="compact && !none" class="sy-ps-inline sy-num">
        <span :class="hasRounds ? 'text-sy-fg' : 'text-sy-faint'">{{ nowText }}</span>
        <template v-if="hasRounds">
          <span class="text-sy-faint"> · </span>
          <span class="text-sy-muted">{{ lossText(ping.loss) }}</span>
        </template>
      </div>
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
      <span v-if="hasRounds" class="sy-ps-loss" title="最近 15 分钟">
        <WarningFilled v-if="lossBad" class="sy-ps-i-warn" aria-hidden="true" />
        丢包 {{ lossText(ping.loss) }}
      </span>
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
}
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
/* table only: 10 ticks × 4px + 9 gaps × 2px; the card strip fills its column */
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
  flex: 0 0 4px;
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
.sy-ps-inline {
  font-size: 12px;
  line-height: 18px;
  white-space: nowrap;
}
</style>
