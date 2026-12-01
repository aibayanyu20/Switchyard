<script setup lang="ts">
import type { NodeLiveStat } from '@/api/types'
import { computed } from 'vue'
import { formatBytes, formatRate } from '@/utils/format'

/**
 * v0.16 one node's live line: 「↓ 2.0 MB/s ↑ 120 KB/s · 今日 8.1 GB」. Renders nothing while the
 * node is idle (no connection, no rate) unless `always`. Not an aria-live region on purpose.
 */
const props = withDefaults(defineProps<{ stat?: NodeLiveStat | null, always?: boolean, hideToday?: boolean }>(), { always: false, hideToday: false })

const active = computed(() => {
  const s = props.stat
  return !!s && ((s.connections ?? 0) > 0 || (s.upRate ?? 0) > 0 || (s.downRate ?? 0) > 0)
})
const today = computed(() => (props.stat?.today?.up ?? 0) + (props.stat?.today?.down ?? 0))
</script>

<template>
  <span v-if="stat && (active || always)" class="sy-nr mono" :class="{ 'sy-nr--idle': !active }">
    <span class="sy-nr-down"><span aria-hidden="true">↓</span><span class="sr-only">下载</span> {{ formatRate(stat.downRate) }}</span>
    <span class="sy-nr-up"><span aria-hidden="true">↑</span><span class="sr-only">上传</span> {{ formatRate(stat.upRate) }}</span>
    <span v-if="!hideToday && today > 0" class="sy-nr-today">今日 {{ formatBytes(today) }}</span>
  </span>
</template>

<style scoped>
.sy-nr {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 2px 8px;
  min-width: 0;
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-muted);
}
.sy-nr-down { color: var(--sy-down, var(--sy-accent)); }
.sy-nr-up { color: var(--sy-up, var(--sy-signal)); }
.sy-nr--idle .sy-nr-down,
.sy-nr--idle .sy-nr-up { color: var(--sy-faint); }
.sy-nr-today { color: var(--sy-faint); }
</style>
