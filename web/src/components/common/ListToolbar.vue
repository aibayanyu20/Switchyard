<script setup lang="ts">
import { AppstoreOutlined, CloseOutlined, FilterOutlined, SearchOutlined, TableOutlined } from '@antdv-next/icons'
import { computed, h, ref, watch } from 'vue'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { selectAllState } from '@/utils/cards'

export type ListView = 'card' | 'table'

/**
 * List header: title + count, 卡片/表格 toggle (persisted per page), a filter
 * segmented control, optional search (v-model:query), the `filters` slot, select-all for the visible items and a
 * batch bar that appears while something is selected. Below 768px the filter control and the
 * `filters` slot move into a 「筛选」 bottom drawer.
 */
const props = withDefaults(defineProps<{
  title: string
  count: number
  filterOptions: Array<{ label: string, value: string }>
  /** ids currently visible (select-all acts on these) */
  visibleIds: number[]
  /** localStorage key suffix for the view mode */
  storageKey: string
  /** hide the 卡片/表格 toggle */
  hideViewToggle?: boolean
  searchPlaceholder?: string
}>(), { hideViewToggle: false, searchPlaceholder: '搜索' })

const view = defineModel<ListView>('view', { required: true })
const filter = defineModel<string>('filter', { required: true })
const selected = defineModel<number[]>('selected', { required: true })
/** search text; the search box shows only when the parent binds v-model:query */
const query = defineModel<string | undefined>('query', { default: undefined })

const mobile = useMediaQuery('(max-width: 767px)')
const drawerOpen = ref(false)
const activeFilterLabel = computed(() => props.filterOptions.find(o => o.value === filter.value)?.label)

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
      <a-segmented v-if="!hideViewToggle && !mobile" v-model:value="view" :options="viewOptions" size="small" />
      <a-segmented v-if="!mobile" v-model:value="filter" :options="filterOptions" size="small" />
      <a-input
        v-if="query !== undefined"
        v-model:value="query"
        allow-clear
        size="small"
        :placeholder="searchPlaceholder"
        class="sy-lt-search"
        :aria-label="searchPlaceholder"
      >
        <template #prefix>
          <SearchOutlined class="color-ant-text-tertiary" />
        </template>
      </a-input>
      <!-- desktop: extra filters sit in the same row (it wraps by itself when it runs out of room) -->
      <slot v-if="!mobile" name="filters" />
      <a-button v-if="mobile" size="small" @click="drawerOpen = true">
        <template #icon>
          <FilterOutlined />
        </template>
        筛选<span v-if="filter !== 'all' && activeFilterLabel" class="sy-lt-active">· {{ activeFilterLabel }}</span>
      </a-button>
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
    <a-drawer v-if="mobile" v-model:open="drawerOpen" title="筛选" placement="bottom" size="auto" root-class="sy-sheet">
      <div class="flex flex-col gap-4">
        <a-segmented v-model:value="filter" :options="filterOptions" block />
        <slot name="filters" />
      </div>
      <template #footer>
        <a-button type="primary" block @click="drawerOpen = false">
          完成
        </a-button>
      </template>
    </a-drawer>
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
  font-size: 16px;
  font-weight: 600;
  color: var(--sy-fg);
}
.sy-lt-count {
  font-family: var(--sy-font-mono);
  font-size: 14px;
  color: var(--sy-muted);
}
.sy-lt-search {
  width: 200px;
  max-width: 100%;
}
.sy-lt-active {
  margin-inline-start: 4px;
  color: var(--sy-accent);
}
.sy-lt-batch {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px 10px;
  padding: 6px 8px 6px 14px;
  background: var(--sy-accent-soft);
  color: var(--sy-accent);
  border-radius: var(--sy-radius-md);
}
.sy-lt-sep {
  width: 1px;
  height: 16px;
  background: currentColor;
  opacity: 0.3;
}
</style>
