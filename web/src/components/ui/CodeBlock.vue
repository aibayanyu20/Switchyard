<script setup lang="ts">
import type { CodeLanguage } from '@/utils/monaco'
import { CopyOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import MonacoEditor from '@/components/common/MonacoEditor.vue'
import { useClipboard } from '@/composables/useClipboard'

/**
 * Read-only code with a 复制 button. Default: a big Monaco view (60vh) — the old
 * system/CodeBlock.vue. `inline`: a one-or-few-line command (plain <pre>, e.g. sudo switchyard setup-link).
 */
const props = withDefaults(defineProps<{
  code: string
  language?: CodeLanguage
  /** what the copy toast names ("已复制{what}") */
  what?: string
  height?: string
  inline?: boolean
  ariaLabel?: string
}>(), { language: 'json', what: '配置', height: '60vh', inline: false })
const { copy } = useClipboard()
const label = computed(() => props.ariaLabel ?? (props.inline ? '命令' : 'sing-box 配置'))
</script>

<template>
  <div v-if="inline" class="sy-cb-inline">
    <pre class="sy-cb-pre mono" :aria-label="label" tabindex="0">{{ code }}</pre>
    <a-tooltip title="复制">
      <a-button type="text" size="small" class="sy-cb-copy" :aria-label="`复制${what}`" @click="copy(code, what)">
        <template #icon>
          <CopyOutlined />
        </template>
      </a-button>
    </a-tooltip>
  </div>
  <div v-else class="relative">
    <a-button size="small" class="absolute! top-2 right-6 z-10" @click="copy(code, what)">
      <template #icon>
        <CopyOutlined />
      </template>
      复制
    </a-button>
    <MonacoEditor
      :model-value="code"
      read-only
      :language="language"
      :height="height"
      :line-numbers="true"
      :aria-label="label"
    />
  </div>
</template>

<style scoped>
.sy-cb-inline {
  display: flex;
  align-items: flex-start;
  gap: 4px;
  min-width: 0;
  padding: 6px 6px 6px 12px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
}
.sy-cb-pre {
  flex: 1;
  min-width: 0;
  margin: 0;
  padding: 2px 0;
  font-size: 12.5px;
  line-height: 20px;
  white-space: pre-wrap;
  word-break: break-all;
  color: var(--sy-fg);
}
.sy-cb-copy {
  flex: none;
}
</style>
