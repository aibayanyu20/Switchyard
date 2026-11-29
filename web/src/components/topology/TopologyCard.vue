<script setup lang="ts">
import { computed } from 'vue'
import SectionCard from '@/components/ui/SectionCard.vue'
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
  <SectionCard v-if="data && hasDevices" title="线路图" description="每台设备的流量怎么走" class="min-w-0">
    <template #extra>
      <router-link :to="{ name: 'topology' }" class="text-body-sm">
        查看完整线路图 →
      </router-link>
    </template>
    <div v-if="phone" class="grid gap-1.5">
      <div v-for="o in topOutbounds" :key="o.ref" class="flex items-center justify-between gap-2 text-body-sm">
        <span class="truncate" :class="o.missing ? 'color-[var(--sy-bad)]' : ''">{{ o.label }}</span>
        <span class="shrink-0 color-ant-text-tertiary text-caption">{{ o.clients }} 台 · {{ formatFlow(o.totals) }}</span>
      </div>
    </div>
    <div v-else class="max-h-[320px] overflow-auto">
      <TopologyCanvas compact :data="data" :selected="null" @select="id => id && $router.push({ name: 'topology', query: { focus: id } })" />
    </div>
  </SectionCard>
</template>
