<script setup lang="ts">
import type { TopologyResponse } from '@/api/types'
import { computed, ref } from 'vue'
import GraphCanvas from '@/components/graph/GraphCanvas.vue'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { topologyScene } from '@/utils/graphScenes'
import { layoutTopology, topologySummaryText } from '@/utils/topology'

/**
 * Routing topology: clients → inbounds → rule layers → [relays] → outbounds (→ internet), drawn with
 * AntV X6 (GraphCanvas): drag to pan, Ctrl + wheel / pinch to zoom, 适应画布 / 重置.
 */
const props = defineProps<{
  data: TopologyResponse
  selected: string | null
  /** card mode: no internet column, a shorter canvas */
  compact?: boolean
}>()
const emit = defineEmits<{
  select: [id: string | null]
  expand: []
}>()

const expanded = ref(false)
/** desktop: the big map may fill the window (more fits at a readable zoom); phones keep room to scroll the page past it */
const phone = useMediaQuery('(max-width: 767px)')
const layout = computed(() => layoutTopology(props.data, {
  selected: props.selected,
  compact: props.compact,
  collapseOfflineOver: expanded.value ? Infinity : 60,
}))
const summaryText = computed(() => topologySummaryText(props.data))
const scene = computed(() => topologyScene(layout.value))
const boxes = computed(() => new Map(layout.value.boxes.map(b => [b.id, b])))
/** where every device's traffic enters (代理端口 / 旁路由): the opening view keeps it in sight */
const entryId = computed(() => layout.value.boxes.find(b => b.kind === 'inbound')?.id ?? null)

function activate(id: string) {
  const b = boxes.value.get(id)
  if (!b)
    return
  if (b.kind === 'collapsed') {
    expanded.value = true
    emit('expand')
    return
  }
  if (!b.selectable)
    return
  emit('select', props.selected === b.id ? null : b.id)
}
function clear() {
  if (props.selected)
    emit('select', null)
}
</script>

<template>
  <GraphCanvas
    class="topo-graph"
    :scene="scene"
    :label="`路由拓扑图：${summaryText}`"
    :compact="compact"
    :anchor="entryId"
    :min-height="compact ? 200 : 260"
    :max-height="compact ? 320 : 1600"
    :max-vh="compact ? 0.5 : phone ? 0.65 : 1"
    :reserve="compact || phone ? 0 : 96"
    @activate="activate"
    @blank="clear"
    @escape="clear"
  />
</template>

<style scoped>
/* X6 renders the cells outside this component's template: every rule is :deep */
:deep(.topo-edge) {
  fill: none;
  stroke: var(--sy-line);
  stroke-linecap: round;
  transition: opacity 0.15s;
}
:deep(.topo-edge.tone-live) { stroke: var(--sy-accent); }
:deep(.topo-edge.tone-block) { stroke: var(--sy-bad); }
:deep(.topo-edge.tone-focus) { stroke: var(--sy-signal); }
:deep(.topo-edge.tone-off) { stroke: var(--sy-faint); stroke-dasharray: 4 4; }
:deep(.topo-edge.is-dim) { opacity: 0.25; }
:deep(.topo-edge.is-flow) {
  /* butt caps: round caps on a dashed line swell every dash into a bead */
  stroke-linecap: butt;
  stroke-dasharray: 8 6;
  animation: topo-dash 1s linear infinite;
}
:deep(.topo-edge.is-overlay) { stroke-dasharray: 6 4; opacity: 0.9; }
@keyframes topo-dash {
  to { stroke-dashoffset: -14; }
}
@media (prefers-reduced-motion: reduce) {
  :deep(.topo-edge.is-flow) { animation: none; }
}

:deep(.topo-box) { transition: opacity 0.15s; }
:deep(.topo-box.is-idle:not(.is-active):not(:hover):not(:focus-visible)) { opacity: 0.55; }
:deep(.topo-box.is-dim),
:deep(.topo-box.is-dim.is-idle:not(.is-active):not(:hover):not(:focus-visible)) { opacity: 0.25; }
:deep(.topo-box:focus-visible .topo-rect) { stroke: var(--sy-accent); stroke-width: 2; }
:deep(.topo-rect) {
  fill: var(--sy-surface);
  stroke: var(--sy-line);
  stroke-width: 1;
}
:deep(.topo-box.is-button:hover .topo-rect) { stroke: var(--sy-muted); }
:deep(.topo-box.is-dashed .topo-rect) { stroke-dasharray: 4 3; }
:deep(.topo-box.is-active .topo-rect),
:deep(.topo-box.is-active:hover .topo-rect) { stroke: var(--sy-signal); stroke-width: 2; }

:deep(.topo-label) {
  fill: var(--sy-fg);
  font-size: 13px;
  font-weight: 500;
}
:deep(.topo-sub) {
  fill: var(--sy-muted);
  font-size: 11px;
}
:deep(.topo-box.is-off .topo-sub) { fill: var(--sy-faint); }
:deep(.online-dot) { fill: var(--sy-ok); }

