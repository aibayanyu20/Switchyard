<script setup lang="ts">
import type { TableProps } from 'antdv-next'
import type { Device } from '@/api/types'
import OutboundTag from '@/components/common/OutboundTag.vue'

defineProps<{ devices: Device[], loading: boolean }>()

const columns: TableProps<Device>['columns'] = [
  { title: '设备', key: 'name', dataIndex: 'name' },
  { title: '用户名', key: 'username', dataIndex: 'username' },
  { title: '默认出口', key: 'defaultOutbound' },
  { title: '规则', key: 'rules', width: 80 },
  { title: '状态', key: 'enabled', width: 90 },
]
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
          <span class="mono">{{ record.username }}</span>
        </template>
        <template v-else-if="column.key === 'defaultOutbound'">
          <OutboundTag :value="record.defaultOutbound" />
        </template>
        <template v-else-if="column.key === 'rules'">
          <span class="color-ant-text-secondary">{{ record.rules?.length ?? 0 }} 条</span>
        </template>
        <template v-else-if="column.key === 'enabled'">
          <a-badge :status="record.enabled ? 'success' : 'default'" :text="record.enabled ? '启用' : '停用'" />
        </template>
      </template>
    </a-table>
  </a-card>
</template>
