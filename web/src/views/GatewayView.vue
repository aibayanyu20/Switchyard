<script setup lang="ts">
import type { Device, GatewaySettings, GatewayUnknownPolicy, OutboundRef } from '@/api/types'
import type { GatewayTab } from '@/utils/gateway'
import type { LocalDnsRow } from '@/utils/localDns'
import { ApartmentOutlined, ArrowRightOutlined, CheckOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, h, nextTick, onMounted, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import CopyField from '@/components/common/CopyField.vue'
import OutboundSelect from '@/components/common/OutboundSelect.vue'
import DiscoveredClients from '@/components/gateway/DiscoveredClients.vue'
import GatewayGuide from '@/components/gateway/GatewayGuide.vue'
import LocalDnsField from '@/components/gateway/LocalDnsField.vue'
import PreflightList from '@/components/gateway/PreflightList.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import UnsavedBar from '@/components/ui/UnsavedBar.vue'
import { useDraft } from '@/composables/useDraft'
import { useLeaveGuard } from '@/composables/useLeaveGuard'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useApplyStore } from '@/stores/apply'
import { useDevicesStore } from '@/stores/devices'
import { useGatewayStore } from '@/stores/gateway'
import { useOnboardingStore } from '@/stores/onboarding'
import { useStatusStore } from '@/stores/status'
import { useUiStore } from '@/stores/ui'
import { confirm, feedback } from '@/utils/feedback'
import { gatewayDirtyTabs, gatewayTabFrom, gatewayTabs, KILL_SWITCH_HINT, killSwitchCanRetry, killSwitchStatus, parseLanCidrs } from '@/utils/gateway'
import { localDnsProblem, localDnsRecords, localDnsRows } from '@/utils/localDns'

const gateway = useGatewayStore()
const { settings, preflight, checking, status, serverIp, unsupportedOs, supported } = storeToRefs(gateway)
const devicesStore = useDevicesStore()
const statusStore = useStatusStore()
const applyStore = useApplyStore()
const ui = useUiStore()

onMounted(() => {
  void gateway.loadSettings()
  void gateway.runPreflight()
  void devicesStore.ensure()
  void useOnboardingStore().loadAddresses()
  void statusStore.load()
})

const enabled = computed(() => settings.value?.enabled ?? false)
const active = computed(() => !!status.value?.active)
const toggling = ref(false)

async function toggle(v: boolean) {
  // turning it off is felt by every device that uses this host as its gateway: say so first
  if (!v && !(await confirm({
    title: '关闭旁路由？',
    content: gatewayDevices.value.length
      ? `网关指向这台服务器的设备（已添加 ${gatewayDevices.value.length} 台）将不再按规则分流，可能上不了网。关闭后记得把它们的网关改回主路由。`
      : '网关指向这台服务器的设备将不再按规则分流，可能上不了网。关闭后记得把它们的网关改回主路由。',
    okText: '关闭旁路由',
    danger: true,
  })))
    return
  toggling.value = true
  try {
    const res = await gateway.setEnabled(v)
    if (v && res.apply.gateway?.active) {
      feedback.message.success('旁路由已开启')
      useOnboardingStore().setMode('gateway')
    }
    else if (!v && res.apply.ok) {
      feedback.message.success('旁路由已关闭，记得把设备的网关改回主路由')
    }
  }
  catch {}
  finally {
    toggling.value = false
  }
}

// ---- 断网保护 (kill switch) ----
const killSwitchOn = computed(() => settings.value?.killSwitch !== false)
const ksStatus = computed(() => killSwitchStatus(settings.value, status.value))
const ksSaving = ref(false)
async function setKillSwitch(v: boolean) {
  if (!settings.value)
    return
  ksSaving.value = true
  try {
    await gateway.save({ ...settings.value, killSwitch: v })
    feedback.message.success(v ? '断网保护已开启' : '断网保护已关闭')
  }
  catch {}
  finally {
    ksSaving.value = false
  }
}

