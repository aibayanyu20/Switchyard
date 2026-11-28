<script setup lang="ts">
import { CopyOutlined } from '@antdv-next/icons'
import { useClipboard } from '@/composables/useClipboard'

/** A titled, copyable command block. `code` is copied; `display` (masked) is shown. */
const props = defineProps<{
  title?: string
  code: string
  display?: string
}>()

const { copy } = useClipboard()
</script>

<template>
  <div class="sy-snippet">
    <div class="flex items-center gap-2 mb-1.5">
      <span v-if="title" class="text-[13px] font-500">{{ title }}</span>
      <span class="flex-1" />
      <a-button size="small" @click="copy(props.code, title ? `「${title}」` : '命令')">
        <template #icon>
          <CopyOutlined />
        </template>
        复制
      </a-button>
    </div>
    <pre class="code-view sy-snippet-code">{{ display ?? code }}</pre>
    <div v-if="$slots.default" class="text-[12.5px] color-ant-text-tertiary mt-1.5 leading-relaxed">
      <slot />
    </div>
  </div>
</template>

<style scoped>
.sy-snippet-code {
  max-height: 320px;
  white-space: pre-wrap;
  word-break: break-all;
}
</style>
