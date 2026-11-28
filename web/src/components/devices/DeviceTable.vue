<script setup lang="ts">
import type { TableProps } from 'antdv-next'
import type { Device } from '@/api/types'
import { DeleteOutlined } from '@antdv-next/icons'
import OutboundTag from '@/components/common/OutboundTag.vue'

defineProps<{ devices: Device[], loading: boolean, busyId: number | null }>()
const emit = defineEmits<{
  toggle: [device: Device, enabled: boolean]
  remove: [device: Device]
}>()

const columns: TableProps<Device>['columns'] = [
  { title: '设备', key: 'name' },
  { title: '接入方式', key: 'access', width: 110 },
  { title: '用户名', key: 'username' },
  { title: '默认出口', key: 'defaultOutbound' },
  { title: '规则', key: 'rules', width: 80 },
  { title: '启用', key: 'enabled', width: 80 },
  { title: '', key: 'actions', width: 60, align: 'right' },
]
</script>

<template>
  <a-table :columns="columns" :data-source="devices" :loading="loading" row-key="id" :pagination="false" :scroll="{ x: 760 }">
    <template #bodyCell="{ column, record }">
      <template v-if="column.key === 'name'">
        <router-link :to="{ name: 'device', params: { id: record.id } }" class="font-500">
          {{ record.name }}
        </router-link>
        <div v-if="record.note" class="text-[12px] color-ant-text-tertiary truncate max-w-[260px]">
          {{ record.note }}
        </div>
      </template>
      <template v-else-if="column.key === 'access'">
        <a-tag :bordered="false">
          {{ record.access === 'http' ? 'HTTP' : 'SOCKS5' }}
        </a-tag>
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
        <a-switch
          size="small"
          :checked="record.enabled"
          :loading="busyId === record.id"
          :aria-label="`启用 ${record.name}`"
          @change="(v: unknown) => emit('toggle', record, !!v)"
        />
      </template>
      <template v-else-if="column.key === 'actions'">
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
