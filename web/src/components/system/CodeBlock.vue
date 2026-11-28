<script setup lang="ts">
import { CopyOutlined } from '@antdv-next/icons'
import { useClipboard } from '@/composables/useClipboard'

defineProps<{ code: string }>()
const { copy } = useClipboard()
</script>

<template>
  <div class="relative">
    <a-button size="small" class="absolute! top-2 right-4 z-1" @click="copy(code, '配置')">
      <template #icon>
        <CopyOutlined />
      </template>
      复制
    </a-button>
    <pre class="code-view">{{ code }}</pre>
  </div>
</template>
