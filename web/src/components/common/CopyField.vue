<script setup lang="ts">
import { CopyOutlined } from '@antdv-next/icons'
import { useClipboard } from '@/composables/useClipboard'

const props = defineProps<{
  label: string
  /** text that gets copied */
  value: string
  /** text that is shown (e.g. with password masked); defaults to value */
  display?: string
}>()

const { copy } = useClipboard()
</script>

<template>
  <div class="grid grid-cols-[84px_1fr_auto] items-center gap-2">
    <span class="text-[12.5px] color-ant-text-tertiary">{{ label }}</span>
    <code class="mono sy-copy-val">{{ display ?? value }}</code>
    <a-tooltip title="复制">
      <a-button size="small" type="text" :aria-label="`复制${label}`" @click="copy(props.value, label)">
        <template #icon>
          <CopyOutlined />
        </template>
      </a-button>
    </a-tooltip>
  </div>
</template>

<style scoped>
.sy-copy-val {
  display: block;
  min-width: 0;
  padding: 4px 8px;
  border-radius: 6px;
  background: var(--sy-code-bg);
  border: 1px solid var(--sy-line);
  overflow-x: auto;
  white-space: nowrap;
}
</style>
