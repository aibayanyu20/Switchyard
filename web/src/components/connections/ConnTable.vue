<script setup lang="ts">
import type { TableProps } from 'antdv-next'
import type { ConnRow, ConnSortKey } from '@/api/types'
import type { SortOrder } from '@/utils/connections'
import { computed, ref } from 'vue'
import ConnDeviceName from '@/components/connections/ConnDeviceName.vue'
import ConnHoldNote from '@/components/connections/ConnHoldNote.vue'
import ConnRoute from '@/components/connections/ConnRoute.vue'
import { useElementWidth } from '@/composables/useElementWidth'
import { usePageHold } from '@/composables/usePageHold'
import { bytesText, connTarget, connTargetTip, durationText, netLabel, rateText, ruleView } from '@/utils/connections'

/**
 * v0.32 正在连接 as a table (desktop): one dense line per live connection. The rows arrive sorted
 * (sortConns: stable, ties by start time); the headers only show and change the sort. A rate of
 * null (the first poll that saw the connection) is 「—」. 断开 asks nothing: the row goes at the
 * next refresh (dimmed until then). The columns follow the table's own width: 已下载 / 已上传 only
 * when there is room, 断开 always pinned on the right (never scrolled away). From page 2 on the rows
 * hold still (usePageHold).
 */
const props = defineProps<{
  rows: ConnRow[]
  sortKey: ConnSortKey
  sortOrder: SortOrder
  closing: Set<string>
  /** another filter: back to page 1 */
  holdKey?: string
}>()
const emit = defineEmits<{
  sort: [key: ConnSortKey | null, order: SortOrder | null]
  close: [row: ConnRow]
}>()

const wrap = ref<HTMLElement | null>(null)
const width = useElementWidth(wrap)
const hold = usePageHold(() => props.rows, () => `${props.holdKey ?? ''}|${props.sortKey}|${props.sortOrder}`)

type Column = NonNullable<TableProps<ConnRow>['columns']>[number] & { key: string, width?: number }
const SORTABLE: Record<string, ConnSortKey> = { downRate: 'downRate', upRate: 'upRate', down: 'down', up: 'up', duration: 'duration' }
/** the 目标 column gets the rest, at least this */
const TARGET_MIN = 180
/** 已下载 / 已上传 need this much table width */
const TOTALS_MIN = 1100
const columns = computed<Column[]>(() => {
  const s = (key: string) => (SORTABLE[key]
    ? { sorter: true, sortDirections: ['descend', 'ascend'] as SortOrder[], sortOrder: props.sortKey === SORTABLE[key] ? props.sortOrder : null, showSorterTooltip: false }
    : {})
  const wide = !width.value || width.value >= TOTALS_MIN
  return [
    { title: '设备', key: 'device', width: 104, ellipsis: true },
    { title: '目标', key: 'target' },
    { title: '规则', key: 'rule', width: 128, ellipsis: true },
    { title: '线路', key: 'route', width: 168 },
    { title: '↓ 速度', key: 'downRate', width: 88, align: 'right', ...s('downRate') },
    { title: '↑ 速度', key: 'upRate', width: 88, align: 'right', ...s('upRate') },
    ...(wide
      ? [
          { title: '已下载', key: 'down', width: 84, align: 'right', ...s('down') },
          { title: '已上传', key: 'up', width: 84, align: 'right', ...s('up') },
        ] as Column[]
      : []),
    { title: '时长', key: 'duration', width: 80, align: 'right', ...s('duration') },
    { title: '操作', key: 'action', width: 56, align: 'right', fixed: 'right' },
  ]
})
/** sideways scrolling only when even the narrowest 目标 does not fit */
const scrollX = computed(() => columns.value.reduce((n, c) => n + (c.width ?? 0), TARGET_MIN))

