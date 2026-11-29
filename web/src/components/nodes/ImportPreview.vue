<script setup lang="ts">
import type { TableProps } from 'antdv-next'
import type { LineError, Node, SubscriptionInfo } from '@/api/types'
import { computed } from 'vue'
import AdvancedSection from '@/components/ui/AdvancedSection.vue'
import { hostPort } from '@/utils/format'
import { protocolCounts, usageSummary } from './nodeUtils'
import NodeTags from './NodeTags.vue'

/** Parsed nodes before importing: counts, subscription usage, and a checkbox per node (v-model:selected = row indexes). */
const props = defineProps<{
  nodes: Node[]
  errors: LineError[]
  subscription?: SubscriptionInfo
}>()
const selected = defineModel<number[]>('selected', { default: () => [] })

const counts = computed(() => protocolCounts(props.nodes))
const usage = computed(() => props.subscription ? usageSummary(props.subscription) : null)
const usageStatus = computed(() => {
  const u = usage.value
  if (!u)
    return 'normal'
  return u.percent >= 90 || u.expired ? 'exception' : 'normal'
})

type PreviewRow = Node & { rowKey: number }
const rows = computed<PreviewRow[]>(() => props.nodes.map((n, i) => ({ ...n, rowKey: i })))

const columns: TableProps<PreviewRow>['columns'] = [
  { title: '名称', key: 'name', dataIndex: 'name', ellipsis: true },
  { title: '协议', key: 'protocol', width: 170, responsive: ['sm'] },
  { title: '服务器', key: 'server', responsive: ['md'] },
]

const rowSelection = computed<TableProps<PreviewRow>['rowSelection']>(() => ({
  selectedRowKeys: selected.value,
  onChange: (keys) => { selected.value = keys.map(Number) },
}))
</script>

<template>
  <div class="sy-stack gap-3!">
    <div class="sy-row flex-wrap text-body-sm">
      <span>找到 <b>{{ nodes.length }}</b> 个节点<template v-if="nodes.length">，已选 <b>{{ selected.length }}</b> 个</template></span>
      <span v-for="c in counts" :key="c.protocol" class="sy-chip mono">{{ c.protocol }} × {{ c.count }}</span>
      <span v-if="errors.length" class="text-sy-warn">{{ errors.length }} 行无法识别（会跳过）</span>
    </div>

    <div v-if="usage" class="sy-usage">
      <template v-if="usage.hasTraffic">
        <div class="flex items-center justify-between text-body-sm">
          <span class="text-sy-muted">流量</span>
          <span>已用 <b>{{ usage.usedText }}</b> / 总量 {{ usage.totalText }}</span>
        </div>
        <a-progress v-if="usage.total > 0" :percent="usage.percent" :status="usageStatus" size="small" />
      </template>
      <div v-else class="text-body-sm text-sy-faint">
        这个订阅没有提供流量信息。
      </div>
      <div v-if="usage.expireText" class="text-body-sm">
        <span class="text-sy-muted">到期日期</span>
        <span class="ml-2">{{ usage.expireText }}</span>
        <span v-if="usage.expired" class="ml-2 text-sy-bad">已过期，节点可能用不了</span>
        <span v-else-if="usage.daysLeft !== null && usage.daysLeft <= 7" class="ml-2 text-sy-warn">还剩 {{ usage.daysLeft }} 天，记得续费</span>
        <span v-else-if="usage.daysLeft !== null" class="ml-2 text-sy-faint">还剩 {{ usage.daysLeft }} 天</span>
      </div>
    </div>

    <a-table
      v-if="nodes.length"
      :columns="columns"
      :data-source="rows"
      row-key="rowKey"
      size="small"
      :row-selection="rowSelection"
      :pagination="{ pageSize: 20, hideOnSinglePage: true }"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'protocol'">
          <NodeTags :node="record" />
        </template>
        <template v-else-if="column.key === 'server'">
          <span class="mono sy-break">{{ hostPort(record.server, record.port) }}</span>
        </template>
      </template>
    </a-table>

    <AdvancedSection v-if="errors.length" storage-key="import-errors" :title="`查看无法识别的 ${errors.length} 行`">
      <ul class="m-0 pl-4 grid gap-1 max-h-[240px] overflow-auto text-body-sm">
        <li v-for="e in errors" :key="e.line">
          第 {{ e.line }} 行：{{ e.error }}
          <div class="mono text-caption text-sy-faint sy-break">
            {{ e.input }}
          </div>
        </li>
      </ul>
    </AdvancedSection>
  </div>
</template>

<style scoped>
.sy-usage {
  display: grid;
  gap: 6px;
  padding: 12px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
}
</style>
