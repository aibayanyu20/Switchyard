<script setup lang="ts">
import type { OutboundRef } from '@/api/types'
import { ThunderboltOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, ref } from 'vue'
import { nodesApi } from '@/api'
import LatencyText from '@/components/common/LatencyText.vue'
import { useNodesStore } from '@/stores/nodes'
import { feedback } from '@/utils/feedback'
import { nodeRef } from '@/utils/outbound'
import { sortNodesForPick } from './onboarding'

/** Searchable list of enabled nodes, fastest first, with a one-click latency test. */
const model = defineModel<OutboundRef | undefined>('value')

const nodesStore = useNodesStore()
const { nodes } = storeToRefs(nodesStore)
const testing = ref(false)

const sorted = computed(() => sortNodesForPick(nodes.value))
const options = computed(() => sorted.value.map(n => ({
  value: nodeRef(n.id),
  label: n.name,
  protocol: n.protocol,
  source: n.source,
  latencyMs: n.latencyMs,
})))

interface OptionLike { label?: unknown, source?: unknown, protocol?: unknown }
function filter(input: string, option?: OptionLike): boolean {
  const q = input.toLowerCase()
  return [option?.label, option?.source, option?.protocol].some(v => String(v ?? '').toLowerCase().includes(q))
}

async function test() {
  testing.value = true
  try {
    const res = await nodesApi.latency(sorted.value.map(n => n.id))
    nodesStore.applyLatency(res.results ?? [])
    const ok = (res.results ?? []).filter(r => r.latencyMs >= 0).length
    feedback.message.success(`测速完成：${ok} / ${res.results?.length ?? 0} 个可用，已按速度排序`)
  }
  catch {}
  finally {
    testing.value = false
  }
}
</script>

<template>
  <div class="flex flex-wrap gap-2 items-center">
    <a-select
      v-model:value="model"
      :options="options"
      show-search
      :filter-option="filter"
      placeholder="选择一个节点"
      class="flex-1 min-w-[240px]"
      popup-match-select-width
    >
      <template #optionRender="{ option }">
        <div class="flex items-center gap-2 min-w-0">
          <span class="truncate flex-1">{{ option.label }}</span>
          <a-tag v-if="option.data?.protocol" :bordered="false" class="m-0! text-[11px]">
            {{ option.data.protocol }}
          </a-tag>
          <LatencyText :ms="option.data?.latencyMs" class="text-[11.5px] w-[52px] text-right" />
        </div>
      </template>
    </a-select>
    <a-tooltip title="测一下每个节点的速度，帮你挑最快的">
      <a-button :loading="testing" @click="test">
        <template #icon>
          <ThunderboltOutlined />
        </template>
        测速
      </a-button>
    </a-tooltip>
  </div>
</template>
