<script setup lang="ts">
import type { TableProps } from 'antdv-next'
import type { Device } from '@/api/types'
import OutboundTag from '@/components/common/OutboundTag.vue'
import { useDeviceActivity } from '@/composables/useDeviceActivity'
import { useGlobalRulesStore } from '@/stores/globalRules'
import { useNodesStore } from '@/stores/nodes'
import { deviceCardState } from '@/utils/cards'
import { accessLabel, identifiersText } from '@/utils/gateway'
import { inheritedCounts, inheritedTitle, ruleCountWithInherited } from '@/utils/layers'

defineProps<{ devices: Device[], loading: boolean }>()

const nodesStore = useNodesStore()
const globalStore = useGlobalRulesStore()
void globalStore.ensure()
const inheritedOf = (d: Device) => inheritedCounts(d, nodesStore.nodes, globalStore.rules)

const columns: TableProps<Device>['columns'] = [
  { title: '设备', key: 'name', dataIndex: 'name' },
  { title: '接入', key: 'username', dataIndex: 'username' },
  { title: '默认出口', key: 'defaultOutbound' },
  { title: '规则', key: 'rules', width: 130 },
  { title: '状态', key: 'enabled', width: 90 },
]

const activity = useDeviceActivity(10_000)
const BADGE = { ok: 'success', warn: 'warning', bad: 'error', off: 'default' } as const
function state(d: Device) {
  return deviceCardState(d, activity.of(d.username), activity.available.value)
}
</script>

<template>
  <a-card title="设备" variant="borderless" :styles="{ body: { padding: 0 } }">
    <template #extra>
      <router-link :to="{ name: 'devices' }">
        管理
      </router-link>
    </template>
    <a-table :columns="columns" :data-source="devices" :loading="loading" row-key="id" :pagination="false" size="middle" :scroll="{ x: 640 }">
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'name'">
          <router-link :to="{ name: 'device', params: { id: record.id } }" class="font-500">
            {{ record.name }}
          </router-link>
        </template>
        <template v-else-if="column.key === 'username'">
          <span class="text-[12.5px] color-ant-text-secondary mr-1.5">{{ accessLabel(record.access) }}</span>
          <span class="mono text-[12.5px]">{{ record.access === 'gateway' ? identifiersText(record, 1) : record.username }}</span>
        </template>
        <template v-else-if="column.key === 'defaultOutbound'">
          <OutboundTag :value="record.defaultOutbound" />
        </template>
        <template v-else-if="column.key === 'rules'">
          <span class="color-ant-text-secondary whitespace-nowrap" :title="inheritedTitle(inheritedOf(record)) ? `继承：${inheritedTitle(inheritedOf(record))}` : undefined">{{ ruleCountWithInherited(record.rules?.length ?? 0, inheritedOf(record)) }}</span>
        </template>
        <template v-else-if="column.key === 'enabled'">
          <a-badge :status="BADGE[state(record).status]" :text="state(record).pill" />
        </template>
      </template>
    </a-table>
  </a-card>
</template>
