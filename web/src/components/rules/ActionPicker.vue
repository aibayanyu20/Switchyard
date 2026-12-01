<script setup lang="ts">
import type { OutboundRef } from '@/api/types'
import type { RuleContext } from '@/utils/layers'
import { computed, ref, watch } from 'vue'
import BackupOutboundsList from '@/components/common/BackupOutboundsList.vue'
import DeadNodeHint from '@/components/common/DeadNodeHint.vue'
import OutboundSelect from '@/components/common/OutboundSelect.vue'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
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
  /** v0.16: show the 备用节点 editor (bind v-model:backups) */
  withBackups?: boolean
  /** v0.16: the 备用节点 member in use right now (-1 = unknown / main) */
  activeIndex?: number
}>(), { context: 'device', defaultOutbound: undefined, allowDrop: false, size: 'middle', withBackups: false, activeIndex: -1 })
const model = defineModel<OutboundRef | undefined>('value')
/** v0.16 备用节点 of the picked exit (走代理 only; 直连 / 拦截 clear them) */
const backups = defineModel<OutboundRef[]>('backups', { default: () => [] })

type Kind = 'proxy' | 'direct' | 'block'
const nodesStore = useNodesStore()
const relaysStore = useRelaysStore()
/** nothing 走代理 could go through yet (fresh install): the picker stays empty with a hint */
const noExit = computed(() => nodesStore.loaded && nodesStore.nodes.length === 0 && relaysStore.loaded && relaysStore.relays.length === 0)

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
  if (k === 'direct') {
    model.value = 'direct'
    backups.value = []
  }
  else if (k === 'block') {
    model.value = 'block'
    backups.value = []
  }
  else {
    // smartInitialOutbound falls back to 'direct' when there is no node yet;
    // that must not swallow the click: switch to 走代理 with nothing picked
    // (saving then asks to pick an exit) instead of staying on 直连.
    const pick = lastProxy.value ?? smartInitialOutbound(props.context, props.defaultOutbound, nodesStore.preferredRef)
    model.value = kindOf(pick) === 'proxy' ? pick : undefined
  }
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
    <div v-if="withBackups && kind === 'proxy' && proxyRef" class="sy-ap-backups">
      <div class="text-body-sm sy-ap-backups-title">
        备用节点<span class="sy-ap-backups-opt">（可选）</span>
      </div>
      <BackupOutboundsList v-model:value="backups" :primary="proxyRef" :size="size" :active-index="activeIndex" />
    </div>
    <a-alert v-if="kind === 'proxy' && noExit" type="info" show-icon class="sy-ap-empty">
      <template #title>
        还没有可以走的代理：先去
        <RouterLink :to="{ name: 'nodes' }">节点</RouterLink>
        导入机场订阅/分享链接，或在
        <RouterLink :to="{ name: 'servers' }">我的服务器</RouterLink>
        把自己的 VPS 部署成出口。
      </template>
    </a-alert>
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
.sy-ap-backups {
  display: grid;
  gap: 6px;
  padding: 10px 12px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
}
.sy-ap-backups-title {
  font-weight: 500;
}
.sy-ap-backups-opt {
  font-weight: 400;
  color: var(--sy-faint);
}
.sy-ap-method {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 12px;
}
</style>
