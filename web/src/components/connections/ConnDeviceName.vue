<script setup lang="ts">
import type { ConnDevice } from '@/api/types'
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import { deviceView } from '@/utils/connections'

/** v0.32 a connection's device: its name linked to the device page, or the client address (no device) */
const props = defineProps<{ device: ConnDevice | null, sourceIp: string, path?: string }>()
const v = computed(() => deviceView(props))
</script>

<template>
  <RouterLink v-if="v.id !== null" :to="{ name: 'device', params: { id: v.id } }" class="sy-cd sy-cd-link" :title="v.tip">
    {{ v.name }}
  </RouterLink>
  <span v-else class="sy-cd sy-cd-none sy-num" :title="v.tip">{{ v.name }}</span>
</template>

<style scoped>
.sy-cd {
  display: inline-block;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  vertical-align: middle;
}
.sy-cd-link { color: var(--sy-fg); }
.sy-cd-link:hover { color: var(--sy-accent); }
.sy-cd-none { color: var(--sy-muted); }
</style>
