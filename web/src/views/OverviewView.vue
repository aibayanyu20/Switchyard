<script setup lang="ts">
import type { Device } from '@/api/types'
import { RocketOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, onMounted, ref } from 'vue'
import { devicesApi } from '@/api'
import AddDeviceWizard from '@/components/devices/AddDeviceWizard.vue'
import DevicesEmpty from '@/components/devices/DevicesEmpty.vue'
import { checklistSteps, currentStep } from '@/components/onboarding/onboarding'
import QuickStart from '@/components/onboarding/QuickStart.vue'
import DeviceSummaryTable from '@/components/overview/DeviceSummaryTable.vue'
import KpiCards from '@/components/overview/KpiCards.vue'
import SingboxCard from '@/components/overview/SingboxCard.vue'
import { useAsync } from '@/composables/useAsync'
import { useOnboardingStore } from '@/stores/onboarding'
import { useStatusStore } from '@/stores/status'

const statusStore = useStatusStore()
const { status } = storeToRefs(statusStore)
const onboarding = useOnboardingStore()
const { dismissed, checked, skipNodes } = storeToRefs(onboarding)
const devices = useAsync(async () => (await devicesApi.list()).devices ?? [])
const wizardOpen = ref(false)

onMounted(() => {
  void statusStore.load()
  void devices.run()
})

const allDone = computed(() => {
  const st = status.value
  if (!st)
    return true
  return currentStep(checklistSteps({
    publicHost: st.proxy.publicHost,
    nodes: st.counts.nodes,
    devices: st.counts.devices,
    checked: checked.value,
    skipNodes: skipNodes.value,
  })) === -1
})
const showQuickStart = computed(() => !!status.value && !allDone.value && !dismissed.value)
const noDevices = computed(() => !!status.value && status.value.counts.devices === 0)

function onCreated(d: Device) {
  devices.data.value = [...(devices.data.value ?? []).filter(x => x.id !== d.id), d]
}
</script>

<template>
  <div class="page-head">
    <h2 class="page-title">
      总览
    </h2>
    <span class="flex-1" />
    <a-button v-if="status && !allDone && dismissed" size="small" @click="onboarding.restore()">
      <template #icon>
        <RocketOutlined />
      </template>
      快速开始
    </a-button>
  </div>
  <a-skeleton v-if="!status" active />
  <div v-else class="grid gap-4">
    <QuickStart v-if="showQuickStart" :status="status" :devices="devices.data.value ?? []" @add-device="wizardOpen = true" />
    <KpiCards :status="status" />
    <div class="grid gap-4 grid-cols-1 xl:grid-cols-[minmax(0,1fr)_380px]">
      <a-card v-if="noDevices" title="设备" variant="borderless">
        <DevicesEmpty @add="wizardOpen = true" />
      </a-card>
      <DeviceSummaryTable v-else :devices="devices.data.value ?? []" :loading="devices.loading.value" />
      <SingboxCard :status="status" />
    </div>
  </div>
  <AddDeviceWizard v-model:open="wizardOpen" @created="onCreated" />
</template>
