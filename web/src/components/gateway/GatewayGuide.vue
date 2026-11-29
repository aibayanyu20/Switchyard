<script setup lang="ts">
import type { GuideOs, RouterBrand } from '@/utils/gateway'
import { computed, onMounted, ref } from 'vue'
import CopyField from '@/components/common/CopyField.vue'
import ConnectSnippet from '@/components/device/ConnectSnippet.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useGatewayStore } from '@/stores/gateway'
import { useOnboardingStore } from '@/stores/onboarding'
import { GATEWAY_TIPS, gatewayGuideSteps, GUIDE_OS, guessRouterIp, ROUTER_BRANDS, routerGuideSteps } from '@/utils/gateway'

/** 旁路由接入教程: point one device (or the whole LAN via the main router) at this server. */
const props = withDefaults(defineProps<{
  /** the device's current IP, used in the commands */
  clientIp?: string
  /** v0.8: accepted and ignored */
  bordered?: boolean
  title?: string
  /** start on the whole-LAN tab */
  scope?: 'device' | 'lan'
  /** v0.8: no card chrome (inside another card) */
  plain?: boolean
}>(), { bordered: false, title: '旁路由接入教程：只改网关和 DNS', scope: 'device', plain: false })

const gateway = useGatewayStore()
const onboarding = useOnboardingStore()
onMounted(() => {
  void onboarding.loadAddresses()
  void gateway.ensure()
})

const ip = computed(() => gateway.serverIp)
const scope = ref<'device' | 'lan'>(props.scope)
const os = ref<GuideOs>(guessOs())
const brand = ref<RouterBrand>('openwrt')

function guessOs(): GuideOs {
  const ua = typeof navigator !== 'undefined' ? navigator.userAgent : ''
  if (/iPhone|iPad/i.test(ua))
    return 'ios'
  if (/Android/i.test(ua))
    return 'android'
  if (/Mac OS X/i.test(ua))
    return 'macos'
  if (/Windows/i.test(ua))
    return 'windows'
  return 'windows'
}

const steps = computed(() => scope.value === 'device'
  ? gatewayGuideSteps(os.value, { serverIp: ip.value, clientIp: props.clientIp, subnet: gateway.lanSubnet })
  : routerGuideSteps(brand.value, ip.value))
const routerIp = computed(() => guessRouterIp(ip.value, gateway.lanSubnet))
</script>

<template>
  <SectionCard :title="title || undefined" :variant="plain ? 'plain' : 'default'">
    <p class="mt-0 mb-3 text-body-sm color-ant-text-secondary leading-relaxed">
      不用在设备上装任何软件。只要把设备的<b>网关（路由器）</b>和 <b>DNS</b> 都改成本服务器的地址，它的流量就会自动按规则分流。
    </p>
    <div class="sy-gw-ip">
      <template v-if="ip">
        <CopyField label="网关" :value="ip" />
        <CopyField label="DNS" :value="ip" />
        <CopyField v-if="gateway.lanSubnet" label="子网掩码" :value="gateway.lanSubnet.mask" />
      </template>
      <div v-else class="text-body-sm color-ant-warning">
        还没检测到服务器的局域网 IP。请到「旁路由」页查看主机检查，或用服务器上 ip addr 显示的内网地址。
      </div>
    </div>

    <a-radio-group v-model:value="scope" option-type="button" button-style="solid" class="mt-4 mb-3 flex! flex-wrap gap-y-1.5">
      <a-radio-button value="device">
        只改这台设备
      </a-radio-button>
      <a-radio-button value="lan">
        整个局域网
      </a-radio-button>
    </a-radio-group>

    <div v-if="scope === 'device'" class="flex flex-wrap gap-1.5 mb-3" role="tablist" aria-label="设备系统">
      <a-button
        v-for="o in GUIDE_OS"
        :key="o.key"
        size="small"
        :type="os === o.key ? 'primary' : 'default'"
        role="tab"
        :aria-selected="os === o.key"
        @click="os = o.key"
      >
        {{ o.label }}
      </a-button>
    </div>
    <template v-else>
      <div class="text-body-sm color-ant-text-tertiary mb-2 leading-relaxed">
        在主路由{{ routerIp ? `（通常是 ${routerIp}）` : '' }}的 DHCP 设置里把下发的网关和 DNS 改成 {{ ip || '服务器 IP' }}，局域网里所有设备重连后都会自动走旁路由，没加成设备的会按「陌生设备」策略处理。
      </div>
      <div class="flex flex-wrap gap-1.5 mb-3" role="tablist" aria-label="路由器品牌">
        <a-button
          v-for="b in ROUTER_BRANDS"
          :key="b.key"
          size="small"
          :type="brand === b.key ? 'primary' : 'default'"
          role="tab"
          :aria-selected="brand === b.key"
          @click="brand = b.key"
        >
          {{ b.label }}
        </a-button>
      </div>
    </template>

    <ol class="sy-gw-steps">
      <li v-for="(s, i) in steps" :key="`${scope}-${os}-${brand}-${i}`">
        <div>{{ s.text }}</div>
        <ConnectSnippet v-if="s.code" :code="s.code" class="mt-2" />
      </li>
    </ol>

    <a-alert type="info" show-icon class="mt-3">
      <template #title>
        小贴士
      </template>
      <template #description>
        <ul class="m-0 pl-4 text-body-sm leading-6">
          <li>{{ GATEWAY_TIPS.reservation }}</li>
          <li>{{ GATEWAY_TIPS.ipv6 }}</li>
          <li>{{ GATEWAY_TIPS.privateDns }}</li>
          <li>{{ GATEWAY_TIPS.rollback }}</li>
        </ul>
      </template>
    </a-alert>
  </SectionCard>
</template>

<style scoped>
.sy-gw-ip {
  display: grid;
  gap: 6px;
  padding: 10px 12px;
  border-radius: var(--sy-radius-lg);
  background: var(--sy-sunken);
}
.sy-gw-steps {
  margin: 0;
  padding-left: 20px;
  display: grid;
  gap: 10px;
  font-size: 13px;
  line-height: 1.6;
}
.sy-gw-steps :deep(pre) {
  white-space: pre-wrap;
  word-break: break-all;
}
</style>
