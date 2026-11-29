<script setup lang="ts">
import type { AccessMethod, Device, DiscoveredClient } from '@/api/types'
import type { Basics, RouteChoice } from '@/components/onboarding/onboarding'
import { CheckCircleFilled } from '@antdv-next/icons'
import { computed, ref, shallowRef, useTemplateRef, watch } from 'vue'
import { useRouter } from 'vue-router'
import { devicesApi } from '@/api'
import ConnectGuide from '@/components/device/ConnectGuide.vue'
import DeviceCheck from '@/components/device/DeviceCheck.vue'
import GatewayGuide from '@/components/gateway/GatewayGuide.vue'
import TrafficWatch from '@/components/gateway/TrafficWatch.vue'
import { defaultRouteChoice, emptyBasics, routeChoiceProblem, wizardDeviceInput } from '@/components/onboarding/onboarding'
import { useAction } from '@/composables/useAsync'
import { useGatewayStore } from '@/stores/gateway'
import { useOnboardingStore } from '@/stores/onboarding'
import { useStatusStore } from '@/stores/status'
import { discoveredName, identifierProblem, parseMac, parseSourceIp } from '@/utils/gateway'
import WizardAccessStep from './WizardAccessStep.vue'
import WizardBasicsStep from './WizardBasicsStep.vue'
import WizardRouteStep from './WizardRouteStep.vue'

/** 添加设备向导: access method → name → how it goes online → created + how to connect. */
const props = defineProps<{
  /** v0.5: start from a discovered 旁路由 client (skips the access step) */
  client?: DiscoveredClient | null
}>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ created: [device: Device] }>()

const router = useRouter()
const statusStore = useStatusStore()
const gateway = useGatewayStore()
const onboarding = useOnboardingStore()

const STEP_ACCESS = 0
const STEP_BASICS = 1
const STEP_ROUTE = 2
const STEP_DONE = 3

const step = ref(STEP_ACCESS)
const basics = ref<Basics>(emptyBasics())
const route = ref<RouteChoice>(defaultRouteChoice())
const created = shallowRef<Device | null>(null)
const basicsRef = useTemplateRef<InstanceType<typeof WizardBasicsStep>>('basicsRef')
/** the user picked an access method themselves (don't auto-switch it any more) */
const touched = ref(false)

/** 旁路由 is the default unless the user chose proxy accounts, or the host can't do it */
function defaultAccess(): AccessMethod {
  if (onboarding.chosenMode === 'proxy' || !gateway.supported || gateway.unsupportedOs || !statusStore.status?.gateway)
    return 'socks5'
  return 'gateway'
}

watch(open, (v) => {
  if (!v)
    return
  void gateway.ensure()
  touched.value = false
  created.value = null
  route.value = defaultRouteChoice()
  const c = props.client
  if (c) {
    const mac = c.mac ? parseMac(c.mac) : null
    basics.value = { ...emptyBasics('gateway'), name: discoveredName(c), sourceIps: [c.ip], sourceMacs: mac && 'value' in mac ? [mac.value] : [] }
    touched.value = true
    step.value = STEP_BASICS
  }
  else {
    basics.value = emptyBasics(defaultAccess())
    step.value = STEP_ACCESS
  }
}, { immediate: true })

// preflight arrives after opening: drop the 旁路由 default on hosts that can't do it
watch(() => gateway.unsupportedOs, (bad) => {
  if (bad && !touched.value && step.value === STEP_ACCESS && basics.value.access === 'gateway')
    basics.value = { ...basics.value, access: 'socks5' }
})

const isGateway = computed(() => basics.value.access === 'gateway')
const items = computed(() => [
  { title: '接入方式' },
  { title: '这台设备是什么' },
  { title: '怎么上网' },
  { title: '完成' },
])

const problem = computed(() => routeChoiceProblem(route.value))
const accessProblem = computed(() => identifierProblem(basics.value.access, basics.value.sourceIps, basics.value.sourceMacs))

async function next() {
  if (step.value === STEP_ACCESS) {
    if (!accessProblem.value)
      step.value = STEP_BASICS
  }
  else if (step.value === STEP_BASICS) {
    if (await basicsRef.value?.validate())
      step.value = STEP_ROUTE
  }
}

