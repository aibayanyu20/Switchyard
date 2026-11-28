<script setup lang="ts">
import type { StatusResponse } from '@/api/types'
import { computed } from 'vue'
import ConfigStatusTag from '@/components/common/ConfigStatusTag.vue'
import { useApplyStore } from '@/stores/apply'
import { formatTime } from '@/utils/format'

const props = defineProps<{ status: StatusResponse }>()
const applyStore = useApplyStore()

const sb = computed(() => props.status.singbox)
const state = computed<{ badge: 'processing' | 'warning' | 'error', text: string }>(() => {
  if (!sb.value.available)
    return { badge: 'warning', text: '未找到 sing-box' }
  return sb.value.running ? { badge: 'processing', text: '运行中' } : { badge: 'error', text: '未运行' }
})
</script>

<template>
  <a-card title="sing-box" variant="borderless" class="h-full">
    <template #extra>
      <a-button size="small" :loading="applyStore.reapplying" @click="applyStore.reapply()">
        重新应用
      </a-button>
    </template>
    <a-descriptions :column="1" size="small">
      <a-descriptions-item label="状态">
        <a-badge :status="state.badge" :text="state.text" />
      </a-descriptions-item>
      <a-descriptions-item label="版本">
        <span class="mono">{{ sb.version || '—' }}</span>
      </a-descriptions-item>
      <a-descriptions-item label="PID">
        <span class="mono">{{ sb.running ? sb.pid : '—' }}</span>
      </a-descriptions-item>
      <a-descriptions-item label="启动于">
        <span class="mono">{{ sb.running ? formatTime(sb.startedAt) : '—' }}</span>
      </a-descriptions-item>
      <a-descriptions-item label="最近配置">
        <template v-if="status.lastVersion">
          <span class="mono mr-2">#{{ status.lastVersion.id }}</span>
          <ConfigStatusTag :status="status.lastVersion.status" />
          <span class="color-ant-text-tertiary text-[12px]">{{ formatTime(status.lastVersion.createdAt) }}</span>
        </template>
        <span v-else class="color-ant-text-tertiary">尚未生成</span>
      </a-descriptions-item>
    </a-descriptions>
    <a-alert v-if="sb.lastError" type="error" class="mt-2" title="最近错误">
      <template #description>
        <pre class="m-0 mono whitespace-pre-wrap break-all max-h-40 overflow-auto">{{ sb.lastError }}</pre>
      </template>
    </a-alert>
  </a-card>
</template>