/** enabled but not active: re-apply (no off/on dance) */
async function retryApply() {
  try {
    await applyStore.reapply()
  }
  catch {}
  await Promise.all([statusStore.load(), gateway.runPreflight()])
  if (statusStore.status?.gateway?.active)
    feedback.message.success('旁路由已生效')
}

/** 断网保护 wanted but not active (e.g. nftables installed since): re-apply */
async function retryKillSwitch() {
  try {
    await applyStore.reapply()
  }
  catch {}
  await Promise.all([statusStore.load(), gateway.runPreflight()])
  const ks = statusStore.status?.gateway?.killSwitch
  if (ks?.active && !ks.error)
    feedback.message.success('断网保护已生效')
}

// ---- steps (v0.35: ① ② on 检测与开启, ③ ④ are ① ② of 接入设备) ----
const preflightOk = computed(() => !!preflight.value?.ok)
const gatewayDevices = computed(() => devicesStore.devices.filter(d => (d.sourceIps?.length ?? 0) + (d.sourceMacs?.length ?? 0) > 0))
const steps = computed(() => [
  { key: 'check', done: preflightOk.value },
  { key: 'enable', done: enabled.value && active.value },
  { key: 'guide', done: gatewayDevices.value.length > 0 },
  { key: 'add', done: gatewayDevices.value.length > 0 },
])

// ---- 陌生设备 + 本地解析 + 网络: one draft for three tabs (useDraft + UnsavedBar + leave guard) ----
interface FormModel {
  unknownPolicy: GatewayUnknownPolicy
  unknownOutbound: OutboundRef
  lanCidrs: string[]
  lanInterface: string
  remoteDns: string
  tunAddress: string
  /** v0.19: DNS answers IPv4 only (no IPv6 bypass) */
  dnsIpv4Only: boolean
  /** v0.34 本地解析: the rows as typed, fully empty ones already dropped */
  localDns: LocalDnsRow[]
}
function toForm(s: GatewaySettings | null): FormModel {
  return {
    unknownPolicy: s?.unknownPolicy ?? 'allow',
    unknownOutbound: s?.unknownOutbound ?? 'direct',
    lanCidrs: [...(s?.lanCidrs ?? [])],
    lanInterface: s?.lanInterface ?? '',
    remoteDns: s?.remoteDns ?? '',
    tunAddress: s?.tunAddress ?? '',
    dnsIpv4Only: s?.dnsIpv4Only === true,
    localDns: localDnsRows(s?.localDns ?? []),
  }
}

// ---- 本地解析 (v0.34): its own card (v0.35: its own tab), same draft + UnsavedBar ----
/** older servers have no localDns key: no 本地解析 tab */
const hasLocalDns = computed(() => !!settings.value && 'localDns' in settings.value)
/** a save was attempted with a problem: show every problem of the rows */
const localDnsTouched = ref(false)
const LOCAL_DNS_TIP = '只对网关和 DNS 都指向本服务器的设备有效（包括还没添加的局域网设备）。代理账号、订阅用户和开了“私人 DNS”/加密 DNS 的设备不受影响。一般几分钟内生效；不生效就断开 Wi‑Fi 重连或重启浏览器。'

const savedForm = ref<FormModel>(toForm(settings.value))
watch(settings, s => (savedForm.value = toForm(s)))

const { draft, dirty, count, saving, reset, commit } = useDraft(savedForm, async (v) => {
  if (!settings.value)
    throw new Error('无法读取旁路由设置')
  await gateway.save({
    ...settings.value,
    unknownPolicy: v.unknownPolicy,
    unknownOutbound: v.unknownOutbound || 'direct',
    lanCidrs: v.lanCidrs,
    lanInterface: v.lanInterface.trim(),
    remoteDns: v.remoteDns.trim(),
    tunAddress: v.tunAddress.trim(),
    dnsIpv4Only: v.dnsIpv4Only,
    // v0.34: only to a server that knows 本地解析 (an absent key keeps the stored records)
    ...(hasLocalDns.value ? { localDns: localDnsRecords(v.localDns) } : {}),
  })
})
useLeaveGuard(dirty)