function onChange(p: { current?: number } | undefined, _f: unknown, sorter: unknown, extra?: { action?: string }) {
  if (extra?.action === 'paginate') {
    hold.setPage(p?.current ?? 1)
    return
  }
  const one = (Array.isArray(sorter) ? sorter[0] : sorter) as { columnKey?: string, order?: SortOrder | null } | undefined
  const key = one?.columnKey ? SORTABLE[one.columnKey] ?? null : null
  emit('sort', one?.order ? key : null, one?.order ?? null)
}

const pagination = computed(() => ({ current: hold.page.value, pageSize: 50, hideOnSinglePage: true, showSizeChanger: false, size: 'small' as const }))
</script>

<template>
  <div ref="wrap" class="sy-ct-wrap">
    <ConnHoldNote v-if="hold.holding.value" :page="hold.page.value" @back="hold.setPage(1)" />
    <a-table
      :columns="columns"
      :data-source="hold.shown.value"
      row-key="id"
      :row-class-name="(r: ConnRow) => (closing.has(r.id) ? 'sy-ct-closing' : '')"
      :pagination="pagination"
      :scroll="{ x: scrollX }"
      table-layout="fixed"
      size="small"
      class="sy-ct"
      @change="onChange"
    >
      <template #headerCell="{ column }">
        <span v-if="column.key === 'action'" class="sr-only">操作</span>
      </template>
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'device'">
          <ConnDeviceName :device="record.device" :source-ip="record.sourceIp" :path="record.path" />
        </template>
        <template v-else-if="column.key === 'target'">
          <a-tooltip :title="connTargetTip(record)" placement="topLeft">
            <span class="sy-ct-target" tabindex="0">
              <span class="sy-ct-host">{{ connTarget(record) }}</span>
              <span v-if="record.network" class="sy-ct-net">{{ netLabel(record.network) }}</span>
            </span>
          </a-tooltip>
        </template>
        <template v-else-if="column.key === 'rule'">
          <a-tooltip :title="ruleView(record).tip" placement="topLeft">
            <span class="sy-ct-rule" tabindex="0">{{ ruleView(record).text }}</span>
          </a-tooltip>
        </template>
        <template v-else-if="column.key === 'route'">
          <ConnRoute :route="record.route" />
        </template>
        <template v-else-if="column.key === 'downRate' || column.key === 'upRate'">
          <span class="sy-num" :class="{ 'sy-ct-idle': !record[column.key] }">{{ rateText(record[column.key]) }}</span>
        </template>
        <template v-else-if="column.key === 'down' || column.key === 'up'">
          <span class="sy-num" :class="{ 'sy-ct-idle': !record[column.key] }">{{ bytesText(record[column.key]) }}</span>
        </template>
        <template v-else-if="column.key === 'duration'">
          <span class="sy-num sy-ct-muted">{{ durationText(record.durationSec) }}</span>
        </template>
        <template v-else-if="column.key === 'action'">
          <a-button type="link" size="small" class="px-0!" :loading="closing.has(record.id)" :aria-label="`断开 ${connTarget(record)}`" @click="emit('close', record)">
            断开
          </a-button>
        </template>
      </template>
    </a-table>
  </div>
</template>

<style scoped>
.sy-ct-wrap { min-width: 0; }
.sy-ct :deep(.sy-ct-closing) > td { opacity: .45; }
.sy-ct-target {
  display: flex;
  align-items: baseline;
  gap: 6px;
  min-width: 0;
  border-radius: var(--sy-radius-sm);
}
.sy-ct-host {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--sy-fg);
}
.sy-ct-net {
  flex: none;
  font-size: 11px;
  line-height: 16px;
  color: var(--sy-faint);
}
.sy-ct-rule {
  color: var(--sy-muted);
  border-radius: var(--sy-radius-sm);
}
/* idle values (0 B/s, 0 B): muted, not faint — faint is below AA on the sorted column's tint */
.sy-ct-idle { color: var(--sy-muted); }
.sy-ct-muted { color: var(--sy-muted); }
.sy-ct :deep(td.ant-table-cell) { white-space: nowrap; }
</style>
