<script setup lang="ts">
import type { Device } from '@/api/types'
import { EditOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import CopyField from '@/components/common/CopyField.vue'
import TrafficWatch from '@/components/gateway/TrafficWatch.vue'
import { useGatewayStore } from '@/stores/gateway'
import { GATEWAY_TIPS } from '@/utils/gateway'

/** 旁路由接入: which IP / MAC identify this device, and what to set on it. */
const props = defineProps<{ device: Device }>()
const emit = defineEmits<{ edit: [] }>()

const gateway = useGatewayStore()
const ips = computed(() => props.device.sourceIps ?? [])
const macs = computed(() => props.device.sourceMacs ?? [])
const gatewayOnly = computed(() => props.device.access === 'gateway')

function scrollToGuide() {
  document.getElementById(gatewayOnly.value ? 'connect' : 'gateway-guide')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
}
</script>

<template>
  <a-card :title="gatewayOnly ? '接入方式：旁路由' : '旁路由识别'" variant="borderless">
    <template #extra>
      <a-button size="small" type="text" @click="emit('edit')">
        <template #icon>
          <EditOutlined />
        </template>
        修改 IP / MAC
      </a-button>
    </template>
    <div class="text-[12.5px] color-ant-text-tertiary mb-2 leading-relaxed">
      <template v-if="gatewayOnly">
        这台设备不需要账号密码：只要它的网关和 DNS 指向本服务器，下面这些地址发出的流量就按它的规则分流。
      </template>
      <template v-else>
        除了代理账号，这台设备经旁路由过来的流量（按下面的地址识别）也会按同样的规则分流。
      </template>
    </div>
    <dl class="sy-ids">
      <div>
        <dt>IP 地址</dt>
        <dd>
          <span v-for="ip in ips" :key="ip" class="sy-chip mono">{{ ip }}</span>
          <span v-if="!ips.length" class="color-ant-text-tertiary text-[13px]">未填写</span>
        </dd>
      </div>
      <div>
        <dt>MAC 地址</dt>
        <dd>
          <span v-for="m in macs" :key="m" class="sy-chip mono">{{ m }}</span>
          <span v-if="!macs.length" class="color-ant-text-tertiary text-[13px]">未填写（可选）</span>
        </dd>
      </div>
    </dl>
    <a-divider class="my-3!" />
    <div class="grid gap-1.5">
      <div class="text-[12.5px] color-ant-text-tertiary">
        在这台设备上设置：
      </div>
      <template v-if="gateway.serverIp">
        <CopyField label="网关" :value="gateway.serverIp" />
        <CopyField label="DNS" :value="gateway.serverIp" />
      </template>
      <span v-else class="text-[13px] color-ant-warning">还没检测到服务器的局域网 IP，见「旁路由」页。</span>
    </div>
    <TrafficWatch :username="device.username" class="mt-3" />
    <div v-if="ips.length && !macs.length" class="text-[12px] color-ant-text-tertiary mt-2 leading-relaxed">
      {{ GATEWAY_TIPS.reservation }}
    </div>
    <a-button type="link" size="small" class="px-0! mt-1 h-auto! whitespace-normal! text-left" @click="scrollToGuide">
      不知道怎么改网关？看分系统的教程 ↓
    </a-button>
  </a-card>
</template>

<style scoped>
.sy-ids {
  display: grid;
  gap: 8px;
  margin: 0;
}
.sy-ids dt {
  font-size: 12px;
  color: var(--sy-faint);
  margin-bottom: 2px;
}
.sy-ids dd {
  margin: 0;
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}
</style>