async function saveForm() {
  if (localDnsProblem(draft.value.localDns)) {
    localDnsTouched.value = true
    feedback.message.error('本地解析有填写不对的地方，改好后再保存')
    // the save bar is on every tab: show the 本地解析 tab first, then the card
    await selectTab('dns')
    await nextTick()
    document.getElementById('gw-local-dns')?.scrollIntoView({ block: 'start', behavior: 'smooth' })
    return
  }
  try {
    await commit()
    // the draft is clean now: take the server's canonical form (本地解析 rows as stored,
    // not as typed), so a later reload of the settings does not show them as changed
    savedForm.value = toForm(settings.value)
    cidrErrors.value = []
    localDnsTouched.value = false
    feedback.message.success('旁路由设置已保存')
  }
  catch {}
}
function resetForm() {
  reset()
  cidrErrors.value = []
  localDnsTouched.value = false
}

const CIDR_SEP = [',', '，', ' ']
const cidrErrors = shallowRef<string[]>([])
function onCidrs(v: unknown) {
  const r = parseLanCidrs((v as string[]) ?? [])
  cidrErrors.value = r.errors.map(e => `${e}（格式不对，没有添加）`)
  draft.value.lanCidrs = r.cidrs
}
const detectedCidrs = computed(() => preflight.value?.lanCidrs?.join('、') || status.value?.lanCidrs?.join('、') || '')
const detectedIface = computed(() => preflight.value?.lanInterface || status.value?.lanInterface || '')
const cidrPlaceholder = computed(() => detectedCidrs.value ? `自动：${detectedCidrs.value}` : '例如 192.168.1.0/24')

// ---- tabs (v0.35): 检测与开启 | 接入设备 | 本地解析 | 网络, ?tab= ----
// One long page made every setting a scroll away (本地解析 at the very bottom). The tabs only
// switch what is shown: the draft above lives in this view, so switching never loses an edit
// and never asks; the bodies stay mounted (v-show) except the polling 发现的设备 list.
const route = useRoute()
const router = useRouter()
const mobile = useMediaQuery('(max-width: 767px)')
const showTabs = computed(() => supported.value && !unsupportedOs.value)
const tab = computed(() => gatewayTabFrom(route.query.tab, hasLocalDns.value))

/** replace (no history per tab); keeps the other query keys; the default tab has no ?tab */
function selectTab(k: string | number): Promise<unknown> {
  const t = gatewayTabFrom(String(k), hasLocalDns.value)
  if (t === tab.value)
    return Promise.resolve()
  return router.replace({ query: { ...route.query, tab: t || undefined } })
}
/**
 * 「去接入设备」 sits below the steps: jump back up to the tab's first card. v-show hides the
 * button that had focus, which drops focus to <body>; hand it to the now-selected tab so
 * keyboard and screen-reader users land on 接入设备 instead of the top of the document.
 */
async function goDevices() {
  await selectTab('devices')
  await nextTick()
  document.querySelector<HTMLElement>('.sy-gw-tabs [role="tab"][aria-selected="true"]')?.focus({ preventScroll: true })
  window.scrollTo({ top: 0, behavior: 'smooth' })
}
/** the next-step caption: with the gateway off, changing a device's gateway would cut its internet */
const nextStepHint = computed(() => {
  if (gatewayDevices.value.length)
    return `已添加 ${gatewayDevices.value.length} 台旁路由设备`
  if (!enabled.value)
    return '先完成上面两步、打开旁路由，再把设备接进来'
  return '还没有设备：把手机、电视的网关改成本服务器，再一键添加'
})

const dirtyTabs = computed(() => gatewayDirtyTabs({ ...draft.value }, { ...savedForm.value }))
const localDnsCount = computed(() => settings.value?.localDns?.length ?? 0)
/** label + 本地解析 count + a dot (with its words for screen readers) on a tab with unsaved edits */
function tabLabel(key: GatewayTab, label: string) {
  const n = key === 'dns' ? localDnsCount.value : 0
  const changed = dirtyTabs.value.has(key)
  if (!n && !changed)
    return label
  return h('span', { class: 'sy-gw-tab' }, [
    label,
    n ? h('span', { 'class': 'sy-gw-tab-count text-caption', 'aria-label': `${n} 条` }, String(n)) : null,
    changed ? h('span', { class: 'sy-gw-tab-dot', title: '有未保存的修改' }, [h('span', { class: 'sr-only' }, '（有未保存的修改）')]) : null,
  ])
}
/** a-tabs gets a non-empty key for the default tab (its overflow menu keys by it); selectTab maps it back to '' */
const START_KEY = 'start'
const tabItems = computed(() => gatewayTabs(hasLocalDns.value).map(t => ({ key: t.key || START_KEY, label: tabLabel(t.key, t.label) })))

