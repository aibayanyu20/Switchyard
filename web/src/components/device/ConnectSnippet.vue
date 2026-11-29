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
    <MonacoEditor
      :model-value="display ?? code"
      read-only
      :language="language"
      :auto-height="{ minLines: 1, maxLines: 16 }"
      :line-numbers="false"
      word-wrap
      :aria-label="title ? `${title}命令` : '命令'"
    />
    <div v-if="$slots.default" class="text-[12.5px] color-ant-text-tertiary mt-1.5 leading-relaxed">
      <slot />
    </div>
  </div>
</template>
