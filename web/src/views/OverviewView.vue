<script setup lang="ts">
import { storeToRefs } from 'pinia'
import { onMounted } from 'vue'
import { devicesApi } from '@/api'
import DeviceSummaryTable from '@/components/overview/DeviceSummaryTable.vue'
import KpiCards from '@/components/overview/KpiCards.vue'
import SingboxCard from '@/components/overview/SingboxCard.vue'
import { useAsync } from '@/composables/useAsync'
import { useStatusStore } from '@/stores/status'

const statusStore = useStatusStore()
const { status } = storeToRefs(statusStore)
const devices = useAsync(async () => (await devicesApi.list()).devices ?? [])

onMounted(() => {
  void statusStore.load()
  void devices.run()
})
</script>

<template>
  <div class="page-head">
    <h2 class="page-title">
      总览
    </h2>
  </div>
  <a-skeleton v-if="!status" active />
  <div v-else class="grid gap-4">
    <KpiCards :status="status" />
    <div class="grid gap-4 grid-cols-1 xl:grid-cols-[minmax(0,1fr)_380px]">
      <DeviceSummaryTable :devices="devices.data.value ?? []" :loading="devices.loading.value" />
      <SingboxCard :status="status" />
    </div>
  </div>
</template>
