<script setup lang="ts">
import type { Device, DiscoveredClient, GatewaySettings, GatewayUnknownPolicy, OutboundRef } from '@/api/types'
import { storeToRefs } from 'pinia'
import { computed, onMounted, reactive, ref, shallowRef, watch } from 'vue'
import { useRouter } from 'vue-router'
import CopyField from '@/components/common/CopyField.vue'
import OutboundSelect from '@/components/common/OutboundSelect.vue'
import AddDeviceWizard from '@/components/devices/AddDeviceWizard.vue'
import DiscoveredClients from '@/components/gateway/DiscoveredClients.vue'
import GatewayGuide from '@/components/gateway/GatewayGuide.vue'
import PreflightList from '@/components/gateway/PreflightList.vue'
import { useDevicesStore } from '@/stores/devices'
import { useGatewayStore } from '@/stores/gateway'
import { useOnboardingStore } from '@/stores/onboarding'
import { useStatusStore } from '@/stores/status'
import { feedback } from '@/utils/feedback'
import { gatewayStatusText, parseLanCidrs } from '@/utils/gateway'

const gateway = useGatewayStore()
const { settings, preflight, checking, saving, status, serverIp, unsupportedOs, supported } = storeToRefs(gateway)
const devicesStore = useDevicesStore()
const router = useRouter()

onMounted(() => {
  void gateway.loadSettings()
  void gateway.runPreflight()
  void devicesStore.ensure()
  void useOnboardingStore().loadAddresses()
  void useStatusStore().load()
})

const enabled = computed(() => settings.value?.enabled ?? false)
const state = computed(() => gatewayStatusText(status.value ?? (settings.value ? { enabled: settings.value.enabled, active: false, error: '' } : null)))
const toggling = ref(false)

async function toggle(v: boolean) {
  toggling.value = true
  try {
    const res = await gateway.setEnabled(v)
    if (v && res.apply.gateway?.active)
      feedback.message.success('旁路由已开启')
    else if (!v)
      feedback.message.success('旁路由已关闭，设备的网关请改回主路由')
    if (v && res.apply.gateway?.active)
      useOnboardingStore().setMode('gateway')
  }
  catch {}
  finally {
    toggling.value = false
  }
}

// ---- policy + advanced form (saved together; the switch saves on its own) ----
interface FormModel {
  unknownPolicy: GatewayUnknownPolicy
  unknownOutbound: OutboundRef | undefined
  lanCidrs: string[]
  lanInterface: string
  remoteDns: string
  tunAddress: string
}
const draft = reactive<FormModel>({ unknownPolicy: 'allow', unknownOutbound: 'direct', lanCidrs: [], lanInterface: '', remoteDns: '', tunAddress: '' })
const original = ref('')
function fill(s: GatewaySettings) {
  Object.assign(draft, {
    unknownPolicy: s.unknownPolicy,
    unknownOutbound: s.unknownOutbound,
    lanCidrs: [...(s.lanCidrs ?? [])],
    lanInterface: s.lanInterface,
    remoteDns: s.remoteDns,
    tunAddress: s.tunAddress,
  })
  original.value = JSON.stringify(draft)
}
watch(settings, (s) => {
  // keep unsaved edits when only the switch changed
  if (s && (!original.value || JSON.stringify(draft) === original.value))
    fill(s)
}, { immediate: true })
const dirty = computed(() => !!original.value && JSON.stringify(draft) !== original.value)

const advOpen = ref(false)
const CIDR_SEP = [',', '，', ' ']
const DNS_EXTRA = '走节点的域名用它解析（经节点发出），防止 DNS 污染。支持 1.1.1.1、tcp://、tls://、https:// 开头的地址'
const cidrErrors = shallowRef<string[]>([])
function onCidrs(v: unknown) {
  const r = parseLanCidrs((v as string[]) ?? [])
  // invalid entries never reach the draft, so they only inform (they don't block 保存)
  cidrErrors.value = r.errors.map(e => `${e}（未添加）`)
  draft.lanCidrs = r.cidrs
}
const detectedCidrs = computed(() => preflight.value?.lanCidrs?.join('、') || status.value?.lanCidrs?.join('、') || '')
const detectedIface = computed(() => preflight.value?.lanInterface || status.value?.lanInterface || '')
const cidrExtra = computed(() => `只有这些网段里的陌生设备会按上面的策略处理、出现在「发现的设备」里。留空 = 自动${detectedCidrs.value ? `（当前：${detectedCidrs.value}）` : ''}。`)
const cidrPlaceholder = computed(() => detectedCidrs.value ? `自动：${detectedCidrs.value}` : '例如 192.168.1.0/24')
const ifaceExtra = computed(() => `留空 = 自动${detectedIface.value ? `（当前：${detectedIface.value}）` : ''}`)

