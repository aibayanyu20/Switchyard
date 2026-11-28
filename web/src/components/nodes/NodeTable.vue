<script setup lang="ts">
import type { TableProps } from 'antdv-next'
import type { Node } from '@/api/types'
import { BranchesOutlined, DeleteOutlined, EditOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import LatencyText from '@/components/common/LatencyText.vue'
import { formatTime, hostPort } from '@/utils/format'
import NodeTags from './NodeTags.vue'

defineProps<{ nodes: Node[], loading: boolean, busyId: number | null, testing: Set<number> }>()
const selected = defineModel<number[]>('selected', { required: true })
const emit = defineEmits<{
  edit: [node: Node]
  remove: [node: Node]
  toggle: [node: Node, enabled: boolean]
  rules: [node: Node]
}>()

const columns: TableProps<Node>['columns'] = [
  { title: '名称', key: 'name', sorter: (a, b) => a.name.localeCompare(b.name, 'zh-CN') },
  { title: '协议', key: 'protocol', width: 190 },
  { title: '服务器', key: 'server' },
  { title: '来源', key: 'source', width: 140 },
  {
    title: '延迟',
    key: 'latency',
    width: 100,
    sorter: (a, b) => lat(a) - lat(b),
  },
  { title: '启用', key: 'enabled', width: 70 },
  { title: '', key: 'actions', width: 150, align: 'right' },
]

function lat(n: Node): number {
  if (n.latencyMs === null)
    return Number.MAX_SAFE_INTEGER
  return n.latencyMs < 0 ? Number.MAX_SAFE_INTEGER - 1 : n.latencyMs
}

const rowSelection = computed<TableProps<Node>['rowSelection']>(() => ({
  selectedRowKeys: selected.value,
  onChange: (keys) => { selected.value = keys.map(Number) },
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
    :scroll="{ x: 900 }"
    size="middle"
  >
    <template #bodyCell="{ column, record }">
      <template v-if="column.key === 'name'">
        <span class="font-500" :class="{ 'color-ant-text-tertiary': !record.enabled }">{{ record.name }}</span>
      </template>
      <template v-else-if="column.key === 'protocol'">
        <NodeTags :node="record" />
      </template>
      <template v-else-if="column.key === 'server'">
        <span class="mono">{{ hostPort(record.server, record.port) }}</span>
      </template>
      <template v-else-if="column.key === 'source'">
        <span class="color-ant-text-secondary">{{ record.source || '手动添加' }}</span>
      </template>
      <template v-else-if="column.key === 'latency'">
        <a-spin v-if="testing.has(record.id)" size="small" />
        <a-tooltip v-else :title="record.latencyAt ? `测于 ${formatTime(record.latencyAt)}` : '未测速'">
          <LatencyText :ms="record.latencyMs" />
        </a-tooltip>
      </template>
      <template v-else-if="column.key === 'enabled'">
        <a-switch size="small" :checked="record.enabled" :loading="busyId === record.id" :aria-label="`启用 ${record.name}`" @change="(v: unknown) => emit('toggle', record, !!v)" />
      </template>
      <template v-else-if="column.key === 'actions'">
        <a-tooltip :title="record.rules?.length ? `节点规则（${record.rules.length} 条）` : '节点规则'">
          <a-button type="text" size="small" aria-label="节点规则" @click="emit('rules', record)">
            <template #icon>
              <BranchesOutlined />
            </template>
            <span v-if="record.rules?.length" class="text-[12px]">{{ record.rules.length }}</span>
          </a-button>
        </a-tooltip>
        <a-button type="text" size="small" aria-label="编辑" @click="emit('edit', record)">
          <template #icon>
            <EditOutlined />
          </template>
        </a-button>
        <a-popconfirm :title="`删除节点「${record.name}」？`" ok-text="删除" :ok-button-props="{ danger: true }" @confirm="emit('remove', record)">
          <a-button type="text" danger size="small" aria-label="删除">
            <template #icon>
              <DeleteOutlined />
            </template>
          </a-button>
        </a-popconfirm>
      </template>
    </template>
  </a-table>
</template>
