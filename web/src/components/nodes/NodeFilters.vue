<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{ sources: string[], protocols: string[] }>()
const source = defineModel<string | undefined>('source')
const protocol = defineModel<string | undefined>('protocol')
const keyword = defineModel<string>('keyword', { required: true })

const sourceOptions = computed(() => props.sources.map(s => ({ label: s || '手动添加', value: s })))
const protocolOptions = computed(() => props.protocols.map(p => ({ label: p, value: p })))
</script>

<template>
  <div class="flex flex-wrap gap-2">
    <a-select v-model:value="source" :options="sourceOptions" placeholder="全部来源" allow-clear class="w-[160px]" />
    <a-select v-model:value="protocol" :options="protocolOptions" placeholder="全部协议" allow-clear class="w-[140px]" />
    <a-input-search v-model:value="keyword" placeholder="搜索名称或服务器" allow-clear class="w-[220px]" />
  </div>
</template>
