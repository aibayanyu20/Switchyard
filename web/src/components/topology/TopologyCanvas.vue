<script setup lang="ts">
import type { TopologyResponse } from '@/api/types'
import type { TopoBox } from '@/utils/topology'
import { MinusOutlined, PlusOutlined } from '@antdv-next/icons'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { layoutTopology, topologySummaryText } from '@/utils/topology'

/** SVG routing topology: clients → inbounds → rule layers → outbounds (→ internet). Pan = scroll. */
const props = defineProps<{
  data: TopologyResponse
  selected: string | null
  /** card mode: no toolbar, no internet column, never shrinks below 60 % */
  compact?: boolean
}>()
const emit = defineEmits<{
  select: [id: string | null]
  expand: []
}>()

const expanded = ref(false)
const layout = computed(() => layoutTopology(props.data, {
  selected: props.selected,
  compact: props.compact,
  collapseOfflineOver: expanded.value ? Infinity : 60,
}))
const summaryText = computed(() => topologySummaryText(props.data))
/** overlay edges last so they draw on top; dimmed edges first */
const baseEdges = computed(() => {
  const es = layout.value.edges.filter(e => !e.overlay)
  return [...es.filter(e => e.dim), ...es.filter(e => !e.dim)]
})
const overlayEdges = computed(() => layout.value.edges.filter(e => e.overlay))

// ---- zoom ----
const scroller = ref<HTMLElement | null>(null)
const containerWidth = ref(0)
const zoom = ref(1)
const userZoomed = ref(false)
const MIN_ZOOM = 0.6
const clamp = (z: number) => Math.round(Math.min(1.5, Math.max(MIN_ZOOM, z)) * 10) / 10
function fitZoom(): number {
  const w = containerWidth.value
  if (!w)
    return 1
  const fit = Math.min(1, w / layout.value.width)
  // Below 0.6 labels become unreadable; scroll sideways instead.
  return Math.max(MIN_ZOOM, fit)
}
function fit() {
  userZoomed.value = false
  zoom.value = fitZoom()
}
function step(d: number) {
  userZoomed.value = true
  zoom.value = clamp(zoom.value + d)
}
function onWheel(e: WheelEvent) {
  if (props.compact || !(e.ctrlKey || e.metaKey))
    return
  e.preventDefault()
  step(e.deltaY < 0 ? 0.1 : -0.1)
}

let ro: ResizeObserver | undefined
onMounted(() => {
  const el = scroller.value
  if (!el)
    return
  containerWidth.value = el.clientWidth
  zoom.value = fitZoom()
  if (typeof ResizeObserver !== 'undefined') {
    ro = new ResizeObserver(() => {
      containerWidth.value = el.clientWidth
      if (!userZoomed.value)
        zoom.value = fitZoom()
    })
    ro.observe(el)
  }
})
onBeforeUnmount(() => ro?.disconnect())
watch(() => layout.value.width, () => {
  if (!userZoomed.value)
    zoom.value = fitZoom()
})

// ---- interaction ----
function activate(b: TopoBox) {
  if (b.kind === 'collapsed') {
    expanded.value = true
    emit('expand')
    return
  }
  if (!b.selectable)
    return
  emit('select', props.selected === b.id ? null : b.id)
}
function onKey(e: KeyboardEvent) {
  if (e.key === 'Escape' && props.selected)
    emit('select', null)
}

function ariaLabel(b: TopoBox): string {
  return b.sub ? `${b.title}，${b.sub}` : b.title
}
</script>

