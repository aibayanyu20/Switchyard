<script setup lang="ts">
import type { DiscoveredClient } from '@/api/types'
import type { Basics } from '@/components/onboarding/onboarding'
import { ApartmentOutlined, CheckOutlined, KeyOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import IdentifierInput from '@/components/gateway/IdentifierInput.vue'
import { useGatewayClients } from '@/composables/useGatewayClients'
import { useNow } from '@/composables/useNow'
import { useDevicesStore } from '@/stores/devices'
import { useGatewayStore } from '@/stores/gateway'
import { relativeTime } from '@/utils/cards'
import { discoveredName, parseMac, unclaimedClients } from '@/utils/gateway'

/** Step 1 of the add-device wizard: 接入方式 (旁路由 vs 代理账号) and, for 旁路由, which device. */
const model = defineModel<Basics>({ required: true })
const emit = defineEmits<{ touched: [] }>()

const gateway = useGatewayStore()
const devicesStore = useDevicesStore()
void devicesStore.ensure()
const discovered = useGatewayClients(5000)
const now = useNow(15_000)

const isGateway = computed(() => model.value.access === 'gateway')
const candidates = computed(() => unclaimedClients(discovered.clients.value, devicesStore.devices).slice(0, 12))
const gwState = computed(() => gateway.status)

function choose(gw: boolean) {
  emit('touched')
  if (gw === isGateway.value)
    return
  model.value = { ...model.value, access: gw ? 'gateway' : 'socks5' }
}

function pick(c: DiscoveredClient) {
  const mac = c.mac ? parseMac(c.mac) : null
  model.value = {
    ...model.value,
    sourceIps: [c.ip],
    sourceMacs: mac && 'value' in mac ? [mac.value] : [],
    name: model.value.name.trim() ? model.value.name : discoveredName(c),
  }
}
const picked = (c: DiscoveredClient) => model.value.sourceIps.includes(c.ip)

function setIds(v: { ips: string[], macs: string[] }) {
  model.value = { ...model.value, sourceIps: v.ips, sourceMacs: v.macs }
}
</script>

<template>
  <div class="grid gap-5">
    <section>
      <div class="sy-wz-label">
        这台设备怎么接入？
      </div>
      <div class="grid gap-2 grid-cols-1 sm:grid-cols-2" role="radiogroup" aria-label="接入方式">
        <button type="button" role="radio" :aria-checked="isGateway" class="sy-acc" :class="{ 'sy-acc-on': isGateway }" @click="choose(true)">
          <div class="flex items-center gap-2 font-500">
            <ApartmentOutlined />
            旁路由
            <a-tag color="blue" :bordered="false" class="m-0!">
              推荐
            </a-tag>
            <CheckOutlined v-if="isGateway" class="ml-auto color-ant-primary" />
          </div>
          <div class="text-[12.5px] color-ant-text-tertiary leading-relaxed mt-1">
            设备上不用装任何东西，只要把它的网关和 DNS 改成本服务器（或在主路由上统一改）。适合手机、电视、游戏机、整个局域网。
          </div>
        </button>
        <button type="button" role="radio" :aria-checked="!isGateway" class="sy-acc" :class="{ 'sy-acc-on': !isGateway }" @click="choose(false)">
          <div class="flex items-center gap-2 font-500">
            <KeyOutlined />
            代理账号（SOCKS5 / HTTP）
            <CheckOutlined v-if="!isGateway" class="ml-auto color-ant-primary" />
          </div>
          <div class="text-[12.5px] color-ant-text-tertiary leading-relaxed mt-1">
            给设备一个用户名密码，在系统或软件里填代理地址。适合 VM、服务器、不在同一局域网的机器。
          </div>
        </button>
      </div>
    </section>

    <template v-if="isGateway">
      <a-alert v-if="gateway.unsupportedOs" type="error" show-icon>
        <template #title>
          这台服务器不是 Linux，不能当旁路由，建议改用「代理账号」。
        </template>
      </a-alert>
      <a-alert v-else-if="gwState && !gwState.enabled" type="info" show-icon>
        <template #title>
          旁路由模式还没开启：可以先把设备建好，最后一步会提示你一键开启。
        </template>
      </a-alert>
      <a-alert v-else-if="gwState && !gwState.active" type="warning" show-icon>
        <template #title>
          旁路由已开启但没生效：{{ gwState.error || '主机检查未通过' }}。<RouterLink :to="{ name: 'gateway' }" target="_blank">
            查看
          </RouterLink>
        </template>
      </a-alert>

      <section v-if="candidates.length">
        <div class="sy-wz-label">
          从发现的设备里选
          <span class="font-400 color-ant-text-tertiary text-[12px]">（网关已经指向本服务器的设备）</span>
        </div>
        <div class="grid gap-2 grid-cols-1 sm:grid-cols-2">
          <button v-for="c in candidates" :key="c.ip" type="button" class="sy-acc py-2!" :class="{ 'sy-acc-on': picked(c) }" @click="pick(c)">
            <div class="flex items-center gap-2">
              <span class="mono font-500">{{ c.ip }}</span>
              <span v-if="c.hostname" class="text-[12.5px] truncate">{{ c.hostname }}</span>
              <CheckOutlined v-if="picked(c)" class="ml-auto color-ant-primary" />
            </div>
            <div class="text-[12px] color-ant-text-tertiary flex flex-wrap gap-x-2">
              <span v-if="c.mac" class="mono">{{ c.mac }}</span>
              <span>{{ c.connections ? `当前 ${c.connections} 个连接` : `${relativeTime(c.lastSeen, now) || '刚刚'}活跃` }}</span>
            </div>
          </button>
        </div>
      </section>

      <section>
        <div class="sy-wz-label">
          {{ candidates.length ? '或者手动填写' : '这台设备的 IP 地址' }}
        </div>
        <div v-if="!candidates.length" class="text-[12.5px] color-ant-text-tertiary mb-2 leading-relaxed">
          不知道 IP？在设备的 Wi-Fi / 网络详情里能看到，或者去主路由的「已连接设备」列表里找。也可以先把设备的网关改好，它会自动出现在这里。
        </div>
        <IdentifierInput :ips="model.sourceIps" :macs="model.sourceMacs" required @change="setIds" />
        <div class="text-[12px] color-ant-text-tertiary mt-2 leading-relaxed">
          建议在主路由里给这台设备做「DHCP 静态分配 / IP 地址保留」，这样它的 IP 不会变。
        </div>
      </section>
    </template>
  </div>
</template>

<style scoped>
.sy-wz-label {
  font-weight: 600;
  font-size: 13.5px;
  margin-bottom: 8px;
}
.sy-acc {
  all: unset;
  box-sizing: border-box;
  display: block;
  min-width: 0;
  cursor: pointer;
  padding: 10px 12px;
  border: 1px solid var(--sy-line);
  border-radius: 8px;
  color: var(--sy-fg);
  transition: border-color 0.15s, background 0.15s;
}
.sy-acc:hover,
.sy-acc:focus-visible {
  border-color: var(--sy-accent);
}
.sy-acc:focus-visible {
  outline: 2px solid var(--sy-accent);
  outline-offset: 1px;
}
.sy-acc-on {
  border-color: var(--sy-accent);
  background: var(--sy-accent-soft);
}
</style>
