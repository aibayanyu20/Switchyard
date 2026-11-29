<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useRelaysStore } from '@/stores/relays'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { isExitServer } from '@/utils/servers'
import { subTargetOptions } from '@/utils/subscriptions'

/**
 * Where a subscription rule sends traffic: 节点选择 / 自动选择 / 直连 / 拒绝 / 丢弃 /
 * 某台服务器 / 某个外部订阅. `allowAuto` adds 「自动」 ('' = the default guess).
 */
const props = withDefaults(defineProps<{
  allowAuto?: boolean
  /** hide one external subscription (its own groups cannot point to itself) */
  excludeExt?: number
  size?: 'small' | 'middle'
  placeholder?: string
  /** label of the '' option */
  autoLabel?: string
}>(), { allowAuto: false, excludeExt: 0, size: 'middle', placeholder: '选择', autoLabel: undefined })
const model = defineModel<string>('value', { required: true })

const relays = useRelaysStore()
const subs = useSubscriptionsStore()
onMounted(() => {
  void relays.ensure()
  void subs.ensureExternals()
})

const options = computed(() => subTargetOptions(
  relays.relays.filter(isExitServer).map(r => ({ id: r.id, name: r.name })),
  subs.externals.filter(e => e.id !== props.excludeExt).map(e => ({ id: e.id, name: e.name })),
  { auto: props.allowAuto, autoLabel: props.autoLabel },
))
</script>

<template>
  <a-select v-model:value="model" :options="options" :size="size" :placeholder="placeholder" show-search option-filter-prop="label" class="sy-sts" />
</template>

<style scoped>
.sy-sts { width: 100%; max-width: 320px; }
</style>
