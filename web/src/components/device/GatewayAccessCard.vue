<script setup lang="ts">
import type { Device } from '@/api/types'
import { EditOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import CopyField from '@/components/common/CopyField.vue'
import TrafficWatch from '@/components/gateway/TrafficWatch.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useGatewayStore } from '@/stores/gateway'
import { GATEWAY_TIPS } from '@/utils/gateway'

/** 旁路由接入: which IP / MAC identify this device, and what to set on it. */
const props = defineProps<{ device: Device }>()
const emit = defineEmits<{ edit: [] }>()

const gateway = useGatewayStore()
const ips = computed(() => props.device.sourceIps ?? [])
const macs = computed(() => props.device.sourceMacs ?? [])
const gatewayOnly = computed(() => props.device.access === 'gateway')
</script>

<template>
  <SectionCard
    :title="gatewayOnly ? '旁路由接入' : '同时按 IP 识别'"
    :description="gatewayOnly ? '设备的网关和 DNS 指向本服务器，就按这台设备的方式上网' : '这些地址经旁路由过来的流量，也按这台设备的方式上网'"
  >
    <template #extra>
      <a-button size="small" type="text" @click="emit('edit')">
        <template #icon>
          <EditOutlined />
        </template>
        修改 IP / MAC
      </a-button>
    </template>
    <div class="sy-stack">
      <dl class="sy-ga-ids">
        <div>
          <dt class="text-caption">
            IP 地址
          </dt>
          <dd>
            <span v-for="ip in ips" :key="ip" class="sy-chip mono">{{ ip }}</span>
            <span v-if="!ips.length" class="text-body-sm sy-ga-faint">未填写</span>
          </dd>
        </div>
        <div>
          <dt class="text-caption">
            MAC 地址
          </dt>
          <dd>
            <span v-for="m in macs" :key="m" class="sy-chip mono">{{ m }}</span>
            <span v-if="!macs.length" class="text-body-sm sy-ga-faint">未填写（可选）</span>
          </dd>
        </div>
      </dl>
      <div v-if="gatewayOnly" class="sy-ga-set">
        <div class="text-body-sm sy-ga-muted">
          在这台设备上设置：
        </div>
        <template v-if="gateway.serverIp">
          <CopyField label="网关" :value="gateway.serverIp" />
          <CopyField label="DNS" :value="gateway.serverIp" />
        </template>
        <span v-else class="text-body-sm sy-ga-warn">还没检测到服务器的局域网 IP，去「旁路由」页看看。</span>
      </div>
      <TrafficWatch :username="device.username" />
      <div v-if="ips.length && !macs.length" class="text-caption sy-ga-faint">
        {{ GATEWAY_TIPS.reservation }}
      </div>
    </div>
  </SectionCard>
</template>

<style scoped>
.sy-ga-ids {
  display: grid;
  gap: 12px;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 220px), 1fr));
  margin: 0;
}
.sy-ga-ids dt {
  color: var(--sy-faint);
  margin-bottom: 4px;
}
.sy-ga-ids dd {
  margin: 0;
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}
.sy-ga-set {
  display: grid;
  gap: 8px;
}
.sy-ga-muted {
  color: var(--sy-muted);
}
.sy-ga-faint {
  color: var(--sy-faint);
}
.sy-ga-warn {
  color: var(--sy-warn);
}
</style>