async function saveForm() {
  if (!settings.value)
    return
  try {
    await gateway.save({
      ...settings.value,
      unknownPolicy: draft.unknownPolicy,
      unknownOutbound: draft.unknownOutbound ?? 'direct',
      lanCidrs: draft.lanCidrs,
      lanInterface: draft.lanInterface.trim(),
      remoteDns: draft.remoteDns.trim(),
      tunAddress: draft.tunAddress.trim(),
    })
    if (settings.value)
      fill(settings.value)
    feedback.message.success('旁路由设置已保存')
  }
  catch {}
}
function resetForm() {
  if (settings.value)
    fill(settings.value)
  cidrErrors.value = []
}

// ---- discovered → wizard ----
const wizardOpen = ref(false)
const wizardClient = shallowRef<DiscoveredClient | null>(null)
function customize(c: DiscoveredClient) {
  wizardClient.value = c
  wizardOpen.value = true
}
function onAdded(d: Device) {
  devicesStore.upsert(d)
}
function onWizardCreated(d: Device) {
  devicesStore.upsert(d)
}
</script>

<template>
  <div class="page-head">
    <h2 class="page-title">
      旁路由
    </h2>
    <span class="page-sub">设备只要把网关和 DNS 指向本服务器，就会自动识别并分流，设备上不用装任何东西</span>
  </div>

  <a-result v-if="!supported" status="info" title="当前服务器版本不支持旁路由" sub-title="请升级 Switchyard 到 v0.5 或更新版本。" />
  <div v-else class="grid gap-4 grid-cols-1 xl:grid-cols-[minmax(0,1fr)_440px]">
    <div class="grid gap-4 content-start min-w-0">
      <a-card variant="borderless">
        <div class="flex flex-wrap items-start gap-4">
          <div class="min-w-0 flex-1">
            <div class="flex items-center gap-2 flex-wrap">
              <span class="text-[16px] font-600">旁路由模式</span>
              <a-tag :color="state.tone === 'ok' ? 'success' : state.tone === 'warn' ? 'warning' : 'default'" :bordered="false" class="m-0!">
                {{ state.tone === 'warn' ? '未生效' : state.text }}
              </a-tag>
            </div>
            <div class="text-[13px] color-ant-text-secondary mt-1 leading-relaxed">
              开启后，本服务器会接管把网关指向它的设备的流量：认识的设备按它自己的规则走，不认识的设备按下面的「陌生设备」策略处理。代理账号（SOCKS5/HTTP）方式不受影响，两种可以同时用。
            </div>
          </div>
          <a-switch
            :checked="enabled"
            :loading="toggling || (!settings && gateway.loading)"
            :disabled="!settings"
            checked-children="开"
            un-checked-children="关"
            aria-label="旁路由模式"
            @change="(v: unknown) => toggle(!!v)"
          />
        </div>
        <a-alert v-if="unsupportedOs" type="error" show-icon class="mt-3">
          <template #title>
            这台服务器不是 Linux，不能当旁路由
          </template>
          <template #description>
            旁路由需要 Linux 主机（物理机、虚拟机或 Docker 的 host 网络模式）。macOS / Windows 上的 Docker Desktop 也不行。你仍可以使用代理账号方式接入设备。
          </template>
        </a-alert>
        <a-alert v-else-if="enabled && status && !status.active" type="warning" show-icon class="mt-3">
          <template #title>
            旁路由已开启，但还没生效（代理模式正常）
          </template>
          <template #description>
            <div class="break-all">
              {{ status.error || '主机检查有未通过的项目，按右侧提示修复后点「重新检查」，再把开关关掉重新打开。' }}
            </div>
          </template>
        </a-alert>
        <div class="mt-4 grid gap-1.5 sm:max-w-[420px]">
          <div class="text-[12.5px] color-ant-text-tertiary">
            设备的网关和 DNS 都填这个地址：
          </div>
          <CopyField v-if="serverIp" label="服务器 IP" :value="serverIp" />
          <span v-else class="text-[13px] color-ant-warning">还没检测到局域网 IP</span>
        </div>
      </a-card>

      <a-card title="陌生设备怎么处理" variant="borderless">
        <a-form layout="vertical" :model="draft" @submit.prevent>
          <a-form-item label="网关指向本服务器、但还没添加成设备的局域网设备" class="mb-3">
            <a-radio-group v-model:value="draft.unknownPolicy" class="grid! gap-2">
              <a-radio value="allow">
                <span class="font-500">允许上网</span>
                <span class="text-[12.5px] color-ant-text-tertiary ml-1">先按全局规则，其余走下面选的出口</span>
              </a-radio>
              <a-radio value="block">
                <span class="font-500">禁止上网</span>
                <span class="text-[12.5px] color-ant-text-tertiary ml-1">只有添加过的设备能上网（DNS 仍会应答）</span>
              </a-radio>
            </a-radio-group>
          </a-form-item>
          <a-form-item v-if="draft.unknownPolicy === 'allow'" label="陌生设备的出口" extra="一般选「直连」，等确认设备后再给它单独选节点。" class="mb-3">
            <OutboundSelect v-model:value="draft.unknownOutbound" class="w-full sm:max-w-[360px]" />
          </a-form-item>

          <a-button type="link" size="small" class="px-0!" :aria-expanded="advOpen" @click="advOpen = !advOpen">
            {{ advOpen ? '收起高级设置' : '高级设置（一般不用改）' }}
          </a-button>
          <div v-if="advOpen" class="mt-2">
              <a-form-item label="局域网网段" :extra="cidrExtra">
                <a-select
                  :value="draft.lanCidrs"
                  mode="tags"
                  :open="false"
                  :token-separators="CIDR_SEP"
                  class="w-full mono"
                  :placeholder="cidrPlaceholder"
                  aria-label="局域网网段"
                  @update:value="onCidrs"
                />
                <div v-for="msg in cidrErrors" :key="msg" class="text-[12.5px] color-ant-error mt-1">
                  {{ msg }}
                </div>
              </a-form-item>
              <div class="grid gap-x-4 grid-cols-1 sm:grid-cols-2">
                <a-form-item label="局域网网卡" :extra="ifaceExtra">
                  <a-input v-model:value="draft.lanInterface" class="mono" :placeholder="detectedIface || 'eth0'" :maxlength="15" />
                </a-form-item>
                <a-form-item label="防污染 DNS" :extra="DNS_EXTRA">
                  <a-input v-model:value="draft.remoteDns" class="mono" placeholder="tcp://1.1.1.1" />
                </a-form-item>
                <a-form-item label="虚拟网卡地址" extra="不能和局域网重叠，默认 198.18.0.1/30" class="mb-0">
                  <a-input v-model:value="draft.tunAddress" class="mono" placeholder="198.18.0.1/30" />
                </a-form-item>
              </div>
          </div>

          <div class="flex flex-wrap gap-2 mt-4">
            <a-button type="primary" :disabled="!dirty" :loading="saving && !toggling" @click="saveForm">
              保存
            </a-button>
            <a-button :disabled="!dirty" @click="resetForm">
              撤销修改
            </a-button>
          </div>
        </a-form>
      </a-card>

      <DiscoveredClients :devices="devicesStore.devices" @added="onAdded" @customize="customize" />
    </div>

    <div class="grid gap-4 content-start min-w-0">
      <PreflightList :preflight="preflight" :checking="checking" @recheck="gateway.runPreflight()" />
      <a-card title="已添加的旁路由设备" variant="borderless" size="small">
        <div v-if="!devicesStore.devices.some(d => (d.sourceIps?.length ?? 0) + (d.sourceMacs?.length ?? 0) > 0)" class="text-[13px] color-ant-text-tertiary">
          还没有。到「设备」页点「添加设备」，选「旁路由」。
          <a-button type="link" size="small" class="px-0!" @click="router.push({ name: 'devices', query: { add: '1' } })">
            添加设备
          </a-button>
        </div>
        <ul v-else class="m-0 pl-0 list-none grid gap-1.5 text-[13px]">
          <li v-for="d in devicesStore.devices.filter(x => (x.sourceIps?.length ?? 0) + (x.sourceMacs?.length ?? 0) > 0)" :key="d.id" class="flex flex-wrap gap-x-2 items-baseline">
            <RouterLink :to="{ name: 'device', params: { id: d.id } }" class="font-500">
              {{ d.name }}
            </RouterLink>
            <span class="mono text-[12px] color-ant-text-tertiary break-all">{{ [...(d.sourceIps ?? []), ...(d.sourceMacs ?? [])].join('、') }}</span>
            <a-tag v-if="!d.enabled" :bordered="false" class="m-0!">
              已停用
            </a-tag>
          </li>
        </ul>
      </a-card>
    </div>

    <GatewayGuide class="xl:col-span-2" scope="lan" title="怎么让设备走旁路由" />
  </div>

  <AddDeviceWizard v-model:open="wizardOpen" :client="wizardClient" @created="onWizardCreated" />
</template>
