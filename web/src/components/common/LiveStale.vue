<script setup lang="ts">
import { storeToRefs } from 'pinia'
import { computed } from 'vue'
import { useLiveStore } from '@/stores/live'

/**
 * v0.16: marks live numbers that stopped updating (reconnecting, or the timed refreshes fail),
 * so a frozen speed never passes for a current one. Renders nothing while `show` is false.
 * Pair it with the global `.sy-stale` class on the numbers (dims them).
 */
const props = defineProps<{ show: boolean }>()
const { mode } = storeToRefs(useLiveStore())
const tip = computed(() => mode.value === 'connecting'
  ? '实时连接断开了，正在重新连接；这里显示的是断开前的数字'
  : '有一会儿没收到新数据了，这里显示的是之前的数字；正在重试')
</script>

<template>
  <a-tooltip v-if="props.show" :title="tip">
    <span class="sy-ls text-caption" role="status" tabindex="0" :aria-label="`数据已过期：${tip}`">
      <span class="sy-ls-dot" aria-hidden="true" />数据已过期
    </span>
  </a-tooltip>
</template>

<style scoped>
.sy-ls {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 0 8px;
  border-radius: 999px;
  background: var(--sy-warn-soft);
  color: var(--sy-warn);
  white-space: nowrap;
  cursor: default;
}
.sy-ls-dot {
  width: 6px;
  height: 6px;
  border-radius: 999px;
  background: currentColor;
}
</style>
