<script setup lang="ts">
import { computed } from 'vue'
import { useNodesStore } from '@/stores/nodes'

const props = defineProps<{ value: string }>()
const nodesStore = useNodesStore()
const label = computed(() => nodesStore.label(props.value))
const kind = computed(() => props.value === 'block' ? 'block' : props.value === 'direct' ? 'direct' : 'node')
</script>

<template>
  <span class="sy-out" :class="`sy-out-${kind}`">{{ label }}</span>
</template>

<style scoped>
.sy-out {
  display: inline-flex;
  align-items: center;
  max-width: 100%;
  padding: 1px 8px;
  border-radius: 6px;
  font-size: 12.5px;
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
.sy-out-block {
  background: var(--sy-bad-soft);
  color: var(--sy-bad);
}
</style>
