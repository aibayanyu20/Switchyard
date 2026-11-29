<script setup lang="ts">
import { computed, toRef, watch } from 'vue'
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
  <a-card variant="borderless" class="min-w-0">
    <template #title>
      <div class="py-1">
        <div>流量走向</div>
        <div class="text-[12px] font-400 color-ant-text-tertiary">
          这台设备的流量会经过哪些规则、从哪个出口出去
        </div>
      </div>
    </template>
    <template #extra>
      <router-link :to="{ name: 'topology', query: { focus } }">
        完整拓扑 →
      </router-link>
    </template>
    <a-skeleton v-if="!data" active :paragraph="{ rows: 3 }" />
    <TopologyList v-else-if="phone" :data="data" :selected="focus" hide-outbounds />
    <div v-else class="max-h-[320px] overflow-auto">
      <TopologyCanvas compact :data="data" :selected="focus" />
    </div>
    <div v-if="data && !data.live.available" class="mt-2 text-[12px] color-ant-text-tertiary">
      实时数据不可用（sing-box 未运行？），只显示规则。
    </div>
  </a-card>
</template>
