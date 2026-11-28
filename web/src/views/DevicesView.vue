<script setup lang="ts">
import type { Device } from '@/api/types'
import { PlusOutlined } from '@antdv-next/icons'
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { devicesApi } from '@/api'
import AddDeviceWizard from '@/components/devices/AddDeviceWizard.vue'
import DevicesEmpty from '@/components/devices/DevicesEmpty.vue'
import DeviceTable from '@/components/devices/DeviceTable.vue'
import { useAsync } from '@/composables/useAsync'
import { useStatusStore } from '@/stores/status'
import { deviceInput } from '@/utils/device'

const statusStore = useStatusStore()
const list = useAsync(async () => (await devicesApi.list()).devices ?? [])
const createOpen = ref(false)
const busyId = ref<number | null>(null)

const route = useRoute()
const router = useRouter()
onMounted(() => {
  void list.run()
  // /devices?add=1 opens the wizard directly (used by links from other pages)
  if (route.query.add) {
    createOpen.value = true
    void router.replace({ query: { ...route.query, add: undefined } })
  }
})

function replace(d: Device) {
  const arr = list.data.value ?? []
  list.data.value = arr.map(x => (x.id === d.id ? d : x))
}

async function toggle(d: Device, enabled: boolean) {
  busyId.value = d.id
  try {
    const res = await devicesApi.update(d.id, deviceInput(d, { enabled }))
    replace(res.device)
    void statusStore.load()
  }
  catch {}
  finally {
    busyId.value = null
  }
}

async function remove(d: Device) {
  try {
    await devicesApi.remove(d.id)
    list.data.value = (list.data.value ?? []).filter(x => x.id !== d.id)
    void statusStore.load()
  }
  catch {}
}

const isEmpty = computed(() => !list.loading.value && list.data.value !== undefined && list.data.value.length === 0)

/** the wizard stays open on its last step (connection guide); just refresh the list behind it */
function onCreated(d: Device) {
  list.data.value = [...(list.data.value ?? []).filter(x => x.id !== d.id), d]
  void statusStore.load()
}
</script>

<template>
  <div class="page-head">
    <h2 class="page-title">
      设备
    </h2>
    <span class="page-sub">每台设备用自己的用户名密码接入，拥有独立的出口和分流规则</span>
    <span class="flex-1" />
    <a-button type="primary" @click="createOpen = true">
      <template #icon>
        <PlusOutlined />
      </template>
      添加设备
    </a-button>
  </div>
  <a-card v-if="isEmpty" variant="borderless">
    <DevicesEmpty @add="createOpen = true" />
  </a-card>
  <a-card v-else variant="borderless" :styles="{ body: { padding: 0 } }">
    <DeviceTable :devices="list.data.value ?? []" :loading="list.loading.value" :busy-id="busyId" @toggle="toggle" @remove="remove" />
  </a-card>
  <AddDeviceWizard v-model:open="createOpen" @created="onCreated" />
</template>
