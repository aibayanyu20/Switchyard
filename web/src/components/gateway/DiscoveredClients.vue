<script setup lang="ts">
import type { Device, DiscoveredClient } from '@/api/types'
import { PlusOutlined, RadarChartOutlined } from '@antdv-next/icons'
import { computed, onMounted } from 'vue'
import { devicesApi } from '@/api'
import { useGatewayClients } from '@/composables/useGatewayClients'
import { useNow } from '@/composables/useNow'
import { useGatewayStore } from '@/stores/gateway'
import { useNodesStore } from '@/stores/nodes'
import { useStatusStore } from '@/stores/status'
import { formatTime } from '@/utils/format'
import { relativeTime } from '@/utils/cards'
import { feedback } from '@/utils/feedback'
import { discoveredDeviceInput, discoveredName, formatBytes, unclaimedClients } from '@/utils/gateway'

/** 发现的设备: LAN clients whose traffic goes through 旁路由 but that are not a device yet. */
const props = withDefaults(defineProps<{
  devices?: readonly Pick<Device, 'sourceIps' | 'sourceMacs'>[]
  /** hide the whole card when there is nothing to show */
  hideWhenEmpty?: boolean
  limit?: number
  bordered?: boolean
}>(), { devices: () => [], hideWhenEmpty: false, limit: 0, bordered: false })
const emit = defineEmits<{ added: [device: Device], customize: [client: DiscoveredClient] }>()

const gateway = useGatewayStore()
const nodesStore = useNodesStore()
const { active, clients, dismiss, refresh } = useGatewayClients(10_000)
const now = useNow(15_000)
onMounted(() => void gateway.ensure())

const list = computed(() => {
  const xs = unclaimedClients(clients.value, props.devices)
  return props.limit > 0 ? xs.slice(0, props.limit) : xs
})
const more = computed(() => props.limit > 0 ? Math.max(0, unclaimedClients(clients.value, props.devices).length - props.limit) : 0)
const visible = computed(() => !props.hideWhenEmpty || list.value.length > 0)
const outbound = computed(() => gateway.settings?.unknownOutbound ?? 'direct')
const outboundText = computed(() => nodesStore.label(outbound.value))

const adding = new Set<string>()
async function add(c: DiscoveredClient) {
  if (adding.has(c.ip))
    return
  adding.add(c.ip)
  try {
    const res = await devicesApi.create(discoveredDeviceInput(c, outbound.value))
    feedback.message.success(`已添加「${res.device.name}」`)
    void useStatusStore().load()
    emit('added', res.device)
    void refresh()
  }
  catch {}
  finally {
    adding.delete(c.ip)
  }
}
</script>

<template>
  <a-card v-if="visible" :variant="bordered ? 'outlined' : 'borderless'" :styles="{ body: { paddingTop: 8 } }">
    <template #title>
      <div class="flex items-center gap-2">
        <RadarChartOutlined class="color-ant-text-tertiary" />
        <span>发现的设备</span>
        <a-tag v-if="list.length" :bordered="false" color="blue" class="m-0!">
          {{ list.length + more }}
        </a-tag>
      </div>
    </template>
    <template #extra>
      <RouterLink :to="{ name: 'gateway' }" class="text-[13px]">
        旁路由设置
      </RouterLink>
    </template>
    <div class="text-[12.5px] color-ant-text-tertiary mb-2 leading-relaxed">
      这些设备的网关已经指向本服务器，但还没有添加成设备，目前按「陌生设备」策略上网。添加后就能单独给它们设置出口和规则。
    </div>
    <div v-if="!active" class="text-[13px] color-ant-text-secondary py-3">
      旁路由没有在运行，暂时发现不了设备。<RouterLink :to="{ name: 'gateway' }">
        去开启
      </RouterLink>
    </div>
    <div v-else-if="!list.length" class="text-[13px] color-ant-text-tertiary py-3">
      暂时没有发现新设备。把某台设备的网关和 DNS 改成本服务器后，它会出现在这里。
    </div>
    <ul v-else class="sy-dc-list">
      <li v-for="c in list" :key="c.ip" class="sy-dc-row">
        <div class="min-w-0 flex-1">
          <div class="flex flex-wrap items-baseline gap-x-2">
            <span class="mono font-500">{{ c.ip }}</span>
            <span v-if="c.hostname" class="text-[13px]">{{ c.hostname }}</span>
          </div>
          <div class="text-[12px] color-ant-text-tertiary flex flex-wrap gap-x-2">
            <span v-if="c.mac" class="mono">{{ c.mac }}</span>
            <span :title="formatTime(c.lastSeen)">{{ c.connections ? `当前 ${c.connections} 个连接` : `${relativeTime(c.lastSeen, now) || '刚刚'}活跃` }}</span>
            <span>↑{{ formatBytes(c.upload) }} ↓{{ formatBytes(c.download) }}</span>
          </div>
        </div>
        <div class="flex items-center gap-1 flex-none">
          <a-popconfirm
            :title="`添加「${discoveredName(c)}」为设备？`"
            :description="`按 IP ${c.ip}${c.mac ? ' 和 MAC' : ''} 识别，默认出口：${outboundText}。之后可以在设备详情里改名、改出口和规则。`"
            ok-text="添加"
            @confirm="add(c)"
          >
            <a-button size="small" type="primary">
              <template #icon>
                <PlusOutlined />
              </template>
              一键添加
            </a-button>
          </a-popconfirm>
          <a-dropdown
            :menu="{ items: [{ key: 'custom', label: '用向导添加（选出口和规则）' }, { key: 'dismiss', label: '忽略' }] }"
            :trigger="['click']"
            @menu-click="(e: { key: string | number }) => e.key === 'custom' ? emit('customize', c) : dismiss(c.ip)"
          >
            <a-button size="small" type="text" aria-label="更多操作">
              ···
            </a-button>
          </a-dropdown>
        </div>
      </li>
    </ul>
    <div v-if="more" class="text-[12.5px] color-ant-text-tertiary mt-2">
      还有 {{ more }} 台，<RouterLink :to="{ name: 'gateway' }">
        查看全部
      </RouterLink>
    </div>
  </a-card>
</template>

<style scoped>
.sy-dc-list {
  list-style: none;
  margin: 0;
  padding: 0;
}
.sy-dc-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 12px;
  padding: 10px 0;
  border-top: 1px solid var(--sy-line);
}
.sy-dc-row:first-child {
  border-top: none;
}
</style>
