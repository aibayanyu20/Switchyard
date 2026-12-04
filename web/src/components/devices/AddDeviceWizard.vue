<script setup lang="ts">
import type { ApplyResult, Device, DiscoveredClient } from '@/api/types'
import type { Basics, OnboardingMode, RouteChoice } from '@/components/onboarding/onboarding'
import { computed, ref, shallowRef, useTemplateRef, watch } from 'vue'
import { useRouter } from 'vue-router'
import { devicesApi, statusApi } from '@/api'
import { defaultRouteChoice, emptyBasics, routeChoiceProblem, routeExit, switchMode, wizardDeviceInput } from '@/components/onboarding/onboarding'
import WizardShell from '@/components/ui/WizardShell.vue'
import { useLeaveGuard } from '@/composables/useLeaveGuard'
import { useGatewayStore } from '@/stores/gateway'
import { useOnboardingStore } from '@/stores/onboarding'
import { useStatusStore } from '@/stores/status'
import { useUiStore } from '@/stores/ui'
import { deviceInput } from '@/utils/device'
import { discoveredName, identifierProblem, parseMac } from '@/utils/gateway'
import WizardAccessStep from './WizardAccessStep.vue'
import WizardBasicsStep from './WizardBasicsStep.vue'
import WizardConnectStep from './WizardConnectStep.vue'

/**
 * 添加设备: ① 怎么接入 (skipped when only one way works, or for a discovered client) →
 * ② 基本设置 → ③ 连接并检测. Mounted once in AppLayout; open with ui.openAddDevice().
 */
const props = defineProps<{
  /** start from a discovered 旁路由 client (skips ①) */
  client?: DiscoveredClient | null
}>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ created: [device: Device] }>()

const router = useRouter()
const ui = useUiStore()
const statusStore = useStatusStore()
const gateway = useGatewayStore()
const onboarding = useOnboardingStore()

type StepKey = 'access' | 'basics' | 'check'
const step = ref<StepKey>('access')
const access = ref<OnboardingMode>('proxy')
const basics = ref<Basics>(emptyBasics())
const route = ref<RouteChoice>(defaultRouteChoice())
const created = shallowRef<Device | null>(null)
const apply = shallowRef<ApplyResult | null>(null)
const applying = ref(false)
const creating = ref(false)
const basicsRef = useTemplateRef<InstanceType<typeof WizardBasicsStep>>('basicsRef')

/** why 旁路由 can't be used ('' = it can). Unknown preflight counts as usable. */
const gatewayReason = computed(() => {
  if (!gateway.supported)
    return '这个版本的服务器不支持旁路由'
  if (gateway.unsupportedOs)
    return '需要 Linux 服务器'
  const bad = gateway.preflight?.checks.find(c => c.status === 'fail')
  return bad ? `主机检查未通过：${bad.title}` : ''
})
const skipAccess = ref(false)

function startFresh() {
  created.value = null
  apply.value = null
  applying.value = false
  route.value = defaultRouteChoice()
  const c = props.client
  if (c) {
    const mac = c.mac ? parseMac(c.mac) : null
    access.value = 'gateway'
    basics.value = { ...emptyBasics('gateway'), name: discoveredName(c), sourceIps: [c.ip], sourceMacs: mac && 'value' in mac ? [mac.value] : [] }
    skipAccess.value = true
    step.value = 'basics'
    return
  }
  const asked = ui.addDevice.mode
  access.value = asked ?? (gatewayReason.value ? 'proxy' : (onboarding.chosenMode ?? 'gateway'))
  if (gatewayReason.value)
    access.value = 'proxy'
  basics.value = emptyBasics(access.value === 'gateway' ? 'gateway' : 'socks5')
  // only one valid way (or the caller asked for one): no need to ask
  skipAccess.value = !!asked || !!gatewayReason.value
  step.value = skipAccess.value ? 'basics' : 'access'
}

watch(open, (v) => {
  if (v) {
    void gateway.ensure()
    startFresh()
  }
}, { immediate: true })

// preflight arrives after opening: drop 旁路由 on hosts that can't do it
watch(gatewayReason, (why) => {
  if (!open.value || !why || created.value || props.client)
    return
  if (access.value === 'gateway') {
    access.value = 'proxy'
    basics.value = { ...basics.value, access: 'socks5', sourceIps: [], sourceMacs: [] }
  }
  if (step.value === 'access') {
    skipAccess.value = true
    step.value = 'basics'
  }
})

function pickAccess(m: OnboardingMode) {
  access.value = m
  basics.value = { ...basics.value, access: m === 'gateway' ? 'gateway' : 'socks5' }
  onboarding.setMode(m)
  step.value = 'basics'
}

