<script setup lang="ts">
import type { StatusResponse } from '@/api/types'
import { computed } from 'vue'
import CopyField from '@/components/common/CopyField.vue'
import { isLoopbackListen } from '@/utils/device'
import { hostPort } from '@/utils/format'

const props = defineProps<{ status: StatusResponse }>()

const endpoint = computed(() => {
  const p = props.status.proxy
  return hostPort(p.publicHost || p.listen, p.port)
})
</script>

<template>
  <div class="grid gap-4 grid-cols-1 sm:grid-cols-2 lg:grid-cols-[1fr_1fr_1.6fr]">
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
  </div>
</template>
