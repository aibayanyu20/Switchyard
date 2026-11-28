<script setup lang="ts">
import type { StatusResponse } from '@/api/types'
import { computed } from 'vue'
import CopyField from '@/components/common/CopyField.vue'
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
      <div v-if="!status.proxy.publicHost" class="text-[12px] color-ant-warning mt-1">
        未设置对外地址，请在「系统」中填写
      </div>
    </a-card>
  </div>
</template>
