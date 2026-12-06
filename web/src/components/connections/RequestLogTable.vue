<script setup lang="ts">
import type { TableProps } from 'antdv-next'
import type { RequestLogRow } from '@/api/types'
import { computed } from 'vue'
import ConnDeviceName from '@/components/connections/ConnDeviceName.vue'
import ConnHoldNote from '@/components/connections/ConnHoldNote.vue'
import ConnResult from '@/components/connections/ConnResult.vue'
import { usePageHold } from '@/composables/usePageHold'
import { agoText, clockText, connTarget, connTargetTip, exactTime, netLabel, ruleView } from '@/utils/connections'

/**
 * v0.32 请求日志 (desktop): every routed request as sing-box logs it, newest first — also the very
 * short ones the connection list never sees (without bytes). The time is relative, exact in its
 * tooltip; the result is the 线路 (走 X / 直连 / 拦截) and, when it failed, why. Fits a 1024 px
 * window; from page 2 on the rows hold still.
 */
const props = withDefaults(defineProps<{ rows: RequestLogRow[], now: number, holdKey?: string, live?: boolean, offsetMin?: number }>(), { live: true })
// a saved day (live false): no hold, no pages (rows only grow by 加载更多), the clock time
const hold = usePageHold(() => props.rows, () => props.holdKey ?? '', () => props.live)

type Column = NonNullable<TableProps<RequestLogRow>['columns']>[number] & { key: string, width?: number }
const TARGET_MIN = 220
const columns: Column[] = [
  { title: '时间', key: 'time', width: 84 },
  { title: '设备', key: 'device', width: 112, ellipsis: true },
  { title: '目标', key: 'target' },
  { title: '规则', key: 'rule', width: 160, ellipsis: true },
  { title: '结果', key: 'result', width: 260 },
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
      row-key="seq"
      :pagination="pagination"
      :scroll="{ x: scrollX }"
      table-layout="fixed"
      size="small"
      class="sy-ct"
      @change="onChange"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'time'">
          <a-tooltip :title="exactTime(record.time)" placement="topLeft">
            <span class="sy-num sy-ct-muted" tabindex="0">{{ live ? agoText(record.time, now) : clockText(record.time, offsetMin) }}</span>
          </a-tooltip>
        </template>
        <template v-else-if="column.key === 'device'">
          <ConnDeviceName :device="record.device" :source-ip="record.sourceIp" />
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
        <template v-else-if="column.key === 'result'">
          <ConnResult :row="record" />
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
.sy-ct-muted { color: var(--sy-muted); }
.sy-ct :deep(td.ant-table-cell) { white-space: nowrap; }
</style>
