<script setup lang="ts">
import type { TableProps } from 'antdv-next'
import type { ConnRow } from '@/api/types'
import { computed } from 'vue'
import ConnDeviceName from '@/components/connections/ConnDeviceName.vue'
import ConnHoldNote from '@/components/connections/ConnHoldNote.vue'
import ConnRoute from '@/components/connections/ConnRoute.vue'
import { usePageHold } from '@/composables/usePageHold'
import { agoText, clockText, bytesText, connTarget, connTargetTip, durationText, exactTime, netLabel, ruleView } from '@/utils/connections'

/**
 * v0.32 已结束 (desktop): connections that ended, newest first, with their last known totals.
 * The end time is relative (「12 秒前」), the exact time in its tooltip. Fits a 1024 px window
 * with the sider folded (≈ 900 px); from page 2 on the rows hold still (new ones come on top).
 */
const props = withDefaults(defineProps<{ rows: ConnRow[], now: number, holdKey?: string, live?: boolean, offsetMin?: number }>(), { live: true })
// a saved day (live false): no hold, no pages (rows only grow by 加载更多), the clock time
const hold = usePageHold(() => props.rows, () => props.holdKey ?? '', () => props.live)

type Column = NonNullable<TableProps<ConnRow>['columns']>[number] & { key: string, width?: number }
const TARGET_MIN = 160
const columns: Column[] = [
  { title: '结束', key: 'end', width: 84 },
  { title: '设备', key: 'device', width: 104, ellipsis: true },
  { title: '目标', key: 'target' },
  { title: '规则', key: 'rule', width: 128, ellipsis: true },
  { title: '线路', key: 'route', width: 168 },
  { title: '时长', key: 'duration', width: 76, align: 'right' },
  { title: '已下载', key: 'down', width: 84, align: 'right' },
  { title: '已上传', key: 'up', width: 84, align: 'right' },
]
const scrollX = columns.reduce((n, c) => n + (c.width ?? 0), TARGET_MIN)
const pagination = computed(() => (props.live ? { current: hold.page.value, pageSize: 50, hideOnSinglePage: true, showSizeChanger: false, size: 'small' as const } : false as const))
function onChange(p: { current?: number } | undefined) {
  hold.setPage(p?.current ?? 1)
}
</script>

<template>
  <div class="sy-ct-wrap">
    <ConnHoldNote v-if="hold.holding.value" :page="hold.page.value" @back="hold.setPage(1)" />
    <a-table
      :columns="columns"
      :data-source="hold.shown.value"
      :row-key="(r: ConnRow) => r.seq ?? r.id"
      :pagination="pagination"
      :scroll="{ x: scrollX }"
      table-layout="fixed"
      size="small"
      class="sy-ct"
      @change="onChange"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'end'">
          <a-tooltip :title="`开始 ${exactTime(record.start)}，结束 ${exactTime(record.end)}`" placement="topLeft">
            <span class="sy-num sy-ct-muted" tabindex="0">{{ live ? agoText(record.end, now) : clockText(record.end, offsetMin) }}</span>
          </a-tooltip>
        </template>
        <template v-else-if="column.key === 'device'">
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
            <span class="sy-ct-muted" tabindex="0">{{ ruleView(record).text }}</span>
          </a-tooltip>
        </template>
        <template v-else-if="column.key === 'route'">
          <ConnRoute :route="record.route" />
        </template>
        <template v-else-if="column.key === 'duration'">
          <span class="sy-num sy-ct-muted">{{ durationText(record.durationSec) }}</span>
        </template>
        <template v-else-if="column.key === 'down' || column.key === 'up'">
          <span class="sy-num" :class="{ 'sy-ct-idle': !record[column.key] }">{{ bytesText(record[column.key]) }}</span>
        </template>
      </template>
    </a-table>
  </div>
</template>

<style scoped>
.sy-ct-wrap { min-width: 0; }
.sy-ct-target {
  display: flex;
  align-items: baseline;
  gap: 6px;
  min-width: 0;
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
/* 0 B: muted, not faint (faint is below AA in the dark theme) */
.sy-ct-idle { color: var(--sy-muted); }
.sy-ct-muted { color: var(--sy-muted); }
.sy-ct :deep(td.ant-table-cell) { white-space: nowrap; }
</style>
