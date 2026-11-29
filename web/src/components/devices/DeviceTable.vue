<script setup lang="ts">
import type { TableProps } from 'antdv-next'
import type { Device, DeviceActivity } from '@/api/types'
import { DeleteOutlined, EditOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import OutboundTag from '@/components/common/OutboundTag.vue'
import { useGlobalRulesStore } from '@/stores/globalRules'
import { useNodesStore } from '@/stores/nodes'
import { checkText, deviceCardState } from '@/utils/cards'
import { accessLabel, identifiersText } from '@/utils/gateway'
import { inheritedCounts, inheritedTitle, ruleCountWithInherited } from '@/utils/layers'

const props = withDefaults(defineProps<{
  devices: Device[]
  loading: boolean
  busyId: number | null
  activityOf?: (username: string) => DeviceActivity | undefined
  activityAvailable?: boolean
}>(), { activityAvailable: false })
const selected = defineModel<number[]>('selected', { default: () => [] })
const emit = defineEmits<{
  toggle: [device: Device, enabled: boolean]
  remove: [device: Device]
  edit: [device: Device]
}>()

const nodesStore = useNodesStore()
const globalStore = useGlobalRulesStore()
void globalStore.ensure()
const inheritedOf = (d: Device) => inheritedCounts(d, nodesStore.nodes, globalStore.rules)

const columns: TableProps<Device>['columns'] = [
  { title: '设备', key: 'name' },
  { title: '状态', key: 'state', width: 100 },
  { title: '接入方式', key: 'access', width: 110 },
  { title: '用户名 / 识别地址', key: 'username' },
  { title: '默认出口', key: 'defaultOutbound' },
  { title: '规则', key: 'rules', width: 130 },
  { title: '上次检测', key: 'check' },
  { title: '启用', key: 'enabled', width: 70 },
  { title: '', key: 'actions', width: 90, align: 'right' },
]

const BADGE = { ok: 'success', warn: 'warning', bad: 'error', off: 'default' } as const

function state(d: Device) {
  return deviceCardState(d, props.activityOf?.(d.username), props.activityAvailable)
}

const rowSelection = computed<TableProps<Device>['rowSelection']>(() => ({
  selectedRowKeys: selected.value,
  onChange: (keys) => { selected.value = keys.map(Number) },
}))
</script>

<template>
  <a-table :columns="columns" :data-source="devices" :loading="loading" row-key="id" :row-selection="rowSelection" :pagination="false" :scroll="{ x: 980 }">
    <template #bodyCell="{ column, record }">
      <template v-if="column.key === 'name'">
        <router-link :to="{ name: 'device', params: { id: record.id } }" class="font-500">
          {{ record.name }}
        </router-link>
        <div v-if="record.note" class="text-[12px] color-ant-text-tertiary truncate max-w-[260px]">
          {{ record.note }}
        </div>
      </template>
      <template v-else-if="column.key === 'state'">
        <a-badge :status="BADGE[state(record).status]" :text="state(record).pill" />
      </template>
      <template v-else-if="column.key === 'access'">
        <a-tag :bordered="false" :color="record.access === 'gateway' ? 'blue' : undefined">
          {{ accessLabel(record.access) }}
        </a-tag>
      </template>
      <template v-else-if="column.key === 'username'">
        <span v-if="record.access !== 'gateway'" class="mono">{{ record.username }}</span>
        <div v-if="identifiersText(record)" class="mono text-[12px] color-ant-text-tertiary truncate max-w-[240px]" :title="[...(record.sourceIps ?? []), ...(record.sourceMacs ?? [])].join('、')">
          {{ identifiersText(record) }}
        </div>
      </template>
      <template v-else-if="column.key === 'defaultOutbound'">
        <OutboundTag :value="record.defaultOutbound" />
      </template>
      <template v-else-if="column.key === 'rules'">
        <span class="color-ant-text-secondary whitespace-nowrap" :title="inheritedTitle(inheritedOf(record)) ? `继承：${inheritedTitle(inheritedOf(record))}` : undefined">{{ ruleCountWithInherited(record.rules?.length ?? 0, inheritedOf(record)) }}</span>
      </template>
      <template v-else-if="column.key === 'check'">
        <span v-if="record.lastCheck" class="mono truncate inline-block max-w-[240px] align-middle" :class="record.lastCheck.ok ? 'lat-good' : 'lat-bad'" :title="checkText(record.lastCheck)">
          {{ checkText(record.lastCheck) }}
        </span>
        <span v-else class="color-ant-text-tertiary">未检测</span>
      </template>
      <template v-else-if="column.key === 'enabled'">
        <a-switch
          size="small"
          :checked="record.enabled"
          :loading="busyId === record.id"
          :aria-label="`启用 ${record.name}`"
          @change="(v: unknown) => emit('toggle', record, !!v)"
        />
      </template>
      <template v-else-if="column.key === 'actions'">
        <a-button type="text" size="small" aria-label="编辑" @click="emit('edit', record)">
          <template #icon>
            <EditOutlined />
          </template>
        </a-button>
        <a-popconfirm :title="`删除设备「${record.name}」？`" description="该设备将无法再连接代理。" ok-text="删除" :ok-button-props="{ danger: true }" @confirm="emit('remove', record)">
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