:deep(.stripe-proxy) { fill: var(--sy-accent); }
:deep(.stripe-gateway) { fill: var(--sy-signal); }
:deep(.stripe-faint) { fill: var(--sy-faint); }
:deep(.kind-client.tone-faint .topo-rect),
:deep(.kind-collapsed .topo-rect),
:deep(.kind-more .topo-rect) { stroke: var(--sy-faint); fill: var(--sy-sunken); }
:deep(.kind-more) { opacity: 0.85; }

/* inbounds */
:deep(.kind-inbound.tone-off .topo-rect) { stroke: var(--sy-faint); }
:deep(.kind-inbound.tone-off .topo-sub) { fill: var(--sy-bad); }

/* rule layers (LAYER_META tones) */
:deep(.kind-layer.tone-pre .topo-rect) { fill: var(--sy-surface); stroke: var(--sy-signal); }
:deep(.kind-layer.tone-pre .topo-label) { fill: var(--sy-signal); }
:deep(.kind-layer.tone-device .topo-rect) { fill: var(--sy-accent-soft); stroke: var(--sy-accent); }
:deep(.kind-layer.tone-device .topo-label) { fill: var(--sy-accent); }
:deep(.kind-layer.tone-profile .topo-rect) { fill: var(--sy-surface); stroke: var(--sy-accent); }
:deep(.kind-layer.tone-profile .topo-label) { fill: var(--sy-accent); }
:deep(.kind-layer.tone-node .topo-rect) { fill: var(--sy-signal-soft); stroke: var(--sy-signal); }
:deep(.kind-layer.tone-node .topo-label) { fill: var(--sy-signal); }
:deep(.kind-layer.tone-global .topo-rect) { fill: var(--sy-ok-soft); stroke: var(--sy-ok); }
:deep(.kind-layer.tone-global .topo-label) { fill: var(--sy-ok); }
:deep(.kind-layer.tone-external .topo-rect) { fill: var(--sy-surface); stroke: var(--sy-line-strong); }
:deep(.kind-layer.tone-external .topo-label) { fill: var(--sy-fg); }
:deep(.kind-layer.tone-default .topo-rect) { fill: var(--sy-sunken); stroke: var(--sy-line); }
:deep(.kind-layer.tone-default .topo-label) { fill: var(--sy-muted); }

/* outbounds (OutboundTag scheme) */
:deep(.kind-outbound.tone-node .topo-rect) { fill: var(--sy-accent-soft); }
:deep(.kind-outbound.tone-node .topo-label) { fill: var(--sy-accent); }
:deep(.kind-outbound.tone-direct .topo-rect) { fill: var(--sy-sunken); }
:deep(.kind-outbound.tone-block .topo-rect) { fill: var(--sy-bad-soft); stroke: var(--sy-bad); }
:deep(.kind-outbound.tone-block .topo-label) { fill: var(--sy-bad); }
:deep(.kind-outbound.tone-missing .topo-rect) { stroke: var(--sy-bad); fill: var(--sy-surface); }
:deep(.kind-outbound.tone-missing .topo-label) { fill: var(--sy-bad); }
:deep(.kind-outbound.tone-disabled .topo-rect) { stroke: var(--sy-faint); fill: var(--sy-surface); }
:deep(.kind-outbound.tone-disabled .topo-label) { fill: var(--sy-muted); }

:deep(.kind-outbound.tone-relay .topo-rect) { fill: var(--sy-signal-soft); }
:deep(.kind-outbound.tone-relay .topo-label) { fill: var(--sy-signal); }

/* v0.7 relay column (status tones) */
:deep(.kind-relay .topo-rect) { fill: var(--sy-signal-soft); stroke: var(--sy-signal); }
:deep(.kind-relay .topo-label) { fill: var(--sy-signal); }
:deep(.kind-relay.tone-warn .topo-rect) { stroke: var(--sy-warn); }
:deep(.kind-relay.tone-warn .topo-sub) { fill: var(--sy-warn); }
:deep(.kind-relay.tone-bad .topo-rect) { stroke: var(--sy-bad); }
:deep(.kind-relay.tone-bad .topo-sub) { fill: var(--sy-bad); }
:deep(.kind-relay.tone-off .topo-rect) { stroke: var(--sy-faint); fill: var(--sy-surface); }
:deep(.kind-relay.tone-off .topo-label) { fill: var(--sy-muted); }

:deep(.kind-internet .topo-rect) { fill: var(--sy-sunken); }

:deep(.topo-flow-label) {
  fill: var(--sy-signal);
  font-size: 11px;
  font-weight: 500;
  paint-order: stroke;
  stroke: var(--sy-surface);
  stroke-width: 4px;
  stroke-linejoin: round;
}
:deep(.topo-box.is-active .topo-rect) { stroke: var(--sy-signal); }
</style>
