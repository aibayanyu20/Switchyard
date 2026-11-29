<script setup lang="ts">
import type { ChartSeriesIn } from '@/utils/usageChart'
import { computed, ref, useTemplateRef, watch } from 'vue'
import { formatBytes } from '@/utils/gateway'
import { bucketLabel, bucketTitle, buildChart, labelIndices, stackRects } from '@/utils/usageChart'

/**
 * Hand-written SVG stacked bars (no chart library): one bar per bucket, one colour per series,
 * hover / tap shows the bucket's numbers, legend items toggle a series.
 */
const props = withDefaults(defineProps<{
  series: readonly ChartSeriesIn[]
  from: string
  to: string
  /** bucket size, seconds */
  step: number
  height?: number
  emptyText?: string
}>(), { height: 220, emptyText: '这段时间还没有用量数据' })

const hidden = ref(new Set<string>())
watch(() => props.series, () => (hidden.value = new Set()))
const model = computed(() => buildChart(props.series, props.from, props.to, props.step, hidden.value))
const empty = computed(() => !props.series.length || model.value.series.every(s => s.total <= 0))

// geometry (viewBox units; the SVG scales to the container width)
const W = 720
const PAD_L = 56
const PAD_R = 8
const PAD_T = 8
const PAD_B = 24
const plotW = W - PAD_L - PAD_R
const plotH = computed(() => props.height - PAD_T - PAD_B)
const n = computed(() => Math.max(1, model.value.buckets.length))
const slot = computed(() => plotW / n.value)
const barW = computed(() => Math.max(1, Math.min(28, slot.value * 0.72)))
const multiDay = computed(() => Date.parse(props.to) - Date.parse(props.from) > 86_400_000 + 1000)
const labels = computed(() => new Set(labelIndices(model.value.buckets.length, 6)))
const bars = computed(() => model.value.buckets.map((b, i) => ({
  b,
  i,
  x: PAD_L + i * slot.value + (slot.value - barW.value) / 2,
  rects: stackRects(b, model.value.series, model.value.max, PAD_L + i * slot.value + (slot.value - barW.value) / 2, barW.value, plotH.value),
})))
const yOf = (v: number) => PAD_T + plotH.value - (model.value.max ? (v / model.value.max) * plotH.value : 0)

function toggle(id: string) {
  const s = new Set(hidden.value)
  if (s.has(id))
    s.delete(id)
  else s.add(id)
  if (s.size >= model.value.series.length)
    return
  hidden.value = s
}

// ---- tooltip ----
const root = useTemplateRef<HTMLElement>('root')
const hover = ref<number | null>(null)
const tipX = ref(0)
function onMove(e: PointerEvent) {
  const svg = (e.currentTarget as SVGSVGElement)
  const r = svg.getBoundingClientRect()
  const x = ((e.clientX - r.left) / r.width) * W
  const i = Math.floor((x - PAD_L) / slot.value)
  hover.value = i >= 0 && i < model.value.buckets.length ? i : null
  const host = root.value?.getBoundingClientRect()
  tipX.value = host ? e.clientX - host.left : 0
}
const tip = computed(() => {
  const i = hover.value
  if (i === null)
    return null
  const b = model.value.buckets[i]
  if (!b)
    return null
  const rows = model.value.series.filter(s => !hidden.value.has(s.id) && (b.values[s.id] ?? 0) > 0)
    .map(s => ({ id: s.id, name: s.name, color: s.color, v: b.values[s.id] ?? 0 }))
  return { title: bucketTitle(b.at, props.step), total: b.total, rows }
})
const tipLeft = computed(() => {
  const w = root.value?.clientWidth ?? 0
  return Math.max(8, Math.min(tipX.value + 12, w - 220))
})
</script>