function onAdded(d: Device) {
  devicesStore.upsert(d)
}
</script>

<template>
  <!-- v0.16: header and steps share the 880px column (the title lines up with the cards) -->
  <PageHeader title="旁路由" sub="手机、电视改一下网关就能用，设备上不用装任何东西" narrow>
    <!-- v0.35: the state on every tab (phones have no title row: beside the sub line) -->
    <template v-if="showTabs && !mobile" #title-extra>
      <StatusBadge v-if="!enabled" tone="neutral" label="未开启" />
      <StatusBadge v-else-if="active" tone="ok" label="已生效" />
      <StatusBadge v-else tone="warn" label="还没生效" />
    </template>
    <template v-if="showTabs && mobile" #primary>
      <StatusBadge v-if="!enabled" tone="neutral" label="未开启" />
      <StatusBadge v-else-if="active" tone="ok" label="已生效" />
      <StatusBadge v-else tone="warn" label="还没生效" />
    </template>
    <template v-if="showTabs" #tabs>
      <a-tabs :active-key="tab || START_KEY" :items="tabItems" class="sy-gw-tabs" @change="selectTab" />
    </template>
  </PageHeader>

  <div v-if="!supported" class="sy-narrow">
    <EmptyState framed :icon="ApartmentOutlined" tone="neutral" title="当前服务器版本不支持旁路由" description="请升级 Switchyard 到 v0.5 或更新版本。" />
  </div>

  <div v-else-if="unsupportedOs" class="sy-narrow">
    <EmptyState framed :icon="ApartmentOutlined" tone="neutral" title="这台服务器不能做旁路由" description="旁路由需要 Linux 服务器。你可以改用代理账号。">
      <template #action>
        <a-button type="primary" @click="ui.openAddDevice({ mode: 'proxy' })">
          添加代理账号设备
        </a-button>
      </template>
    </EmptyState>
  </div>

  <div v-else class="sy-narrow">
    <!-- 检测与开启 (default tab) -->
    <div v-show="tab === ''" class="sy-gw-pane">
      <ol class="sy-gw-steps" aria-label="开启旁路由的步骤">
        <!-- ① 主机检查 -->
        <li class="sy-gw-step" :class="{ 'is-done': steps[0]!.done }">
          <span class="sy-gw-num" aria-hidden="true"><CheckOutlined v-if="steps[0]!.done" /><template v-else>1</template></span>
          <PreflightList class="sy-gw-card" :preflight="preflight" :checking="checking" @recheck="gateway.runPreflight()" />
        </li>

        <!-- ② 开启旁路由 -->
        <li class="sy-gw-step" :class="{ 'is-done': steps[1]!.done }">
          <span class="sy-gw-num" aria-hidden="true"><CheckOutlined v-if="steps[1]!.done" /><template v-else>2</template></span>
          <SectionCard class="sy-gw-card" title="开启旁路由" description="开启后，网关指向本服务器的设备会自动按规则分流；代理账号不受影响">
            <template #extra>
              <a-switch
                :checked="enabled"
                :loading="toggling || (!settings && gateway.loading)"
                :disabled="!settings || (!!preflight && !preflightOk && !enabled)"
                aria-label="开启旁路由"
                @change="(v: unknown) => toggle(!!v)"
              />
            </template>
            <div class="sy-stack">
              <div class="sy-row flex-wrap">
                <StatusBadge v-if="!enabled" tone="neutral" label="未开启" />
                <StatusBadge v-else-if="active" tone="ok" label="已生效" />
                <StatusBadge v-else tone="warn" label="还没生效" />
                <span v-if="!enabled && !preflightOk && preflight" class="text-caption text-sy-faint">先通过上面的主机检查</span>
              </div>
              <a-alert v-if="enabled && status && !active" type="warning" show-icon title="旁路由还没生效">
                <template #description>
                  <div class="sy-break">
                    {{ status.error || '主机检查有没通过的项目，处理后点「重试」。代理账号方式不受影响。' }}
                  </div>
                </template>
                <template #action>
                  <a-button size="small" type="primary" :loading="applyStore.reapplying" @click="retryApply">
                    重试
                  </a-button>
                </template>
              </a-alert>
              <div class="sy-gw-ks">
                <div class="sy-gw-ks-head">
                  <div class="min-w-0">
                    <div class="font-500">
                      断网保护（推荐）
                    </div>
                    <div class="text-caption text-sy-faint">
                      {{ KILL_SWITCH_HINT }}
                    </div>
                  </div>
                  <a-switch
                    :checked="killSwitchOn"
                    :loading="ksSaving"
                    :disabled="!settings"
                    aria-label="断网保护"
                    @change="(v: unknown) => setKillSwitch(!!v)"
                  />
                </div>
                <div v-if="ksStatus.label" class="sy-row flex-wrap mt-2">
                  <StatusBadge :tone="ksStatus.tone === 'off' ? 'neutral' : ksStatus.tone" :label="ksStatus.label" />
                  <span v-if="ksStatus.detail" class="text-caption sy-break" :class="ksStatus.tone === 'warn' ? 'color-ant-warning' : 'text-sy-faint'">{{ ksStatus.detail }}</span>
                  <a-button
                    v-if="killSwitchCanRetry(ksStatus)"
                    size="small"
                    :loading="applyStore.reapplying"
                    aria-label="重试断网保护"
                    @click="retryKillSwitch"
                  >
                    重试
                  </a-button>
                </div>
              </div>
              <div v-if="serverIp" class="sy-gw-ip">
                <CopyField label="服务器 IP" :value="serverIp" />
              </div>
              <span v-else class="text-body-sm color-ant-warning">还没检测到局域网 IP</span>
            </div>
          </SectionCard>
        </li>
      </ol>

      <!-- v0.35: the next step lives on its own tab: say where -->
      <SectionCard variant="inset" class="sy-gw-next">
        <div class="sy-gw-next-row">
          <div class="min-w-0">
            <div class="font-500">
              下一步：把设备接进来
            </div>
            <div class="text-caption text-sy-faint">
              {{ nextStepHint }}
            </div>
          </div>
          <a-button :type="enabled && active && !gatewayDevices.length ? 'primary' : 'default'" icon-placement="end" @click="goDevices">
            去接入设备
            <template #icon>
              <ArrowRightOutlined />
            </template>
          </a-button>
        </div>
      </SectionCard>
    </div>

    <!-- 接入设备 -->
    <div v-show="tab === 'devices'" class="sy-gw-pane">
      <ol class="sy-gw-steps" aria-label="接入设备的步骤">
        <!-- ① 改网关 -->
        <li class="sy-gw-step" :class="{ 'is-done': steps[2]!.done }">
          <span class="sy-gw-num" aria-hidden="true"><CheckOutlined v-if="steps[2]!.done" /><template v-else>1</template></span>
          <SectionCard class="sy-gw-card" :title="serverIp ? `把设备的网关改成 ${serverIp}` : '把设备的网关改成本服务器'" description="网关和 DNS 都填这个地址，改完设备就会出现在下一步">
            <GatewayGuide plain title="" scope="device" />
          </SectionCard>
        </li>

        <!-- ② 发现 → 添加 -->
        <li class="sy-gw-step" :class="{ 'is-done': steps[3]!.done }">
          <span class="sy-gw-num" aria-hidden="true"><CheckOutlined v-if="steps[3]!.done" /><template v-else>2</template></span>
          <SectionCard class="sy-gw-card" title="看到设备出现，一键添加" description="添加后可以单独给它选节点和规则">
            <!-- it polls every 10 s: only while this tab is shown -->
            <DiscoveredClients v-if="tab === 'devices'" plain :devices="devicesStore.devices" @added="onAdded" @customize="c => ui.openAddDevice({ client: c })" />
            <div v-if="gatewayDevices.length" class="sy-gw-added">
              <div class="text-caption text-sy-faint mb-1">
                已添加的旁路由设备
              </div>
              <ul class="sy-gw-list">
                <li v-for="d in gatewayDevices" :key="d.id">
                  <RouterLink :to="{ name: 'device', params: { id: d.id } }" class="font-500">
                    {{ d.name }}
                  </RouterLink>
                  <span class="mono text-caption text-sy-faint sy-break">{{ [...(d.sourceIps ?? []), ...(d.sourceMacs ?? [])].join('、') }}</span>
                  <StatusBadge v-if="!d.enabled" tone="neutral" label="已停用" />
                </li>
              </ul>
            </div>
          </SectionCard>
        </li>
      </ol>

      <SectionCard title="陌生设备怎么处理" description="网关指向本服务器、但还没添加成设备的局域网设备">
        <a-radio-group v-model:value="draft.unknownPolicy" class="grid! gap-2">
          <a-radio value="allow">
            <span class="font-500">允许上网</span>
            <span class="text-body-sm color-ant-text-tertiary ml-1">先按分流规则，其余走下面选的出口</span>
          </a-radio>
          <a-radio value="block">
            <span class="font-500">禁止上网</span>
            <span class="text-body-sm color-ant-text-tertiary ml-1">只有添加过的设备能上网</span>
          </a-radio>
        </a-radio-group>
        <div v-if="draft.unknownPolicy === 'allow'" class="mt-4">
          <div class="font-500 mb-1">
            陌生设备的出口
          </div>
          <OutboundSelect v-model:value="draft.unknownOutbound" :warn-dead="false" class="w-full sm:max-w-[360px]" />
          <div class="text-caption text-sy-faint mt-1">
            一般选「直连」，确认是谁的设备后再单独给它选节点
          </div>
        </div>
      </SectionCard>
    </div>

    <!-- 本地解析 (v0.34; v0.35 its own tab) -->
    <div v-if="hasLocalDns" v-show="tab === 'dns'" class="sy-gw-pane">
      <SectionCard
        id="gw-local-dns"
        class="sy-gw-ldns"
        title="本地解析"
        description="在家用域名访问自己的服务（Gitea、NAS…）时，直接连它的内网 IP，不绕外网。只对网关和 DNS 都指向本服务器的设备有效。"
      >
        <template #title>
          <span class="sy-row gap-1.5">本地解析 <a-tag :bordered="false" class="m-0! text-caption px-1.5!">可选</a-tag><InfoTip :text="LOCAL_DNS_TIP" /></span>
        </template>
        <div v-if="!enabled" class="text-caption text-sy-muted mb-2">
          旁路由开启后生效
        </div>
        <LocalDnsField v-model="draft.localDns" :touched="localDnsTouched" />
      </SectionCard>
    </div>

    <!-- 网络 -->
    <div v-show="tab === 'network'" class="sy-gw-pane">
      <SectionCard title="网络" description="一般不用改，留空 = 自动检测">
        <a-form layout="vertical" :model="draft" @submit.prevent>
          <a-form-item>
            <template #label>
              <span class="sy-row">局域网网段 <InfoTip text="只有这些网段里的陌生设备会按「接入设备」里选的方式处理、出现在「发现的设备」里。" /></span>
            </template>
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
            <div v-for="msg in cidrErrors" :key="msg" class="text-caption color-ant-error mt-1">
              {{ msg }}
            </div>
          </a-form-item>
          <div class="grid gap-x-4 grid-cols-1 sm:grid-cols-2">
            <a-form-item label="局域网网卡" :extra="detectedIface ? `当前：${detectedIface}` : undefined">
              <a-input v-model:value="draft.lanInterface" class="mono" :placeholder="detectedIface || 'eth0'" :maxlength="15" />
            </a-form-item>
            <a-form-item>
              <template #label>
                <span class="sy-row">防污染 DNS <InfoTip text="走节点的网站用它解析（经节点发出），防止 DNS 污染。支持 1.1.1.1、tcp://、tls://、https:// 开头的地址。" /></span>
              </template>
              <a-input v-model:value="draft.remoteDns" class="mono" placeholder="tcp://1.1.1.1" />
            </a-form-item>
            <a-form-item label="虚拟网卡地址" extra="不能和局域网重叠，默认 198.18.0.1/30" class="mb-0">
              <a-input v-model:value="draft.tunAddress" class="mono" placeholder="198.18.0.1/30" />
            </a-form-item>
          </div>
          <a-form-item id="gw-dns-ipv4" class="mb-0 mt-4">
            <label class="sy-row cursor-pointer">
              <a-switch v-model:checked="draft.dnsIpv4Only" size="small" />
              <span class="text-body-sm">只返回 IPv4 地址（防止 IPv6 绕过）</span>
            </label>
            <div class="text-caption text-sy-faint mt-1">
              设备查 DNS 只拿到 IPv4 地址，不会用 IPv6 绕过旁路由直接上网、暴露真实 IP。纯 IPv6 的网站会打不开（很少见）
            </div>
          </a-form-item>
        </a-form>
      </SectionCard>
    </div>

    <!-- one bar for the three tabs' draft: shown on every tab while something is unsaved -->
    <UnsavedBar :count="count" :saving="saving" @undo="resetForm" @save="saveForm" />
  </div>