const steps = computed(() => [
  ...(skipAccess.value ? [] : [{ key: 'access', title: '怎么接入' }]),
  { key: 'basics', title: '基本设置' },
  { key: 'check', title: '连接并检测' },
])
const current = computed(() => Math.max(0, steps.value.findIndex(s => s.key === step.value)))

const isGateway = computed(() => basics.value.access === 'gateway')
const problem = computed(() => {
  if (!basics.value.name.trim())
    return '先给设备起个名字'
  if (isGateway.value) {
    const p = identifierProblem('gateway', basics.value.sourceIps, basics.value.sourceMacs)
    if (p)
      return p
  }
  const r = routeChoiceProblem(route.value)
  if (r && !route.value.node && route.value.mode !== 'direct-all')
    return '还没有节点：先导入节点，或者在「更多方式」里选「全部直连」'
  return r
})

async function create() {
  basicsRef.value?.touch()
  if (problem.value || creating.value)
    return
  creating.value = true
  try {
    const res = await devicesApi.create(wizardDeviceInput(basics.value, route.value))
    created.value = res.device
    apply.value = res.apply ?? null
    step.value = 'check'
    onboarding.setMode(res.device.access === 'gateway' ? 'gateway' : 'proxy')
    void statusStore.load()
    emit('created', res.device)
  }
  catch {}
  finally {
    creating.value = false
  }
}

// a change that only waited for a rule set is applied by itself (status is polled)
watch(() => statusStore.lastVersion, (v) => {
  const a = apply.value
  if (a?.held && v?.status === 'applied' && v.id > a.versionId)
    apply.value = { ok: true, versionId: v.id, status: 'applied', error: '' }
})

async function retry() {
  applying.value = true
  try {
    apply.value = (await statusApi.apply()).apply
  }
  catch {}
  finally {
    applying.value = false
  }
}

/** 改成全部走代理: no geosite rule sets needed, then apply again */
async function proxyAll() {
  const d = created.value
  if (!d)
    return
  applying.value = true
  try {
    const exit = routeExit(d.rules, d.defaultOutbound) ?? route.value.node ?? null
    const next = switchMode(d.rules, d.defaultOutbound, exit ? 'proxy-all' : 'direct-all', exit)
    const rules = next.rules.filter(r => r.note !== '去广告')
    if (next.defaultOutbound !== d.defaultOutbound)
      await devicesApi.update(d.id, deviceInput(d, { defaultOutbound: next.defaultOutbound }))
    const res = await devicesApi.saveRules(d.id, rules)
    created.value = res.device
    apply.value = res.apply ?? null
    route.value = { ...route.value, mode: exit ? 'proxy-all' : 'direct-all', blockAds: false }
    emit('created', res.device)
  }
  catch {}
  finally {
    applying.value = false
  }
}

// closing half-way through ② asks first
const dirty = computed(() => open.value && !created.value && step.value === 'basics' && !!basics.value.name.trim() && !props.client)
const { confirmDiscard } = useLeaveGuard(dirty, { route: false })

function back() {
  step.value = 'access'
}

function goDetail() {
  const d = created.value
  open.value = false
  if (d)
    void router.push({ name: 'device', params: { id: d.id } })
}
</script>

<template>
  <WizardShell v-model:open="open" title="添加设备" :steps="steps" :current="current" :before-close="confirmDiscard">
    <WizardAccessStep v-if="step === 'access'" v-model="access" :gateway-reason="gatewayReason" @pick="pickAccess" />
    <WizardBasicsStep
      v-else-if="step === 'basics'"
      ref="basicsRef"
      v-model:basics="basics"
      v-model:route="route"
      :gateway="isGateway"
      @submit="create"
    />
    <WizardConnectStep v-else-if="created" :device="created" :apply="apply" :applying="applying" @retry="retry" @proxy-all="proxyAll" />

    <template #footer>
      <div class="sy-wz-foot">
        <span v-if="step === 'basics' && problem && basics.name.trim()" class="text-caption sy-wz-problem">{{ problem }}</span>
        <span class="flex-1" />
        <template v-if="step === 'access'">
          <a-button @click="open = false">
            取消
          </a-button>
          <a-button type="primary" @click="pickAccess(access)">
            下一步
          </a-button>
        </template>
        <template v-else-if="step === 'basics'">
          <a-button v-if="!skipAccess" @click="back">
            上一步
          </a-button>
          <a-button type="primary" :loading="creating" :disabled="!!problem && !!basics.name.trim()" @click="create">
            创建设备
          </a-button>
        </template>
        <template v-else>
          <a-button @click="goDetail">
            打开设备详情
          </a-button>
          <a-button type="primary" @click="open = false">
            完成
          </a-button>
        </template>
      </div>
    </template>
  </WizardShell>
</template>

<style scoped>
.sy-wz-foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  width: 100%;
}
.sy-wz-problem {
  color: var(--sy-warn);
  text-align: start;
}
</style>
