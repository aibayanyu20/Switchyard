<script setup lang="ts">
import type { ApplyResult, Device } from '@/api/types'
import { computed, ref } from 'vue'
import ConnectGuide from '@/components/device/ConnectGuide.vue'
import DeviceCheck from '@/components/device/DeviceCheck.vue'
import GatewayGuide from '@/components/gateway/GatewayGuide.vue'
import TrafficWatch from '@/components/gateway/TrafficWatch.vue'
import ApplyResultInline from '@/components/ui/ApplyResultInline.vue'
import { useGatewayStore } from '@/stores/gateway'
import { parseSourceIp } from '@/utils/gateway'

/** 添加设备 ③「连接并检测」: did the config apply → how to connect this device → 检测连接. */
const props = defineProps<{
  device: Device
  apply: ApplyResult | null
  applying: boolean
}>()
const emit = defineEmits<{ retry: [], proxyAll: [] }>()

const gateway = useGatewayStore()
const isGateway = computed(() => props.device.access === 'gateway')
/** never send the user on while the config did not apply */
const applyFailed = computed(() => !!props.apply && (!props.apply.ok || props.apply.status !== 'applied'))
const gwOff = computed(() => isGateway.value && !!gateway.status && !gateway.status.enabled)
const enabling = ref(false)
async function enableGateway() {
  enabling.value = true
  try {
    await gateway.setEnabled(true)
  }
  catch {}
  finally {
    enabling.value = false
  }
}

const clientIp = computed(() => {
  for (const s of props.device.sourceIps ?? []) {
    const p = parseSourceIp(s)
    if (!('error' in p) && !p.prefix && p.family === 'ipv4')
      return p.value
  }
  return undefined
})
</script>

<template>
  <div class="sy-stack">
    <p class="text-body sy-wc-lead">
      设备「{{ device.name }}」已创建。
      <template v-if="!applyFailed">
        <template v-if="isGateway">
          最后一步：把它的<b>网关</b>和 <b>DNS</b> 都改成 <code class="mono">{{ gateway.serverIp || '服务器 IP' }}</code>。
        </template>
        <template v-else>
          最后一步：按下面的步骤在设备上填好代理，然后点「检测连接」。
        </template>
      </template>
    </p>

    <ApplyResultInline :result="apply" :busy="applying" @retry="emit('retry')" @proxy-all="emit('proxyAll')" />

    <template v-if="!applyFailed && !applying">
      <template v-if="isGateway">
        <a-alert v-if="gwOff" type="warning" show-icon>
          <template #title>
            旁路由还没开启，开启后这台设备才能用
          </template>
          <template #action>
            <a-button size="small" type="primary" :loading="enabling" @click="enableGateway">
              开启旁路由
            </a-button>
          </template>
        </a-alert>
        <TrafficWatch :username="device.username" />
        <GatewayGuide :client-ip="clientIp" title="怎么改网关" />
      </template>
      <template v-else>
        <ConnectGuide :device="device" compact />
      </template>
      <DeviceCheck :device-id="device.id" :gateway="isGateway" />
    </template>
  </div>
</template>

<style scoped>
.sy-wc-lead {
  margin: 0;
  color: var(--sy-muted);
}
.sy-wc-lead b {
  color: var(--sy-fg);
}
</style>