<template>
  <div ref="root" class="sy-uc">
    <div v-if="empty" class="sy-uc-empty text-body-sm text-sy-muted">
      {{ emptyText }}
    </div>
    <template v-else>
      <svg
        :viewBox="`0 0 ${W} ${height}`"
        preserveAspectRatio="none"
        class="sy-uc-svg"
        :style="{ height: `${height}px` }"
        role="img"
        aria-label="用量趋势图"
        @pointermove="onMove"
        @pointerleave="hover = null"
      >
        <g class="sy-uc-grid">
          <template v-for="t in model.ticks" :key="t">
            <line :x1="PAD_L" :x2="W - PAD_R" :y1="yOf(t)" :y2="yOf(t)" />
          </template>
        </g>
        <rect v-if="hover !== null" class="sy-uc-hover" :x="PAD_L + hover * slot" :y="PAD_T" :width="slot" :height="plotH" />
        <g v-for="bar in bars" :key="bar.i">
          <rect v-for="r in bar.rects" :key="r.id" :x="r.x" :y="PAD_T + r.y" :width="r.w" :height="r.h" :class="`sy-uc-c${r.color}`" rx="1.5" />
        </g>
      </svg>
      <!-- axis labels as HTML so they don't stretch with the SVG -->
      <div class="sy-uc-y" :style="{ height: `${height}px` }">
        <span v-for="t in model.ticks" :key="t" class="sy-uc-ytick" :style="{ top: `${yOf(t)}px` }">{{ formatBytes(t) }}</span>
      </div>
      <div class="sy-uc-x">
        <span
          v-for="bar in bars.filter(x => labels.has(x.i))"
          :key="bar.i"
          class="sy-uc-xtick"
          :style="{ left: `${((bar.x + barW / 2) / W) * 100}%` }"
        >{{ bucketLabel(bar.b.at, step, multiDay) }}</span>
      </div>
      <div v-if="tip" class="sy-uc-tip" :style="{ left: `${tipLeft}px` }" role="status">
        <div class="text-caption text-sy-faint">
          {{ tip.title }}
        </div>
        <div class="text-body-sm font-600">
          {{ formatBytes(tip.total) }}
        </div>
        <div v-for="r in tip.rows.slice(0, 8)" :key="r.id" class="sy-uc-tiprow text-caption">
          <span class="sy-uc-swatch" :class="`sy-uc-c${r.color}`" />
          <span class="truncate flex-1">{{ r.name }}</span>
          <span class="mono">{{ formatBytes(r.v) }}</span>
        </div>
      </div>
    </template>
    <div v-if="!empty" class="sy-uc-legend">
      <button
        v-for="s in model.series"
        :key="s.id"
        type="button"
        class="sy-uc-leg"
        :class="{ 'is-off': hidden.has(s.id) }"
        :aria-pressed="!hidden.has(s.id)"
        :title="hidden.has(s.id) ? '点击显示' : '点击隐藏'"
        @click="toggle(s.id)"
      >
        <span class="sy-uc-swatch" :class="`sy-uc-c${s.color}`" />
        <span class="truncate">{{ s.name }}</span>
        <span class="text-sy-faint mono">{{ formatBytes(s.total) }}</span>
      </button>
    </div>
  </div>
</template>

<style scoped>
.sy-uc {
  position: relative;
  min-width: 0;
  padding-left: 0;
  /* categorical palette, light theme */
  --c0: #3b6fd8; --c1: #e08a1e; --c2: #2f9e6e; --c3: #c2457a; --c4: #7a5cd1; --c5: #1d9bb2; --c6: #b5832f; --c7: #8b95a5;
}
:root[data-theme="dark"] .sy-uc {
  --c0: #7c9df6; --c1: #f0a94e; --c2: #4cc38a; --c3: #ea7aa8; --c4: #a993f2; --c5: #4fc3d6; --c6: #d9b067; --c7: #8e99ab;
}
.sy-uc-c0 { fill: var(--c0); background: var(--c0); }
.sy-uc-c1 { fill: var(--c1); background: var(--c1); }
.sy-uc-c2 { fill: var(--c2); background: var(--c2); }
.sy-uc-c3 { fill: var(--c3); background: var(--c3); }
.sy-uc-c4 { fill: var(--c4); background: var(--c4); }
.sy-uc-c5 { fill: var(--c5); background: var(--c5); }
.sy-uc-c6 { fill: var(--c6); background: var(--c6); }
.sy-uc-c7 { fill: var(--c7); background: var(--c7); }
.sy-uc-svg { display: block; width: 100%; touch-action: pan-y; }
.sy-uc-grid line { stroke: var(--sy-line); stroke-width: 1; vector-effect: non-scaling-stroke; }
.sy-uc-hover { fill: var(--sy-accent-soft); opacity: .6; }
.sy-uc-y { position: absolute; top: 0; left: 0; width: 54px; pointer-events: none; }
.sy-uc-ytick {
  position: absolute;
  right: 4px;
  transform: translateY(-50%);
  font-size: 11px;
  line-height: 14px;
  color: var(--sy-faint);
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}
.sy-uc-x { position: relative; height: 18px; margin-top: -20px; pointer-events: none; }
.sy-uc-xtick {
  position: absolute;
  transform: translateX(-50%);
  font-size: 11px;
  line-height: 14px;
  color: var(--sy-faint);
  white-space: nowrap;
}
.sy-uc-tip {
  position: absolute;
  top: 8px;
  z-index: 2;
  width: 210px;
  padding: 8px 10px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-raised);
  box-shadow: var(--sy-e2);
  pointer-events: none;
}
.sy-uc-tiprow { display: flex; align-items: center; gap: 6px; min-width: 0; }
.sy-uc-swatch { flex: none; width: 10px; height: 10px; border-radius: 3px; }
.sy-uc-legend { display: flex; flex-wrap: wrap; gap: 4px 6px; margin-top: 12px; }
.sy-uc-leg {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  min-width: 0;
  padding: 2px 8px;
  border: 1px solid var(--sy-line);
  border-radius: 999px;
  background: var(--sy-surface);
  color: var(--sy-fg);
  font: inherit;
  font-size: 12px;
  line-height: 20px;
  cursor: pointer;
}
.sy-uc-leg.is-off { opacity: .45; }
.sy-uc-leg.is-off .sy-uc-swatch { background: var(--sy-line-strong); }
.sy-uc-empty {
  display: grid;
  place-items: center;
  min-height: 160px;
  padding: 16px;
  text-align: center;
  border: 1px dashed var(--sy-line-strong);
  border-radius: var(--sy-radius-md);
}
</style>
