<script setup lang="ts">
import type { SnippetLanguage } from '@/utils/monaco'
import { CopyOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import MonacoEditor from '@/components/common/MonacoEditor.vue'
import { useClipboard } from '@/composables/useClipboard'
import { guessSnippetLanguage } from '@/utils/monaco'

/** A titled, copyable command block. `code` is copied; `display` (masked) is shown. */
const props = defineProps<{
  title?: string
  code: string
  display?: string
  /** grammar for highlighting; guessed from the code when omitted */
  lang?: SnippetLanguage
}>()

const { copy } = useClipboard()
const language = computed(() => props.lang ?? guessSnippetLanguage(props.code))
</script>

<template>
  <div class="sy-snippet">
    <div class="sy-snippet-head">
      <span v-if="title" class="text-body-sm font-500">{{ title }}</span>
      <span class="flex-1" />
      <a-button size="small" @click="copy(props.code, title ? `「${title}」` : '命令')">
        <template #icon>
          <CopyOutlined />
        </template>
        复制
      </a-button>
    </div>
    <MonacoEditor
      :model-value="display ?? code"
      read-only
      :language="language"
      :auto-height="{ minLines: 1, maxLines: 16 }"
      :line-numbers="false"
      word-wrap
      :aria-label="title ? `${title}命令` : '命令'"
    />
    <div v-if="$slots.default" class="text-caption sy-snippet-note">
      <slot />
    </div>
  </div>
</template>

<style scoped>
.sy-snippet {
  min-width: 0;
}
.sy-snippet-head {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 6px;
}
.sy-snippet-note {
  margin-top: 6px;
  color: var(--sy-faint);
}
.sy-snippet-note :deep(code) {
  font-family: var(--sy-font-mono);
  overflow-wrap: anywhere;
}
</style>
