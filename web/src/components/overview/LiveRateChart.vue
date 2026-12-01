<script setup lang="ts">
import type { RateSample } from '@/utils/traffic'
import { computed } from 'vue'
import { formatRate } from '@/utils/format'
import { areaPath, rateMax, ratePoints } from '@/utils/traffic'

/**
 * v0.16 last ~2 minutes of gateway speed: ↓ as a filled area, ↑ as a line. Hand-written SVG
 * (no chart library); the samples come from a client-side ring buffer keyed on polledAt.
 */
const props = withDefaults(defineProps<{
  samples: readonly RateSample[]
  /** slots across the width (the buffer size) */
  slots?: number
  height?: number
  /** seconds per sample, for the 「最近 2 分钟」 caption */
  intervalSec?: number
}>(), { slots: 60, height: 96, intervalSec: 2 })

const W = 600
const max = computed(() => rateMax(props.samples))
const down = computed(() => ratePoints(props.samples, 'down', W, props.height, props.slots, max.value))
const up = computed(() => ratePoints(props.samples, 'up', W, props.height, props.slots, max.value))
const area = computed(() => areaPath(down.value, props.height))
const span = computed(() => {
  const s = Math.round((props.slots * props.intervalSec) / 60)
  return s >= 1 ? `最近 ${s} 分钟` : '最近'
})
const latest = computed(() => props.samples[props.samples.length - 1])
const summary = computed(() => latest.value
  ? `网速走势图，${span.value}。当前下载 ${formatRate(latest.value.down)}，上传 ${formatRate(latest.value.up)}`
  : '网速走势图，等待数据')
</script>

<template>
  <figure class="sy-lrc" :style="{ height: `${height}px` }">
    <svg :viewBox="`0 0 ${W} ${height}`" preserveAspectRatio="none" role="img" :aria-label="summary" class="sy-lrc-svg">
      <line x1="0" :y1="height - 0.5" :x2="W" :y2="height - 0.5" class="sy-lrc-base" />
      <line x1="0" y1="0.5" :x2="W" y2="0.5" class="sy-lrc-grid" />
      <path v-if="area" :d="area" class="sy-lrc-area" />
      <polyline v-if="down" :points="down" class="sy-lrc-down" />
      <polyline v-if="up" :points="up" class="sy-lrc-up" />
    </svg>
    <figcaption class="sy-lrc-cap text-caption">
      <span class="mono">{{ formatRate(max) }}</span>
      <span>{{ span }}</span>
    </figcaption>
    <div v-if="samples.length < 2" class="sy-lrc-wait text-caption">
      正在收集数据…
    </div>
  </figure>
</template>

<style scoped>
.sy-lrc {
  position: relative;
  margin: 0;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.sy-lrc-svg {
  display: block;
  width: 100%;
  flex: 1;
  min-height: 0;
  overflow: visible;
}
.sy-lrc-base { stroke: var(--sy-line); stroke-width: 1; vector-effect: non-scaling-stroke; }
.sy-lrc-grid { stroke: var(--sy-line); stroke-width: 1; stroke-dasharray: 3 4; vector-effect: non-scaling-stroke; }
.sy-lrc-area { fill: var(--sy-down, var(--sy-accent)); opacity: .14; }
.sy-lrc-down {
  fill: none;
  stroke: var(--sy-down, var(--sy-accent));
  stroke-width: 2;
  stroke-linejoin: round;
  vector-effect: non-scaling-stroke;
}
.sy-lrc-up {
  fill: none;
  stroke: var(--sy-up, var(--sy-signal));
  stroke-width: 1.5;
  stroke-linejoin: round;
  vector-effect: non-scaling-stroke;
}
.sy-lrc-cap {
  /* above the plot, never over the lines */
  order: -1;
  display: flex;
  justify-content: space-between;
  color: var(--sy-faint);
  pointer-events: none;
}
.sy-lrc-wait {
  position: absolute;
  inset: 0;
  display: grid;
  place-items: center;
  color: var(--sy-faint);
}
</style>
