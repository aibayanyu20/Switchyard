<script setup lang="ts">
import { CopyOutlined } from '@antdv-next/icons'
import { useTemplateRef } from 'vue'
import { useClipboard } from '@/composables/useClipboard'

/** label · value · copy. Below 640px the label sits on top and long values wrap. */
const props = defineProps<{
  label: string
  /** text that gets copied */
  value: string
  /** text that is shown (e.g. with password masked); defaults to value */
  display?: string
}>()

const { copy } = useClipboard()
const valEl = useTemplateRef<HTMLElement>('valEl')
/** if copying fails, select the shown value for a manual copy (not when it is masked) */
function onCopy() {
  void copy(props.value, props.label, props.display === undefined || props.display === props.value ? valEl.value : null)
}
</script>

<template>
  <div class="sy-cf">
    <span class="text-body-sm sy-cf-label">{{ label }}</span>
    <code ref="valEl" class="mono sy-cf-val">{{ display ?? value }}</code>
    <a-tooltip title="复制">
      <a-button size="small" type="text" class="sy-cf-btn" :aria-label="`复制${label}`" @click="onCopy">
        <template #icon>
          <CopyOutlined />
        </template>
      </a-button>
    </a-tooltip>
  </div>
</template>

<style scoped>
.sy-cf {
  display: grid;
  grid-template-columns: 84px minmax(0, 1fr) auto;
  grid-template-areas: 'label val btn';
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.sy-cf-label {
  grid-area: label;
  color: var(--sy-muted);
}
.sy-cf-val {
  grid-area: val;
  display: block;
  min-width: 0;
  padding: 4px 8px;
  border-radius: var(--sy-radius-sm);
  background: var(--sy-sunken);
  border: 1px solid var(--sy-line);
  overflow-x: auto;
  white-space: nowrap;
}
.sy-cf-btn {
  grid-area: btn;
}
@media (max-width: 639px) {
  .sy-cf {
    grid-template-columns: minmax(0, 1fr) auto;
    grid-template-areas: 'label label' 'val btn';
    row-gap: 4px;
  }
  .sy-cf-val {
    white-space: pre-wrap;
    word-break: break-all;
    overflow-x: visible;
  }
}
</style>
