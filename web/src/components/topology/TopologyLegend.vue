<script setup lang="ts">
import type { TopoRouteLayer } from '@/api/types'
import { LAYER_META } from '@/utils/layers'
import { TOPO_LAYERS } from '@/utils/topology'

/** layers: the ones drawn (topoLayers); defaults to every layer */
withDefaults(defineProps<{ unusedNodes?: number, relays?: number, layers?: readonly TopoRouteLayer[] }>(), { layers: () => TOPO_LAYERS })

const lines = [
  { cls: 'is-live', text: '实时流量' },
  { cls: 'is-idle', text: '静态规则' },
  { cls: 'is-block', text: '拦截' },
  { cls: 'is-off', text: '未生效/已停用' },
  { cls: 'is-focus', text: '选中路径' },
]
</script>

<template>
  <div class="flex flex-wrap items-center gap-x-4 gap-y-2 text-caption color-ant-text-secondary">
    <span v-for="l in lines" :key="l.cls" class="inline-flex items-center gap-1.5">
      <svg width="26" height="8" aria-hidden="true"><line x1="1" y1="4" x2="25" y2="4" class="sw" :class="l.cls" /></svg>
      {{ l.text }}
    </span>
    <span class="inline-flex items-center gap-1.5">
      <span class="sy-chip sy-chip-accent">代理</span>
      <span class="sy-chip sy-chip-signal">旁路由</span>
    </span>
    <span class="inline-flex items-center gap-1.5">
      <span v-for="l in layers" :key="l" class="sy-chip" :class="`sy-chip-${LAYER_META[l].tone}`">{{ LAYER_META[l].name }}</span>
    </span>
    <span v-if="relays" class="inline-flex items-center gap-1.5">
      <span class="sy-chip sy-chip-signal">中转机</span>
      <span class="color-ant-text-tertiary">流量先到中转机再到节点</span>
    </span>
    <span v-if="unusedNodes" class="color-ant-text-tertiary">另有 {{ unusedNodes }} 个节点未被使用</span>
  </div>
</template>

<style scoped>
.sw { stroke-width: 2.5; stroke-linecap: round; stroke: var(--sy-line); }
.sw.is-live { stroke: var(--sy-accent); stroke-dasharray: 6 4; animation: sw-dash 1s linear infinite; }
.sw.is-idle { stroke: var(--sy-muted); }
.sw.is-block { stroke: var(--sy-bad); }
.sw.is-off { stroke: var(--sy-faint); stroke-dasharray: 4 4; }
.sw.is-focus { stroke: var(--sy-signal); }
@keyframes sw-dash { to { stroke-dashoffset: -10; } }
@media (prefers-reduced-motion: reduce) {
  .sw.is-live { animation: none; }
}
</style>
