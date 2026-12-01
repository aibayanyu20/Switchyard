<script setup lang="ts">
import type { OutboundRef } from '@/api/types'
import type { OutboundOption, OutboundOptionGroup } from '@/utils/outbound'
import { storeToRefs } from 'pinia'
import { computed, onMounted, useAttrs, watch } from 'vue'
import LatencyBadge from '@/components/ui/LatencyBadge.vue'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { isRejectRef, nodePickRank, nodeRef, pickFastestHealthy, refNodeId, RELAY_GROUP_LABEL } from '@/utils/outbound'
import DeadNodeHint from './DeadNodeHint.vue'

/**
 * Exit picker. Nodes are sorted ok-by-latency → untested → timed out; timed-out nodes read
 * 「{name} · 超时（可能用不了）」 (greyed). With warnDead (default) picking a timed-out node
 * shows an inline warning with 换一个最快的 / 重新测速 (DeadNodeHint; compact leaves it to the parent). Emits `dead` on every selection change.
 */
defineOptions({ inheritAttrs: false })

const props = withDefaults(defineProps<{
  placeholder?: string
  size?: 'small' | 'middle' | 'large'
  /** hide 直连 / 拦截 (for "which node should this go through?" pickers) */
  nodesOnly?: boolean
  warnDead?: boolean
  /** narrow rows: keep only the warning colour on the select; the parent places <DeadNodeHint> */
  compact?: boolean
  /** v0.9: offer 拦截（静默丢弃） (always listed while it is the current value) */
  withDrop?: boolean
  /** v0.9: hide 拦截 / 静默丢弃 (e.g. 规则集下载线路) */
  noBlock?: boolean
  /** v0.16: hide these refs (e.g. the main exit and the other 备用节点), unless one is the current value */
  exclude?: readonly OutboundRef[]
}>(), {
  exclude: () => [],
  withDrop: false,
  noBlock: false,
  placeholder: '选择出口',
  size: 'middle',
  nodesOnly: false,
  warnDead: true,
  compact: false,
})
const model = defineModel<OutboundRef | undefined>('value')
const emit = defineEmits<{ dead: [dead: boolean] }>()

// class / style size the wrapper; everything else (disabled, getPopupContainer …) goes to the a-select
const attrs = useAttrs()
const selectAttrs = computed(() => {
  const { class: _c, style: _s, ...rest } = attrs
  return rest
})

const store = useNodesStore()
const relaysStore = useRelaysStore()
// v0.7: relays are exits too; load them once if nobody did yet
onMounted(() => { void relaysStore.ensure() })
const { outboundOptions } = storeToRefs(store)

function rank(o: OutboundOption): number {
  return nodePickRank({ latencyMs: o.latencyMs ?? null })
}

const options = computed<OutboundOptionGroup[]>(() => {
  const all = props.nodesOnly ? outboundOptions.value.slice(1) : outboundOptions.value
  const hide = new Set(props.exclude.filter(r => r !== model.value))
  const groups = hide.size
    ? all.map(g => ({ ...g, options: g.options.filter(o => !hide.has(o.value)) })).filter(g => g.options.length)
    : all
  return groups.map((g) => {
    if (g.label === '内置') {
      const options = g.options.filter(o => props.noBlock
        ? !isRejectRef(o.value)
        : o.value !== 'drop' || props.withDrop || model.value === 'drop')
      return { ...g, options }
    }
    if (g.label === RELAY_GROUP_LABEL)
      return g
    const sorted = [...g.options].sort((a, b) => rank(a) - rank(b))
    return { ...g, options: sorted.map(o => o.dead ? { ...o, label: `${o.label} · 超时（可能用不了）`, className: 'sy-os-dead' } : o) }
  })
})

const fastest = computed(() => pickFastestHealthy(store.nodes))
const recommended = computed(() => fastest.value && !(fastest.value.latencyMs !== null && fastest.value.latencyMs < 0) ? nodeRef(fastest.value.id) : null)

const selectedNode = computed(() => {
  const id = model.value ? refNodeId(model.value) : null
  return id === null ? undefined : store.nodes.find(n => n.id === id)
})
const isDead = computed(() => !!selectedNode.value && selectedNode.value.latencyMs !== null && selectedNode.value.latencyMs < 0)
// also re-emits after a 重新测速 changes the verdict
watch([model, isDead], () => emit('dead', isDead.value))

interface OptionLike { label?: unknown, value?: unknown, latencyMs?: number | null, title?: unknown }

function filter(input: string, option?: OptionLike): boolean {
  return String(option?.label ?? '').toLowerCase().includes(input.toLowerCase())
}
</script>

<template>
  <div class="sy-os" :class="attrs.class" :style="attrs.style as any">
    <a-select
      v-bind="selectAttrs"
      v-model:value="model"
      :options="options"
      :placeholder="placeholder"
      :size="size"
      show-search
      :filter-option="filter"
      popup-match-select-width
      class="sy-os-select"
      :status="warnDead && isDead ? 'warning' : undefined"
    >
      <template #optionRender="{ option }">
        <div class="flex items-center justify-between gap-3" :class="{ 'sy-os-dead': option.data?.dead }">
          <span class="truncate" :class="{ 'color-ant-error': isRejectRef(String(option.value)) }" :title="option.data?.title">{{ option.label }}</span>
          <span class="inline-flex items-center gap-1.5 shrink-0">
            <span v-if="option.value === recommended" class="sy-os-rec">推荐</span>
            <LatencyBadge v-if="typeof option.data?.latencyMs !== 'undefined'" :ms="option.data.latencyMs" />
          </span>
        </div>
      </template>
      <template #notFoundContent>
        <div v-if="store.nodes.length" class="py-2 text-center text-body-sm color-ant-text-tertiary">
          没有匹配的出口
        </div>
        <div v-else class="py-2 text-center text-body-sm color-ant-text-tertiary">
          还没有节点，
          <router-link :to="{ name: 'nodes', query: { import: '1' } }">
            去导入
          </router-link>
        </div>
      </template>
    </a-select>
    <DeadNodeHint v-if="warnDead && !compact" v-model:value="model" />
  </div>
</template>

<style scoped>
.sy-os {
  display: inline-flex;
  flex-direction: column;
  gap: 8px;
  min-width: 200px;
  max-width: 100%;
  vertical-align: top;
}
.sy-os-select {
  width: 100%;
}
.sy-os-dead {
  color: var(--sy-faint);
}
.sy-os-rec {
  padding: 0 6px;
  border-radius: var(--sy-radius-sm);
  background: var(--sy-ok-soft);
  color: var(--sy-ok);
  font-size: 12px;
  line-height: 18px;
}
</style>