<template>
  <div class="topo-wrap relative min-w-0 w-full">
    <div v-if="!compact" class="flex justify-end mb-1">
      <a-space-compact size="small">
        <a-button size="small" aria-label="缩小" :disabled="zoom <= MIN_ZOOM" @click="step(-0.1)">
          <template #icon>
            <MinusOutlined />
          </template>
        </a-button>
        <a-button size="small" aria-label="适应窗口" @click="fit">
          适应
        </a-button>
        <a-button size="small" aria-label="放大" :disabled="zoom >= 1.5" @click="step(0.1)">
          <template #icon>
            <PlusOutlined />
          </template>
        </a-button>
      </a-space-compact>
    </div>
    <div ref="scroller" class="overflow-auto topo-scroll" @wheel="onWheel" @keydown="onKey">
      <svg
        :viewBox="`0 0 ${layout.width} ${layout.height}`"
        :width="layout.width * zoom"
        :height="layout.height * zoom"
        role="group"
        aria-roledescription="路由拓扑图"
        :aria-label="summaryText"
        class="block"
      >
        <title>{{ summaryText }}</title>
        <rect x="0" y="0" :width="layout.width" :height="layout.height" fill="transparent" @click="emit('select', null)" />
        <g>
          <path
            v-for="e in baseEdges"
            :key="e.id"
            :d="e.d"
            class="topo-edge"
            :class="[`tone-${e.tone}`, { 'is-flow': e.animated, 'is-dim': e.dim }]"
            :stroke-width="e.width"
          />
        </g>
        <g
          v-for="b in layout.boxes"
          :key="b.id"
          :transform="`translate(${b.x} ${b.y})`"
          class="topo-box"
          :class="[`kind-${b.kind}`, `tone-${b.tone}`, { 'is-dim': b.dim, 'is-active': b.active, 'is-dashed': b.dashed, 'is-idle': b.idle, 'is-off': b.kind === 'client' && !b.online, 'is-button': b.selectable || b.kind === 'collapsed' }]"
          :tabindex="b.selectable || b.kind === 'collapsed' ? 0 : undefined"
          :role="b.selectable || b.kind === 'collapsed' ? 'button' : undefined"
          :aria-label="ariaLabel(b)"
          :aria-pressed="b.selectable ? b.active : undefined"
          @click.stop="activate(b)"
          @keydown.enter.prevent="activate(b)"
          @keydown.space.prevent="activate(b)"
        >
          <title>{{ ariaLabel(b) }}</title>
          <rect class="topo-rect" :width="b.w" :height="b.h" rx="8" />
          <template v-if="b.kind === 'client'">
            <rect v-if="b.tone === 'both'" class="stripe stripe-proxy" x="0" y="6" width="4" :height="(b.h - 12) / 2" rx="2" />
            <rect v-if="b.tone === 'both'" class="stripe stripe-gateway" x="0" :y="b.h / 2" width="4" :height="(b.h - 12) / 2" rx="2" />
            <rect v-else class="stripe" :class="`stripe-${b.tone}`" x="0" y="6" width="4" :height="b.h - 12" rx="2" />
            <circle v-if="b.online" class="online-dot" :cx="b.w - 12" cy="12" r="3.5" />
          </template>
          <text class="topo-label" x="12" y="17">{{ b.label }}</text>
          <text v-if="b.sub" class="topo-sub" x="12" y="32">{{ b.sub }}</text>
        </g>
        <g>
          <template v-for="e in overlayEdges" :key="e.id">
            <path :d="e.d" class="topo-edge tone-focus is-overlay" :class="{ 'is-flow': e.animated }" :stroke-width="Math.max(1.5, e.width - 1)" />
            <text v-if="e.label" class="topo-flow-label" :x="e.lx" :y="e.ly" text-anchor="middle">约 {{ e.label }}</text>
          </template>
        </g>
      </svg>
    </div>
  </div>
</template>

<style scoped>
.topo-scroll {
  max-width: 100%;
  outline: none;
}
.topo-edge {
  fill: none;
  stroke: var(--sy-line);
  stroke-linecap: round;
  transition: opacity 0.15s;
}
.topo-edge.tone-live { stroke: var(--sy-accent); }
.topo-edge.tone-block { stroke: var(--sy-bad); }
.topo-edge.tone-focus { stroke: var(--sy-signal); }
.topo-edge.tone-off { stroke: var(--sy-faint); stroke-dasharray: 4 4; }
.topo-edge.is-dim { opacity: 0.25; }
.topo-edge.is-flow {
  stroke-dasharray: 6 6;
  animation: topo-dash 1s linear infinite;
}
.topo-edge.is-overlay { stroke-dasharray: 6 4; opacity: 0.9; }
@keyframes topo-dash {
  to { stroke-dashoffset: -12; }
}
@media (prefers-reduced-motion: reduce) {
  .topo-edge.is-flow { animation: none; }
}

.topo-box { transition: opacity 0.15s; }
.topo-box.is-button { cursor: pointer; }
.topo-box.is-idle:not(.is-active):not(:hover):not(:focus-visible) { opacity: 0.55; }
.topo-box.is-dim,
.topo-box.is-dim.is-idle:not(.is-active):not(:hover):not(:focus-visible) { opacity: 0.25; }
.topo-box:focus { outline: none; }
.topo-box:focus-visible .topo-rect { stroke: var(--sy-accent); stroke-width: 2; }
.topo-rect {
  fill: var(--sy-surface);
  stroke: var(--sy-line);
  stroke-width: 1;
}
.topo-box.is-button:hover .topo-rect { stroke: var(--sy-muted); }
.topo-box.is-dashed .topo-rect { stroke-dasharray: 4 3; }
.topo-box.is-active .topo-rect,
.topo-box.is-active:hover .topo-rect { stroke: var(--sy-signal); stroke-width: 2; }

