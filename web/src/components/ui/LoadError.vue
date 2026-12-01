<script setup lang="ts">
import { ReloadOutlined, WarningOutlined } from '@antdv-next/icons'
import EmptyState from './EmptyState.vue'

/**
 * A list that failed to load (not the same as an empty list): warn-toned EmptyState with the
 * error text and a 重试 button. Use it when `store.error && !store.loaded`.
 */
withDefaults(defineProps<{
  title?: string
  message?: string | null
  /** draw the surface panel around it (default true: it replaces a whole list) */
  framed?: boolean
  compact?: boolean
  /** shows a spinner on 重试 while the retry runs */
  loading?: boolean
}>(), { title: '加载失败', message: null, framed: true, compact: false, loading: false })
const emit = defineEmits<{ retry: [] }>()
</script>

<template>
  <EmptyState
    :icon="WarningOutlined"
    tone="warn"
    :title="title"
    :description="message || '服务暂时没有响应，检查网络后重试'"
    :framed="framed"
    :compact="compact"
    role="alert"
  >
    <template #action>
      <a-button :loading="loading" @click="emit('retry')">
        <template #icon>
          <ReloadOutlined />
        </template>
        重试
      </a-button>
    </template>
  </EmptyState>
</template>
