<script setup lang="ts">
import { AppstoreOutlined, CloseOutlined, TableOutlined } from '@antdv-next/icons'
import { computed, h, watch } from 'vue'
import { selectAllState } from '@/utils/cards'

export type ListView = 'card' | 'table'

/**
 * List header: title + count, 卡片/表格 toggle (persisted per page), a filter
 * segmented control, select-all for the visible items and a batch bar that
 * appears while something is selected.
 */
const props = defineProps<{
  title: string
  count: number
  filterOptions: Array<{ label: string, value: string }>
  /** ids currently visible (select-all acts on these) */
  visibleIds: number[]
  /** localStorage key suffix for the view mode */
  storageKey: string
}>()

const view = defineModel<ListView>('view', { required: true })
const filter = defineModel<string>('filter', { required: true })
const selected = defineModel<number[]>('selected', { required: true })

const KEY = `sy-view:${props.storageKey}`
try {
  const saved = localStorage.getItem(KEY)
  if (saved === 'card' || saved === 'table')
    view.value = saved
}
catch {}
watch(view, (v) => {
  try {
    localStorage.setItem(KEY, v)
  }
  catch {}
})

const viewOptions = [
  { label: '卡片', value: 'card', icon: h(AppstoreOutlined) },
  { label: '表格', value: 'table', icon: h(TableOutlined) },
]

const all = computed(() => selectAllState(props.visibleIds, selected.value))

function toggleAll(checked: boolean) {
  selected.value = checked ? [...props.visibleIds] : []
}
</script>

<template>
  <div class="sy-lt">
    <div class="sy-lt-row">
      <span class="sy-lt-title">{{ title }}<span class="sy-lt-count">{{ count }}</span></span>
      <a-segmented v-model:value="view" :options="viewOptions" size="small" />
      <a-segmented v-model:value="filter" :options="filterOptions" size="small" />
      <a-checkbox
        :checked="all.checked"
        :indeterminate="all.indeterminate"
        :disabled="!visibleIds.length"
        @change="(e: any) => toggleAll(!!e.target.checked)"
      >
        全选
      </a-checkbox>
      <span class="flex-1" />
      <slot name="extra" />
    </div>
    <div v-if="$slots.filters" class="sy-lt-row">
      <slot name="filters" />
    </div>
    <div v-if="selected.length" class="sy-lt-batch" role="toolbar" aria-label="批量操作">
      <span class="font-500">已选 {{ selected.length }} 项</span>
      <span class="sy-lt-sep" />
      <slot name="batch" />
      <span class="flex-1" />
      <a-button type="text" size="small" @click="selected = []">
        <template #icon>
          <CloseOutlined />
        </template>
        取消选择
      </a-button>
    </div>
  </div>
</template>

<style scoped>
.sy-lt {
  display: flex;
  flex-direction: column;
  gap: 10px;
  margin-bottom: 14px;
}
.sy-lt-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px 14px;
  min-width: 0;
}
.sy-lt-title {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  font-size: 15px;
  font-weight: 600;
  color: var(--sy-fg);
}
.sy-lt-count {
  font-family: var(--sy-font-mono);
  font-size: 14px;
  color: var(--sy-muted);
}
.sy-lt-batch {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px 10px;
  padding: 6px 8px 6px 14px;
  background: var(--sy-accent-soft);
  color: var(--sy-accent);
  border-radius: 8px;
}
.sy-lt-sep {
  width: 1px;
  height: 16px;
  background: currentColor;
  opacity: 0.3;
}
</style>
