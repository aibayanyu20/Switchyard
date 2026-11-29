<script setup lang="ts">
import { computed, toRef, watch } from 'vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useTopology } from '@/composables/useTopology'
import TopologyCanvas from './TopologyCanvas.vue'
import TopologyList from './TopologyList.vue'

/** Device page: where this device's traffic goes (its path highlighted, live flows overlaid). */
const props = defineProps<{ deviceId: number, version: string }>()
const { data, refresh } = useTopology(toRef(props, 'deviceId'))
const phone = useMediaQuery('(max-width: 767px)')
const focus = computed(() => `device:${props.deviceId}`)
watch(() => props.version, (a, b) => {
  if (a !== b)
    void refresh()
})
</script>

<template>
  <SectionCard title="流量走向" description="这台设备的流量会经过哪些规则、从哪个出口出去" class="min-w-0">
    <template #extra>
      <router-link :to="{ name: 'topology', query: { focus } }" class="text-body-sm">
        完整线路图 →
      </router-link>
    </template>
    <a-skeleton v-if="!data" active :paragraph="{ rows: 3 }" />
    <TopologyList v-else-if="phone" :data="data" :selected="focus" hide-outbounds />
    <div v-else class="max-h-[320px] overflow-auto">
      <TopologyCanvas compact :data="data" :selected="focus" />
    </div>
    <div v-if="data && !data.live.available" class="mt-2 text-caption color-ant-text-tertiary">
      实时数据不可用（sing-box 未运行？），只显示规则。
    </div>
  </SectionCard>
</template>