const createAction = useAction(async () => {
  const res = await devicesApi.create(wizardDeviceInput(basics.value, route.value))
  created.value = res.device
  step.value = STEP_DONE
  onboarding.setMode(res.device.access === 'gateway' ? 'gateway' : 'proxy')
  void statusStore.load()
  emit('created', res.device)
})

/** first single-address identifier, used in the per-OS commands */
const clientIp = computed(() => {
  for (const s of created.value?.sourceIps ?? []) {
    const p = parseSourceIp(s)
    if (!('error' in p) && !p.prefix && p.family === 'ipv4')
      return p.value
  }
  return undefined
})

function goDetail() {
  const d = created.value
  open.value = false
  if (d)
    void router.push({ name: 'device', params: { id: d.id } })
}
</script>

<template>
  <a-modal
    v-model:open="open"
    title="添加设备"
    :width="step === STEP_DONE ? 880 : 720"
    :mask-closable="false"
    destroy-on-hidden
  >
    <a-steps :current="step" :items="items" size="small" class="mt-2 mb-6" />

    <WizardAccessStep v-if="step === STEP_ACCESS" v-model="basics" @touched="touched = true" />
    <WizardBasicsStep v-else-if="step === STEP_BASICS" ref="basicsRef" v-model="basics" @next="next" />
    <WizardRouteStep v-else-if="step === STEP_ROUTE" v-model="route" />
    <div v-else-if="created && created.access === 'gateway'" class="grid gap-4">
      <div class="flex items-start gap-3">
        <CheckCircleFilled class="color-ant-success text-[22px] mt-0.5" />
        <div>
          <div class="text-[15px] font-600">
            设备「{{ created.name }}」已创建
          </div>
          <div class="text-[13px] color-ant-text-secondary mt-0.5">
            最后一步：把这台设备的<b>网关</b>和 <b>DNS</b> 都改成
            <code class="mono">{{ gateway.serverIp || '服务器 IP' }}</code>（按下面的教程操作），改好后这里会自动显示收到流量。
          </div>
        </div>
      </div>
      <TrafficWatch :username="created.username" />
      <GatewayGuide :client-ip="clientIp" bordered />
    </div>
    <div v-else-if="created" class="grid gap-4">
      <div class="flex items-start gap-3">
        <CheckCircleFilled class="color-ant-success text-[22px] mt-0.5" />
        <div>
          <div class="text-[15px] font-600">
            设备「{{ created.name }}」已创建
          </div>
          <div class="text-[13px] color-ant-text-secondary mt-0.5">
            最后一步：把下面的命令复制到这台 VM 上执行，然后点“检测连接”确认能上网。用户名
            <code class="mono">{{ created.username }}</code>，密码已自动生成（复制的命令里已包含）。
          </div>
        </div>
      </div>
      <DeviceCheck :device-id="created.id" bordered />
      <ConnectGuide :device="created" bordered />
    </div>

    <template #footer>
      <div class="flex flex-wrap items-center gap-2">
        <span v-if="step === STEP_ROUTE && problem" class="text-[12.5px] color-ant-warning text-left">{{ problem }}</span>
        <span v-else-if="step === STEP_ACCESS && isGateway && accessProblem" class="text-[12.5px] color-ant-warning text-left">{{ accessProblem }}</span>
        <span class="flex-1" />
        <template v-if="step === STEP_ACCESS">
          <a-button @click="open = false">
            取消
          </a-button>
          <a-button type="primary" :disabled="!!accessProblem" @click="next">
            下一步
          </a-button>
        </template>
        <template v-else-if="step === STEP_BASICS">
          <a-button @click="step = STEP_ACCESS">
            上一步
          </a-button>
          <a-button type="primary" @click="next">
            下一步
          </a-button>
        </template>
        <template v-else-if="step === STEP_ROUTE">
          <a-button @click="step = STEP_BASICS">
            上一步
          </a-button>
          <a-button type="primary" :disabled="!!problem" :loading="createAction.pending.value" @click="createAction.exec()">
            创建设备
          </a-button>
        </template>
        <template v-else>
          <a-button @click="goDetail">
            查看设备详情
          </a-button>
          <a-button type="primary" @click="open = false">
            完成
          </a-button>
        </template>
      </div>
    </template>
  </a-modal>
</template>
