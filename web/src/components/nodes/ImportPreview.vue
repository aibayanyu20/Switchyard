<script setup lang="ts">
import type { TableProps } from 'antdv-next'
import type { LineError, Node, SubscriptionInfo } from '@/api/types'
import { computed } from 'vue'
import { hostPort } from '@/utils/format'
import { protocolCounts, usageSummary } from './nodeUtils'
import NodeTags from './NodeTags.vue'

const props = defineProps<{
  nodes: Node[]
  errors: LineError[]
  subscription?: SubscriptionInfo
}>()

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
  { title: '协议', key: 'protocol', width: 170 },
  { title: '服务器', key: 'server' },
]
</script>

<template>
  <div class="grid gap-3">
    <div class="flex flex-wrap items-center gap-2 text-[13px]">
      <span>找到 <b>{{ nodes.length }}</b> 个节点</span>
      <a-tag v-for="c in counts" :key="c.protocol" :bordered="false" class="mono m-0!">
        {{ c.protocol }} × {{ c.count }}
      </a-tag>
      <span v-if="errors.length" class="color-ant-error">，{{ errors.length }} 行无法识别（会跳过）</span>
    </div>

    <div v-if="usage" class="sy-usage">
      <template v-if="usage.hasTraffic">
        <div class="flex items-center justify-between text-[12.5px]">
          <span class="color-ant-text-secondary">流量</span>
          <span>已用 <b>{{ usage.usedText }}</b> / 总量 {{ usage.totalText }}</span>
        </div>
        <a-progress v-if="usage.total > 0" :percent="usage.percent" :status="usageStatus" size="small" />
      </template>
      <div v-else class="text-[12.5px] color-ant-text-tertiary">
        这个订阅没有提供流量信息。
      </div>
      <div v-if="usage.expireText" class="text-[12.5px]">
        <span class="color-ant-text-secondary">到期日期</span>
        <span class="ml-2">{{ usage.expireText }}</span>
        <span v-if="usage.expired" class="ml-2 color-ant-error">已过期，节点可能用不了</span>
        <span v-else-if="usage.daysLeft !== null && usage.daysLeft <= 7" class="ml-2 color-ant-warning">还剩 {{ usage.daysLeft }} 天，记得续费</span>
        <span v-else-if="usage.daysLeft !== null" class="ml-2 color-ant-text-tertiary">还剩 {{ usage.daysLeft }} 天</span>
      </div>
    </div>

    <a-alert v-if="!nodes.length" type="warning" show-icon title="没有找到可用的节点" description="请确认内容是节点分享链接（vless:// trojan:// 等）或机场提供的订阅内容。" />

    <a-table v-else :columns="columns" :data-source="rows" row-key="rowKey" size="small" :pagination="{ pageSize: 20, hideOnSinglePage: true }">
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'protocol'">
          <NodeTags :node="record" />
        </template>
        <template v-else-if="column.key === 'server'">
          <span class="mono">{{ hostPort(record.server, record.port) }}</span>
        </template>
      </template>
    </a-table>

    <a-alert v-if="errors.length" type="error" show-icon title="以下行无法识别，导入时会跳过">
      <template #description>
        <ul class="m-0 pl-4 grid gap-1 max-h-[240px] overflow-auto">
          <li v-for="e in errors" :key="e.line">
            第 {{ e.line }} 行：{{ e.error }}
            <div class="mono text-[11.5px] color-ant-text-tertiary break-all">
              {{ e.input }}
            </div>
          </li>
        </ul>
      </template>
    </a-alert>
  </div>
</template>

<style scoped>
.sy-usage {
  display: grid;
  gap: 6px;
  padding: 10px 12px;
  border: 1px solid var(--sy-line);
  border-radius: 8px;
  background: var(--sy-sunken);
}
</style>
