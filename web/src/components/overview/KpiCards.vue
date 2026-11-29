<script setup lang="ts">
import type { StatusResponse } from '@/api/types'
import { computed } from 'vue'
import CopyField from '@/components/common/CopyField.vue'
import { isLoopbackListen } from '@/utils/device'
import { hostPort } from '@/utils/format'
import { gatewayStatusText } from '@/utils/gateway'

const props = defineProps<{ status: StatusResponse }>()

const gw = computed(() => props.status.gateway)
const gwState = computed(() => gatewayStatusText(gw.value))

const endpoint = computed(() => {
  const p = props.status.proxy
  return hostPort(p.publicHost || p.listen, p.port)
})
</script>

<template>
  <div class="grid gap-4 grid-cols-1 sm:grid-cols-2" :class="gw ? 'xl:grid-cols-[1fr_1fr_1.4fr_1.4fr]' : 'lg:grid-cols-[1fr_1fr_1.6fr]'">
    <a-card variant="borderless" size="small">
      <a-statistic title="启用设备" :value="status.counts.devicesEnabled">
        <template #suffix>
          <span class="text-sm color-ant-text-tertiary">/ {{ status.counts.devices }}</span>
        </template>
      </a-statistic>
    </a-card>
    <a-card variant="borderless" size="small">
      <a-statistic title="启用节点" :value="status.counts.nodesEnabled">
        <template #suffix>
          <span class="text-sm color-ant-text-tertiary">/ {{ status.counts.nodes }}</span>
        </template>
      </a-statistic>
    </a-card>
    <a-card variant="borderless" size="small">
      <div class="text-[14px] color-ant-text-tertiary mb-2">
        代理入口（SOCKS5 + HTTP）
      </div>
      <CopyField label="地址" :value="endpoint" />
      <div v-if="isLoopbackListen(status.proxy.listen)" class="text-[12px] color-ant-error mt-1">
        代理只监听本机（{{ status.proxy.listen }}），VM 和其他电脑都连不上。请把“监听地址”改成 0.0.0.0。<RouterLink to="/system">
          去修改
        </RouterLink>
      </div>
      <div v-else-if="!status.proxy.publicHost" class="text-[12px] color-ant-warning mt-1">
        还没设置服务器地址，设备可能连不上。<RouterLink to="/system">
          去设置
        </RouterLink>
      </div>
    </a-card>
    <a-card v-if="gw" variant="borderless" size="small">
      <div class="text-[14px] color-ant-text-tertiary mb-2 flex items-center gap-2">
        旁路由
        <span :class="gwState.tone === 'ok' ? 'lat-good' : gwState.tone === 'warn' ? 'lat-fair' : 'lat-none'" class="text-[12.5px] font-500">
          ● {{ gwState.tone === 'warn' ? '未生效' : gwState.text }}
        </span>
      </div>
      <template v-if="gw.active && gw.serverIp">
        <CopyField label="网关/DNS" :value="gw.serverIp" />
        <div class="text-[12px] color-ant-text-tertiary mt-1">
          设备把网关和 DNS 改成这个地址就会自动分流
        </div>
      </template>
      <div v-else-if="gw.enabled" class="text-[12px] color-ant-warning leading-relaxed break-all">
        {{ gw.error || '主机检查未通过' }}
        <RouterLink :to="{ name: 'gateway' }">
          查看
        </RouterLink>
      </div>
      <div v-else class="text-[12.5px] color-ant-text-secondary leading-relaxed">
        开启后，设备不用装任何东西，改个网关就能分流。<RouterLink :to="{ name: 'gateway' }">
          去开启
        </RouterLink>
      </div>
    </a-card>
  </div>
</template>
