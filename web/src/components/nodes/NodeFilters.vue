<script setup lang="ts">
import type { Relay } from '@/api/types'
import type { RelayFilter } from '@/utils/relay'
import { computed } from 'vue'
import { sourceLabel } from './nodeUtils'

/** 「筛选」 contents of the nodes page: 来源 + 协议 (+ 中转 when relays exist). Search lives in the toolbar. */
const props = withDefaults(defineProps<{ sources: string[], protocols: string[], relays?: Relay[] }>(), { relays: () => [] })
/** v0.7 中转 filter (undefined = 全部) */
const relay = defineModel<RelayFilter | undefined>('relay')
const source = defineModel<string | undefined>('source')
const protocol = defineModel<string | undefined>('protocol')

const sourceOptions = computed(() => props.sources.map(s => ({ label: sourceLabel(s), value: s })))
const protocolOptions = computed(() => props.protocols.map(p => ({ label: p, value: p })))
const relayOptions = computed(() => [
  { label: '经由中转', value: 'via' },
  { label: '直连', value: 'direct' },
  ...props.relays.map(r => ({ label: `经由 ${r.name}`, value: r.id })),
])
const active = computed(() => [source.value, protocol.value, relay.value].filter(v => v !== undefined && v !== 'all').length)

function clear() {
  source.value = undefined
  protocol.value = undefined
  relay.value = undefined
}
defineExpose({ active })
</script>

<template>
  <div class="sy-nf">
    <label class="sy-nf-item">
      <span class="text-caption text-sy-muted">来源</span>
      <a-select v-model:value="source" :options="sourceOptions" placeholder="全部来源" allow-clear class="w-full" />
    </label>
    <label class="sy-nf-item">
      <span class="text-caption text-sy-muted">协议</span>
      <a-select v-model:value="protocol" :options="protocolOptions" placeholder="全部协议" allow-clear class="w-full" />
    </label>
    <label v-if="relays.length" class="sy-nf-item">
      <span class="text-caption text-sy-muted">中转</span>
      <a-select v-model:value="relay" :options="relayOptions" placeholder="全部" allow-clear class="w-full" />
    </label>
    <div v-if="active" class="flex justify-end">
      <a-button type="link" size="small" class="px-0!" @click="clear">
        清除筛选
      </a-button>
    </div>
  </div>
</template>

<style scoped>
.sy-nf {
  display: grid;
  gap: 12px;
  width: 100%;
  min-width: 220px;
}
.sy-nf-item {
  display: grid;
  gap: 4px;
}
</style>
