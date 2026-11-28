<script setup lang="ts">
import type { Device } from '@/api/types'
import type { Basics, RouteChoice } from '@/components/onboarding/onboarding'
import { CheckCircleFilled } from '@antdv-next/icons'
import { computed, ref, shallowRef, useTemplateRef, watch } from 'vue'
import { useRouter } from 'vue-router'
import { devicesApi } from '@/api'
import ConnectGuide from '@/components/device/ConnectGuide.vue'
import DeviceCheck from '@/components/device/DeviceCheck.vue'
import { defaultRouteChoice, emptyBasics, routeChoiceProblem, wizardDeviceInput } from '@/components/onboarding/onboarding'
import { useAction } from '@/composables/useAsync'
import { useStatusStore } from '@/stores/status'
import WizardBasicsStep from './WizardBasicsStep.vue'
import WizardRouteStep from './WizardRouteStep.vue'

/** 添加设备向导: name → how it goes online → created + how to connect. */
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ created: [device: Device] }>()

const router = useRouter()
const statusStore = useStatusStore()

const step = ref(0)
const basics = ref<Basics>(emptyBasics())
const route = ref<RouteChoice>(defaultRouteChoice())
const created = shallowRef<Device | null>(null)
const basicsRef = useTemplateRef<InstanceType<typeof WizardBasicsStep>>('basicsRef')

watch(open, (v) => {
  if (!v)
    return
  step.value = 0
  basics.value = emptyBasics()
  route.value = defaultRouteChoice()
  created.value = null
})

const items = [
  { title: '这台设备是什么' },
  { title: '怎么上网' },
  { title: '完成' },
]

const problem = computed(() => routeChoiceProblem(route.value))

async function next() {
  if (step.value === 0) {
    if (await basicsRef.value?.validate())
      step.value = 1
  }
}

const createAction = useAction(async () => {
  const res = await devicesApi.create(wizardDeviceInput(basics.value, route.value))
  created.value = res.device
  step.value = 2
  void statusStore.load()
  emit('created', res.device)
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
    :width="step === 2 ? 880 : 720"
    :mask-closable="false"
    destroy-on-hidden
  >
    <a-steps :current="step" :items="items" size="small" class="mt-2 mb-6" />

    <WizardBasicsStep v-if="step === 0" ref="basicsRef" v-model="basics" @next="next" />
    <WizardRouteStep v-else-if="step === 1" v-model="route" />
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
        <span v-if="step === 1 && problem" class="text-[12.5px] color-ant-warning text-left">{{ problem }}</span>
        <span class="flex-1" />
        <template v-if="step === 0">
          <a-button @click="open = false">
            取消
          </a-button>
          <a-button type="primary" @click="next">
            下一步
          </a-button>
        </template>
        <template v-else-if="step === 1">
          <a-button @click="step = 0">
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
