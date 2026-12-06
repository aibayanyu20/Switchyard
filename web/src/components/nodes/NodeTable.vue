<script setup lang="ts">
import type { TableProps } from 'antdv-next'
import type { NodeGroup } from './nodeUtils'
import type { Node, NodeLiveStat } from '@/api/types'
import { BranchesOutlined, DeleteOutlined, EditOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import LatencyBadge from '@/components/ui/LatencyBadge.vue'
import { selectAllState, toggleIds } from '@/utils/cards'
import { confirm } from '@/utils/feedback'
import { formatBytes, formatRate, formatTime, hostPort } from '@/utils/format'
import { nodeRef, todayTotal } from '@/utils/traffic'
import { useRelaysStore } from '@/stores/relays'
import NodeTags from './NodeTags.vue'
import { nodeRouteChip, sourceLabel } from './nodeUtils'
import RelayBadge from './RelayBadge.vue'
import ExtSubBadge from './ExtSubBadge.vue'
import ServerBadge from './ServerBadge.vue'

const props = defineProps<{
  nodes: Node[]
  loading: boolean
  busyId: number | null
  testing: Set<number>
  advanced?: boolean
  groups?: NodeGroup<Node>[]
  /** v0.16 live per-node stats (ref → stat), pushed */
  live?: Record<string, NodeLiveStat> | null
}>()
const liveOf = (n: Node) => props.live?.[nodeRef(n.id)]
const selected = defineModel<number[]>('selected', { required: true })
const emit = defineEmits<{
  edit: [node: Node]
  remove: [node: Node]
  toggle: [node: Node, enabled: boolean]
  rules: [node: Node]
}>()

const relays = useRelaysStore()
function latencyTip(n: Node): string {
  const at = n.latencyAt ? `测于 ${formatTime(n.latencyAt)}` : '未测速'
  return n.relayId && n.latencyAt ? `${at}（经中转机 ${relays.byId(n.relayId)?.name ?? `#${n.relayId}`} 测得）` : at
}

const columns: TableProps<Node>['columns'] = [
  { title: '名称', key: 'name', sorter: (a, b) => a.name.localeCompare(b.name, 'zh-CN') },
  { title: '协议', key: 'protocol', width: 190 },
  { title: '服务器', key: 'server' },
  { title: '来源', key: 'source', width: 140 },
  {
    title: '延迟',
    key: 'latency',
    width: 110,
    sorter: (a, b) => lat(a) - lat(b),
  },
  {
    title: '实时 / 今日',
    key: 'traffic',
    width: 150,
    align: 'right',
    sorter: (a, b) => todayTotal(liveOf(a)) - todayTotal(liveOf(b)),
  },
  { title: '启用', key: 'enabled', width: 70 },
  { title: '', key: 'actions', width: 150, align: 'right' },
]

function lat(n: Node): number {
  if (n.latencyMs === null)
    return Number.MAX_SAFE_INTEGER
  return n.latencyMs < 0 ? Number.MAX_SAFE_INTEGER - 1 : n.latencyMs
}

async function askRemove(n: Node) {
  if (await confirm({ title: `删除节点「${n.name}」？`, content: '删除后不能恢复。', okText: '删除', danger: true }))
    emit('remove', n)
}

const rowSelection = computed<TableProps<Node>['rowSelection']>(() => ({
  selectedRowKeys: selected.value,
  onChange: (keys) => { selected.value = keys.map(Number) },
  // 按分组勾选: the header checkbox menu toggles a whole group (only with 2+ groups)
  selections: (props.groups?.length ?? 0) > 1
    ? props.groups!.map((g) => {
        const ids = g.nodes.map(n => n.id)
        const all = selectAllState(ids, selected.value).checked
        return {
          key: `group:${g.source}`,
          text: `${all ? '取消选择' : '选择'}「${g.label}」（${ids.length} 个）`,
          onSelect: () => { selected.value = toggleIds(selected.value, ids, !all) },
        }
      })
    : undefined,
}))
</script>

<template>
  <a-table
    :columns="columns"
    :data-source="nodes"
    :loading="loading"
    row-key="id"
    :row-selection="rowSelection"
    :pagination="{ defaultPageSize: 50, showSizeChanger: true, hideOnSinglePage: true }"
    :scroll="{ x: 1040 }"
    size="small"
    sticky
  >
    <template #bodyCell="{ column, record }">
      <template v-if="column.key === 'name'">
        <span class="font-500" :class="{ 'text-sy-faint': !record.enabled }">{{ record.name }}</span>
        <div v-if="record.serverId || record.relayId || record.extSubId" class="mt-1 flex flex-wrap gap-1">
          <ServerBadge v-if="record.serverId" :server-id="record.serverId" :server-name="record.serverName" />
          <ExtSubBadge v-if="record.extSubId" :node="record" />
          <RelayBadge v-if="record.relayId" :relay-id="record.relayId" :server="!!record.serverId" />
          <a-tooltip v-if="record.directTwin" :title="nodeRouteChip(record)?.title">
            <a-tag color="green" :bordered="false" class="m-0!">
              直连
            </a-tag>
          </a-tooltip>
          <a-tooltip v-if="record.viaTwin" title="经额外中转的节点：只在手动选择时使用，自动选择和「整台服务器」不用它">
            <a-tag :bordered="false" class="m-0!">
              额外中转
            </a-tag>
          </a-tooltip>
        </div>
      </template>
      <template v-else-if="column.key === 'protocol'">
        <NodeTags :node="record" />
      </template>
      <template v-else-if="column.key === 'server'">
        <span class="mono">{{ hostPort(record.server, record.port) }}</span>
      </template>
      <template v-else-if="column.key === 'source'">
        <span class="text-sy-muted">{{ sourceLabel(record.source) }}</span>
      </template>
      <template v-else-if="column.key === 'latency'">
        <a-tooltip :title="latencyTip(record)">
          <span><LatencyBadge :ms="record.latencyMs" :testing="testing.has(record.id)" /></span>
        </a-tooltip>
      </template>
      <template v-else-if="column.key === 'traffic'">
        <div v-if="liveOf(record)" class="mono sy-ntb-traffic">
          <div v-if="liveOf(record)!.downRate || liveOf(record)!.upRate">
            <span class="sy-ntb-down"><span aria-hidden="true">↓</span><span class="sr-only">下载</span>{{ formatRate(liveOf(record)!.downRate) }}</span>
            <span class="sy-ntb-up"> <span aria-hidden="true">↑</span><span class="sr-only">上传</span>{{ formatRate(liveOf(record)!.upRate) }}</span>
          </div>
          <div class="text-sy-faint">
            {{ formatBytes(todayTotal(liveOf(record))) }}
          </div>
        </div>
        <span v-else class="text-sy-faint">—</span>
      </template>
      <template v-else-if="column.key === 'enabled'">
        <a-switch size="small" :checked="record.enabled" :loading="busyId === record.id" :aria-label="`启用 ${record.name}`" @change="(v: unknown) => emit('toggle', record, !!v)" />
      </template>
      <template v-else-if="column.key === 'actions'">
        <a-tooltip v-if="advanced || record.rules?.length" :title="record.rules?.length ? `本节点专属规则（${record.rules.length} 条）` : '本节点专属规则（高级）'">
          <a-button type="text" size="small" aria-label="本节点专属规则" @click="emit('rules', record)">
            <template #icon>
              <BranchesOutlined />
            </template>
            <span v-if="record.rules?.length" class="text-caption">{{ record.rules.length }}</span>
          </a-button>
        </a-tooltip>
        <a-tooltip title="编辑">
          <a-button type="text" size="small" aria-label="编辑" @click="emit('edit', record)">
            <template #icon>
              <EditOutlined />
            </template>
          </a-button>
        </a-tooltip>
        <a-tooltip :title="record.directTwin ? '直连节点：到服务器详情关掉「同时保留直连节点」' : record.viaTwin ? '经额外中转的节点：到服务器详情里去掉这条中转' : record.serverId ? '由「我的服务器」生成：请到服务器里移除对应协议' : record.extSubId ? '由外部订阅管理：订阅里去掉后会自动删除' : '删除'">
          <a-button type="text" danger size="small" aria-label="删除" :disabled="!!record.serverId || !!record.extSubId" @click="askRemove(record)">
            <template #icon>
              <DeleteOutlined />
            </template>
          </a-button>
        </a-tooltip>
      </template>
    </template>
  </a-table>
</template>

<style scoped>
.sy-ntb-traffic { font-size: 12px; line-height: 18px; white-space: nowrap; }
.sy-ntb-down { color: var(--sy-down, var(--sy-accent)); }
.sy-ntb-up { color: var(--sy-up, var(--sy-signal)); }
</style>
