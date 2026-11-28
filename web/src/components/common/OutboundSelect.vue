<script setup lang="ts">
import type { OutboundRef } from '@/api/types'
import { storeToRefs } from 'pinia'
import { useNodesStore } from '@/stores/nodes'
import { latencyLevel, latencyText } from '@/utils/format'

withDefaults(defineProps<{ placeholder?: string, size?: 'small' | 'middle' | 'large' }>(), {
  placeholder: '选择出口',
  size: 'middle',
})
const model = defineModel<OutboundRef | undefined>('value')

const { outboundOptions } = storeToRefs(useNodesStore())

interface OptionLike { label?: unknown, value?: unknown, latencyMs?: number | null, title?: unknown }

function filter(input: string, option?: OptionLike): boolean {
  return String(option?.label ?? '').toLowerCase().includes(input.toLowerCase())
}
</script>

<template>
  <a-select
    v-model:value="model"
    :options="outboundOptions"
    :placeholder="placeholder"
    :size="size"
    show-search
    :filter-option="filter"
    popup-match-select-width
    class="min-w-[200px]"
  >
    <template #optionRender="{ option }">
      <div class="flex items-center justify-between gap-3">
        <span class="truncate" :class="{ 'color-ant-error': option.value === 'block' }">{{ option.label }}</span>
        <span
          v-if="typeof option.data?.latencyMs !== 'undefined'"
          class="mono text-[11.5px]"
          :class="`lat-${latencyLevel(option.data.latencyMs)}`"
        >{{ latencyText(option.data.latencyMs) }}</span>
      </div>
    </template>
  </a-select>
</template>
