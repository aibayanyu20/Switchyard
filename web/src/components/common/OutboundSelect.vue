<script setup lang="ts">
import type { OutboundRef } from '@/api/types'
import { storeToRefs } from 'pinia'
import { computed } from 'vue'
import { useNodesStore } from '@/stores/nodes'
import { latencyLevel, latencyText } from '@/utils/format'

const props = withDefaults(defineProps<{
  placeholder?: string
  size?: 'small' | 'middle' | 'large'
  /** hide 直连 / 拦截 (for "which node should this go through?" pickers) */
  nodesOnly?: boolean
}>(), {
  placeholder: '选择出口',
  size: 'middle',
  nodesOnly: false,
})
const model = defineModel<OutboundRef | undefined>('value')

const store = useNodesStore()
const { outboundOptions, fastest } = storeToRefs(store)

const options = computed(() => props.nodesOnly ? outboundOptions.value.slice(1) : outboundOptions.value)
const recommended = computed(() => fastest.value ? `node:${fastest.value.id}` : null)

interface OptionLike { label?: unknown, value?: unknown, latencyMs?: number | null, title?: unknown }

function filter(input: string, option?: OptionLike): boolean {
  return String(option?.label ?? '').toLowerCase().includes(input.toLowerCase())
}
</script>

<template>
  <a-select
    v-model:value="model"
    :options="options"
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
        <span class="inline-flex items-center gap-1.5 shrink-0">
          <a-tag v-if="option.value === recommended" color="success" :bordered="false" class="m-0! text-[11px] leading-[18px] px-1.5!">
            推荐
          </a-tag>
          <span
            v-if="typeof option.data?.latencyMs !== 'undefined'"
            class="mono text-[11.5px]"
            :class="`lat-${latencyLevel(option.data.latencyMs)}`"
          >{{ latencyText(option.data.latencyMs) }}</span>
        </span>
      </div>
    </template>
    <template #notFoundContent>
      <div v-if="store.nodes.length" class="py-2 text-center text-[12.5px] color-ant-text-tertiary">
        没有匹配的出口
      </div>
      <div v-else class="py-2 text-center text-[12.5px] color-ant-text-tertiary">
        还没有节点，
        <router-link :to="{ name: 'nodes', query: { import: '1' } }">
          去导入
        </router-link>
      </div>
    </template>
  </a-select>
</template>
