<script setup lang="ts">
import type { QuotaLevel, TrafficMode } from '@/api/types'
import { computed } from 'vue'
import { formatBytes } from '@/utils/gateway'
import { quotaPercent, quotaTone } from '@/utils/subscriptions'
import { daysUntil, quotaView } from '@/utils/traffic'

/**
 * 「3.2 GB / 100 GB」 with a thin bar; quota 0 = 不限量 (no bar).
 * v0.16 流量额度 (servers / this host): with `thresholds` or `mode` it reads
 * 「已用 A / 额度 N GB · 按目前速度本期约 X」, draws a tick per warn threshold and a 只计出站 chip;
 * the tone follows the server's `level` when given.
 */
const props = withDefaults(defineProps<{
  used: number
  /** bytes; 0 = unlimited */
  quota: number
  /** projected end-of-period use (servers): drawn as a faint marker */
  projected?: number
  compact?: boolean
  /** v0.16: warn thresholds in percent (tick marks; the last one is critical) */
  thresholds?: number[]
  /** v0.16: counting mode (只计出站 / 只计入站 chip) */
  mode?: TrafficMode
  /** v0.16: end of the billing period (「还剩 N 天」) */
  periodEnd?: string | null
  /** v0.16: the server's verdict */
  level?: QuotaLevel | null
}>(), { projected: 0, compact: false })

const quotaStyle = computed(() => props.thresholds !== undefined || props.mode !== undefined)
const view = computed(() => quotaView({
  used: props.used,
  quota: props.quota,
  projected: props.projected,
  mode: props.mode,
  thresholds: props.thresholds,
  level: props.level,
}))
const pct = computed(() => (quotaStyle.value ? view.value.pct : quotaPercent(props.used, props.quota)))
const tone = computed(() => (quotaStyle.value ? view.value.tone : quotaTone(pct.value)))
const projPct = computed(() => (props.projected && props.quota ? Math.min(100, (props.projected / props.quota) * 100) : 0))
const ticks = computed(() => (props.quota ? (props.thresholds ?? []).filter(t => t > 0 && t < 100) : []))
const daysLeft = computed(() => (props.periodEnd ? daysUntil(props.periodEnd) : null))
</script>

<template>
  <div class="sy-qb" :class="{ 'sy-qb--compact': compact }">
    <div v-if="quotaStyle" class="sy-row text-body-sm min-w-0 flex-wrap gap-y-0!">
      <span class="min-w-0">
        <span class="text-sy-muted">已用 </span><span class="font-500 mono">{{ view.usedText }}</span>
        <template v-if="quota">
          <span class="text-sy-faint"> / 额度 </span><span class="mono">{{ view.quotaText }}</span>
        </template>
        <span v-else class="text-sy-faint"> · 未设置额度</span>
      </span>
      <span v-if="view.chip" class="sy-qb-chip">{{ view.chip }}</span>
      <span v-if="quota" class="ml-auto text-caption mono" :class="tone === 'ok' ? 'text-sy-muted' : `text-sy-${tone}`">{{ pct }}%</span>
    </div>
    <div v-else class="sy-row text-body-sm min-w-0">
      <span class="font-500 mono">{{ formatBytes(used) }}</span>
      <span class="text-sy-faint">/ {{ quota ? formatBytes(quota) : '不限量' }}</span>
      <span v-if="quota" class="ml-auto text-caption" :class="tone === 'ok' ? 'text-sy-muted' : `text-sy-${tone}`">{{ pct }}%</span>
    </div>
    <div v-if="quota" class="sy-qb-track" role="progressbar" :aria-valuenow="pct" aria-valuemin="0" aria-valuemax="100" :aria-label="quotaStyle ? view.label : undefined">
      <div class="sy-qb-fill" :class="`sy-tone-${tone}`" :style="{ width: `${pct}%` }" />
      <div v-for="t in ticks" :key="t" class="sy-qb-tick" :style="{ left: `calc(${t}% - 1px)` }" :title="`${t}% 提醒`" />
      <div v-if="projPct > pct" class="sy-qb-proj" :style="{ left: `calc(${projPct}% - 1px)` }" :title="`按目前速度，本期结束约 ${formatBytes(projected)}`" />
    </div>
    <div v-if="quotaStyle && !compact && (view.projectionText || daysLeft !== null)" class="text-caption text-sy-faint">
      <span v-if="view.projectionText" :class="{ 'text-sy-warn': view.projectedOver }">{{ view.projectionText }}</span>
      <template v-if="view.projectionText && daysLeft !== null">
        ·
      </template>
      <span v-if="daysLeft !== null">还剩 {{ daysLeft }} 天</span>
    </div>
  </div>
</template>

<style scoped>
.sy-qb { display: grid; gap: 4px; min-width: 0; }
.sy-qb-track {
  position: relative;
  height: 6px;
  border-radius: 999px;
  background: var(--sy-sunken);
  overflow: hidden;
}
.sy-qb--compact .sy-qb-track { height: 4px; }
.sy-qb-fill {
  height: 100%;
  border-radius: 999px;
  background: var(--tone);
  transition: width .2s var(--sy-ease);
}
.sy-qb-tick {
  position: absolute;
  top: 0;
  bottom: 0;
  width: 2px;
  background: var(--sy-surface);
  opacity: .9;
}
.sy-qb-proj {
  position: absolute;
  top: 0;
  bottom: 0;
  width: 2px;
  background: var(--sy-warn);
  opacity: .7;
}
.sy-qb-chip {
  flex: none;
  padding: 0 6px;
  border-radius: 4px;
  background: var(--sy-signal-soft);
  color: var(--sy-signal);
  font-size: 11px;
  line-height: 18px;
}
</style>