.topo-label {
  fill: var(--sy-fg);
  font-size: 13px;
  font-weight: 500;
}
.topo-sub {
  fill: var(--sy-muted);
  font-size: 11px;
}
.topo-box.is-off .topo-sub { fill: var(--sy-faint); }
.online-dot { fill: var(--sy-ok); }

.stripe-proxy { fill: var(--sy-accent); }
.stripe-gateway { fill: var(--sy-signal); }
.stripe-faint { fill: var(--sy-faint); }
.kind-client.tone-faint .topo-rect,
.kind-collapsed .topo-rect,
.kind-more .topo-rect { stroke: var(--sy-faint); fill: var(--sy-sunken); }
.kind-more { opacity: 0.85; }

/* inbounds */
.kind-inbound.tone-off .topo-rect { stroke: var(--sy-faint); }
.kind-inbound.tone-off .topo-sub { fill: var(--sy-bad); }

/* rule layers (LAYER_META tones) */
.kind-layer.tone-pre .topo-rect { fill: var(--sy-surface); stroke: var(--sy-signal); }
.kind-layer.tone-pre .topo-label { fill: var(--sy-signal); }
.kind-layer.tone-device .topo-rect { fill: var(--sy-accent-soft); stroke: var(--sy-accent); }
.kind-layer.tone-device .topo-label { fill: var(--sy-accent); }
.kind-layer.tone-profile .topo-rect { fill: var(--sy-surface); stroke: var(--sy-accent); }
.kind-layer.tone-profile .topo-label { fill: var(--sy-accent); }
.kind-layer.tone-node .topo-rect { fill: var(--sy-signal-soft); stroke: var(--sy-signal); }
.kind-layer.tone-node .topo-label { fill: var(--sy-signal); }
.kind-layer.tone-global .topo-rect { fill: var(--sy-ok-soft); stroke: var(--sy-ok); }
.kind-layer.tone-global .topo-label { fill: var(--sy-ok); }
.kind-layer.tone-external .topo-rect { fill: var(--sy-surface); stroke: var(--sy-line-strong); }
.kind-layer.tone-external .topo-label { fill: var(--sy-fg); }
.kind-layer.tone-default .topo-rect { fill: var(--sy-sunken); stroke: var(--sy-line); }
.kind-layer.tone-default .topo-label { fill: var(--sy-muted); }

/* outbounds (OutboundTag scheme) */
.kind-outbound.tone-node .topo-rect { fill: var(--sy-accent-soft); }
.kind-outbound.tone-node .topo-label { fill: var(--sy-accent); }
.kind-outbound.tone-direct .topo-rect { fill: var(--sy-sunken); }
.kind-outbound.tone-block .topo-rect { fill: var(--sy-bad-soft); stroke: var(--sy-bad); }
.kind-outbound.tone-block .topo-label { fill: var(--sy-bad); }
.kind-outbound.tone-missing .topo-rect { stroke: var(--sy-bad); fill: var(--sy-surface); }
.kind-outbound.tone-missing .topo-label { fill: var(--sy-bad); }
.kind-outbound.tone-disabled .topo-rect { stroke: var(--sy-faint); fill: var(--sy-surface); }
.kind-outbound.tone-disabled .topo-label { fill: var(--sy-muted); }

.kind-outbound.tone-relay .topo-rect { fill: var(--sy-signal-soft); }
.kind-outbound.tone-relay .topo-label { fill: var(--sy-signal); }

/* v0.7 relay column (status tones) */
.kind-relay .topo-rect { fill: var(--sy-signal-soft); stroke: var(--sy-signal); }
.kind-relay .topo-label { fill: var(--sy-signal); }
.kind-relay.tone-warn .topo-rect { stroke: var(--sy-warn); }
.kind-relay.tone-warn .topo-sub { fill: var(--sy-warn); }
.kind-relay.tone-bad .topo-rect { stroke: var(--sy-bad); }
.kind-relay.tone-bad .topo-sub { fill: var(--sy-bad); }
.kind-relay.tone-off .topo-rect { stroke: var(--sy-faint); fill: var(--sy-surface); }
.kind-relay.tone-off .topo-label { fill: var(--sy-muted); }

.kind-internet .topo-rect { fill: var(--sy-sunken); }

.topo-flow-label {
  fill: var(--sy-signal);
  font-size: 11px;
  font-weight: 500;
  paint-order: stroke;
  stroke: var(--sy-surface);
  stroke-width: 4px;
  stroke-linejoin: round;
}
.topo-box.is-active .topo-rect { stroke: var(--sy-signal); }
</style>
