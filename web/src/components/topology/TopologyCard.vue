<script setup lang="ts">
import { computed } from 'vue'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useTopology } from '@/composables/useTopology'
import { formatFlow } from '@/utils/topology'
import TopologyCanvas from './TopologyCanvas.vue'

/** Overview card: a compact topology (phones: the busiest outbounds). */
const { data } = useTopology()
const phone = useMediaQuery('(max-width: 767px)')
const hasDevices = computed(() => (data.value?.summary.devices ?? 0) > 0)
const topOutbounds = computed(() => [...(data.value?.outbounds ?? [])]
  .sort((a, b) => b.totals.connections - a.totals.connections || b.clients - a.clients)
  .slice(0, 5))
</script>

<template>
  <a-card v-if="data && hasDevices" title="路由拓扑" variant="borderless" class="min-w-0">
    <template #extra>
      <router-link :to="{ name: 'topology' }">
        查看完整拓扑 →
      </router-link>
    </template>
    <div v-if="phone" class="grid gap-1.5">
      <div v-for="o in topOutbounds" :key="o.ref" class="flex items-center justify-between gap-2 text-[13px]">
        <span class="truncate" :class="o.missing ? 'color-[var(--sy-bad)]' : ''">{{ o.label }}</span>
        <span class="shrink-0 color-ant-text-tertiary text-[12px]">{{ o.clients }} 台 · {{ formatFlow(o.totals) }}</span>
      </div>
    </div>
    <div v-else class="max-h-[320px] overflow-auto">
      <TopologyCanvas compact :data="data" :selected="null" @select="id => id && $router.push({ name: 'topology', query: { focus: id } })" />
    </div>
  </a-card>
</template>