</template>

<style scoped>
.sy-gw-steps {
  display: grid;
  gap: 16px;
  margin: 0 0 16px;
  padding: 0;
  list-style: none;
}
.sy-gw-step {
  position: relative;
  display: grid;
  grid-template-columns: 28px minmax(0, 1fr);
  gap: 12px;
}
.sy-gw-step:not(:last-child)::before {
  content: '';
  position: absolute;
  top: 36px;
  bottom: -12px;
  left: 13px;
  width: 2px;
  border-radius: 999px;
  background: var(--sy-line);
}
.sy-gw-num {
  display: grid;
  place-items: center;
  width: 28px;
  height: 28px;
  margin-top: 18px;
  border-radius: 999px;
  border: 1.5px solid var(--sy-line-strong);
  background: var(--sy-surface);
  color: var(--sy-muted);
  font-size: 13px;
  font-weight: 600;
}
.sy-gw-step.is-done .sy-gw-num {
  border-color: var(--sy-ok);
  background: var(--sy-ok-soft);
  color: var(--sy-ok);
}
.sy-gw-card {
  min-width: 0;
}
.sy-gw-ip {
  max-width: 420px;
}
.sy-gw-ks {
  padding: 12px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
}
.sy-gw-ks-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
}
.sy-gw-added {
  margin-top: 16px;
  padding-top: 12px;
  border-top: 1px solid var(--sy-line);
}
.sy-gw-ldns {
  scroll-margin-top: 72px;
}
/* v0.35 tabs: the bar sits right under the header line; the 本地解析 count and unsaved dot
   (global: the labels also render in the tabs' overflow menu on narrow screens) */
.sy-gw-tabs :deep(.ant-tabs-nav) {
  margin-bottom: 0;
}
:global(.sy-gw-tab) {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
:global(.sy-gw-tab-count) {
  min-width: 18px;
  padding: 0 6px;
  border-radius: 9px;
  background: var(--sy-sunken);
  color: var(--sy-muted);
  line-height: 18px;
  text-align: center;
}
:global(.sy-gw-tab-dot) {
  width: 6px;
  height: 6px;
  border-radius: 999px;
  background: var(--sy-warn);
}
.sy-gw-next-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px 16px;
}
.sy-gw-list {
  display: grid;
  gap: 6px;
  margin: 0;
  padding: 0;
  list-style: none;
}
.sy-gw-list li {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 4px 8px;
}
@media (max-width: 479px) {
  .sy-gw-step { grid-template-columns: minmax(0, 1fr); }
  .sy-gw-num { display: none; }
  .sy-gw-step::before { display: none; }
}
</style>
