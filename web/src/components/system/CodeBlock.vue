<script setup lang="ts">
import type { CodeLanguage } from '@/utils/monaco'
import { CopyOutlined } from '@antdv-next/icons'
import MonacoEditor from '@/components/common/MonacoEditor.vue'
import { useClipboard } from '@/composables/useClipboard'

withDefaults(defineProps<{ code: string, language?: CodeLanguage }>(), { language: 'json' })
const { copy } = useClipboard()
</script>

<template>
  <div class="relative">
    <a-button size="small" class="absolute! top-2 right-6 z-10" @click="copy(code, '配置')">
      <template #icon>
        <CopyOutlined />
      </template>
      复制
    </a-button>
    <MonacoEditor
      :model-value="code"
      read-only
      :language="language"
      height="60vh"
      :line-numbers="true"
      aria-label="sing-box 配置"
    />
  </div>
</template>
