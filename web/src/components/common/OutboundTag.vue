<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { refRelayId } from '@/utils/relay'

const props = defineProps<{ value: string }>()
const nodesStore = useNodesStore()
const relaysStore = useRelaysStore()
onMounted(() => {
  if (refRelayId(props.value) !== null)
    void relaysStore.ensure()
})
const label = computed(() => nodesStore.label(props.value))
const kind = computed(() => props.value === 'block' || props.value === 'drop' ? 'block' : props.value === 'direct' ? 'direct' : refRelayId(props.value) !== null ? 'relay' : 'node')
</script>

<template>
  <span class="sy-out" :class="`sy-out-${kind}`" :title="kind === 'relay' ? `中转机：${label}（从中转机直接出网）` : undefined">{{ label }}</span>
</template>

<style scoped>
.sy-out {
  display: inline-flex;
  align-items: center;
  max-width: 100%;
  padding: 1px 8px;
  border-radius: var(--sy-radius-sm);
  font-size: 13px;
  line-height: 20px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  background: var(--sy-accent-soft);
  color: var(--sy-accent);
}
.sy-out-direct {
  background: var(--sy-sunken);
  color: var(--sy-muted);
}
.sy-out-relay {
  background: var(--sy-signal-soft);
  color: var(--sy-signal);
}
.sy-out-block {
  background: var(--sy-bad-soft);
  color: var(--sy-bad);
}
</style>
