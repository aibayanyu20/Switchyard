<script setup lang="ts">
import type { OutboundRef } from '@/api/types'
import type { RuleContext } from '@/utils/layers'
import { computed, ref, watch } from 'vue'
import DeadNodeHint from '@/components/common/DeadNodeHint.vue'
import OutboundSelect from '@/components/common/OutboundSelect.vue'
import { useNodesStore } from '@/stores/nodes'
import { smartInitialOutbound } from '@/utils/layers'

/**
 * 「走代理｜直连｜拦截」 for one rule. 走代理 shows the exit picker (nodes, 我的服务器, 中转机);
 * with `allowDrop`, 拦截 offers 立即断开 (block) / 静默丢弃 (drop).
 */
const props = withDefaults(defineProps<{
  context?: RuleContext
  /** device: its default outbound; node: this node */
  defaultOutbound?: OutboundRef
  allowDrop?: boolean
  size?: 'small' | 'middle'
}>(), { context: 'device', defaultOutbound: undefined, allowDrop: false, size: 'middle' })
const model = defineModel<OutboundRef | undefined>('value')

type Kind = 'proxy' | 'direct' | 'block'
const nodesStore = useNodesStore()

const kindOf = (v: OutboundRef | undefined): Kind => v === 'direct' ? 'direct' : v === 'block' || v === 'drop' ? 'block' : 'proxy'
const kind = computed(() => kindOf(model.value))
/** last exit picked under 走代理, restored when switching back */
const lastProxy = ref<OutboundRef | undefined>(kindOf(model.value) === 'proxy' ? model.value : undefined)
watch(model, (v) => {
  if (v && kindOf(v) === 'proxy')
    lastProxy.value = v
})

const options = [
  { label: '走代理', value: 'proxy' },
  { label: '直连', value: 'direct' },
  { label: '拦截', value: 'block' },
]

function setKind(k: Kind) {
  if (k === kind.value)
    return
  if (k === 'direct')
    model.value = 'direct'
  else if (k === 'block')
    model.value = 'block'
  else model.value = lastProxy.value ?? smartInitialOutbound(props.context, props.defaultOutbound, nodesStore.preferredRef)
}

const proxyRef = computed<OutboundRef | undefined>({
  get: () => (kind.value === 'proxy' ? model.value : undefined),
  set: (v) => { model.value = v },
})
const blockMethod = computed({
  get: () => (model.value === 'drop' ? 'drop' : 'block'),
  set: (v: 'block' | 'drop') => { model.value = v },
})
</script>

<template>
  <div class="sy-ap">
    <div class="sy-ap-row">
      <a-segmented :value="kind" :options="options" :size="size" aria-label="命中后怎么走" @change="(v: unknown) => setKind(v as Kind)" />
      <OutboundSelect v-if="kind === 'proxy'" v-model:value="proxyRef" nodes-only compact :size="size" placeholder="选择走哪个节点" class="sy-ap-select" />
    </div>
    <DeadNodeHint v-if="kind === 'proxy'" v-model:value="proxyRef" />
    <a-radio-group v-if="kind === 'block' && allowDrop" v-model:value="blockMethod" class="sy-ap-method">
      <a-radio value="block">
        立即断开（默认）
      </a-radio>
      <a-radio value="drop">
        静默丢弃（对方会一直等到超时）
      </a-radio>
    </a-radio-group>
  </div>
</template>

<style scoped>
.sy-ap {
  display: grid;
  gap: 8px;
  min-width: 0;
}
.sy-ap-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.sy-ap-select {
  flex: 1 1 200px;
  max-width: 320px;
}
.sy-ap-method {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 12px;
}
</style>
