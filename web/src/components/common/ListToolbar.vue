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
  /** all items: given (a filter or search narrows the list), the count reads 「1 / 5」 */
  total?: number
  /** `count`: shown after the label in faint tabular figures (「可用 17」) */
  filterOptions: Array<{ label: string, value: string, count?: number }>
  /** ids currently visible (select-all acts on these) */
  visibleIds: number[]
  /** localStorage key suffix for the view mode */
  storageKey: string
  /** hide the 卡片/表格 toggle */
  hideViewToggle?: boolean
  searchPlaceholder?: string
  /** keep the room of 「total / total」 for the count, so filtering or typing a search does not
   *  move the controls after it (「节点 25」 → 「节点 3 / 25」) */
  reserveCount?: boolean
  /** v0.32: false = no 全选 (lists without selection, e.g. 连接) */
  selectable?: boolean
}>(), { hideViewToggle: false, searchPlaceholder: '搜索', reserveCount: false, selectable: true })

const view = defineModel<ListView>('view', { required: true })
const filter = defineModel<string>('filter', { required: true })
const selected = defineModel<number[]>('selected', { required: true })
/** search text; the search box shows only when the parent binds v-model:query */
const query = defineModel<string | undefined>('query', { default: undefined })

const mobile = useMediaQuery('(max-width: 767px)')
const drawerOpen = ref(false)
const activeFilterLabel = computed(() => props.filterOptions.find(o => o.value === filter.value)?.label)
/** digits of the widest count: every count keeps that room, so 「全部 25」 → 「全部 0」 (a search)
 *  does not move the search box and the rest of the row */
const countDigits = computed(() => String(Math.max(props.total ?? 0, props.count, ...props.filterOptions.map(o => o.count ?? 0))).length)
/** the segmented options: a label with its count when one is given */
const segOptions = computed(() => props.filterOptions.map(o => (o.count === undefined
  ? { label: o.label, value: o.value }
  : { value: o.value, label: h('span', { class: 'sy-lt-opt', title: `${o.label} ${o.count} 个` }, [o.label, h('span', { class: 'sy-lt-n', style: `display: inline-block; min-width: ${countDigits.value}ch; margin-inline-start: 4px; font-size: 12px; font-variant-numeric: tabular-nums; text-align: start` }, String(o.count))]) })))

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
/** the widest the count gets (tabular figures: same digits = same width) */
const countRoom = computed(() => {
  const n = Math.max(props.count, props.total ?? props.count)
  return `${n} / ${n}`
})

function toggleAll(checked: boolean) {
  selected.value = checked ? [...props.visibleIds] : []
}
</script>

<template>
  <div class="sy-lt">
    <div class="sy-lt-row">
      <span class="sy-lt-title">{{ title }}<span class="sy-lt-count" :class="{ 'sy-lt-count-r': reserveCount }" :title="total !== undefined ? `显示 ${count} 个，共 ${total} 个` : undefined"><span>{{ total !== undefined ? `${count} / ${total}` : count }}</span><span v-if="reserveCount" class="sy-lt-room" aria-hidden="true">{{ countRoom }}</span></span></span>
      <a-segmented v-if="!hideViewToggle && !mobile" v-model:value="view" :options="viewOptions" size="small" />
      <a-segmented v-if="!mobile" v-model:value="filter" :options="segOptions" size="small" />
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
        v-if="selectable"
        :checked="all.checked"
        :indeterminate="all.indeterminate"
        :disabled="!visibleIds.length"
        @change="(e: any) => toggleAll(!!e.target.checked)"
      >
        全选
      </a-checkbox>
      <!-- only with an extra slot: an empty spacer wraps onto a second, empty row on a phone -->
      <template v-if="$slots.extra">
        <span class="flex-1" />
        <slot name="extra" />
      </template>
    </div>
    <a-drawer v-if="mobile" v-model:open="drawerOpen" title="筛选" placement="bottom" size="auto" root-class="sy-sheet">
      <div class="flex flex-col gap-4">
        <a-segmented v-model:value="filter" :options="segOptions" block />
        <slot name="filters" />
      </div>
      <template #footer>
        <a-button type="primary" block :auto-insert-space="false" @click="drawerOpen = false">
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
  gap: 8px;
  margin-bottom: 12px;
}
.sy-lt-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 12px;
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
  font-size: 14px;
  font-variant-numeric: tabular-nums;
  color: var(--sy-muted);
}
/* the count and an invisible 「25 / 25」 in one grid cell: the cell is as wide as the widest */
.sy-lt-count-r { display: inline-grid; }
.sy-lt-count-r > span { grid-area: 1 / 1; }
.sy-lt-room { visibility: hidden; }
.sy-lt-search {
  /* 240px fits 「搜索名称、地址、服务商」 without 「…」; it gives way (down to 120px on a phone)
     before anything after it (筛选, 全选) wraps to a second row */
  flex: 1 1 120px;
  min-width: 0;
  max-width: 240px;
}
/* 「可用 17」: the count in the body font's equal-width figures (inline: the phone drawer is
   teleported), quieter than the label (render-function nodes: no scope attribute, hence :deep) */
.sy-lt :deep(.sy-lt-n) { color: var(--sy-faint); }
.sy-lt :deep(.ant-segmented-item-selected .sy-lt-n) { color: var(--sy-muted); }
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
