<script setup lang="ts">
import type { Device } from '@/api/types'
import { computed } from 'vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useGlobalRulesStore } from '@/stores/globalRules'
import { useNodesStore } from '@/stores/nodes'
import { globalCounts, inheritedCounts, inheritsGlobal, inheritsNode, nodeIdOf } from '@/utils/layers'

const props = defineProps<{ device: Device, saving: 'node' | 'global' | null }>()
const emit = defineEmits<{ change: [patch: { inheritNodeRules?: boolean, inheritGlobalRules?: boolean }] }>()

const nodesStore = useNodesStore()
const globalStore = useGlobalRulesStore()
void nodesStore.ensure()
void globalStore.ensure()

const nodeId = computed(() => nodeIdOf(props.device.defaultOutbound))
const node = computed(() => nodesStore.nodes.find(n => n.id === nodeId.value))
const nodeRuleCount = computed(() => (node.value?.rules ?? []).filter(r => r.enabled).length)
const counts = computed(() => inheritedCounts(props.device, nodesStore.nodes, globalStore.rules))
/** all enabled global rules, by stage, with this device's exclusions */
const all = computed(() => globalCounts(globalStore.rules, props.device.excludedGlobalRules))

const globalHint = computed(() => {
  const g = all.value
  const total = g.pre + g.global + g.excluded
  if (!total)
    return '还没有全局规则。'
  const parts = [`前置 ${g.pre} 条（排在设备例外之前）`, `后置 ${g.global} 条（排在之后）`]
  return `全局规则共 ${total} 条：${parts.join('，')}${g.excluded ? `，这台设备不用 ${g.excluded} 条` : ''}。`
})
const totalText = computed(() => {
  const c = counts.value
  const n = c.pre + c.node + c.global
  const parts: string[] = []
  if (c.pre)
    parts.push(`前置 ${c.pre}`)
  if (c.node)
    parts.push(`节点 ${c.node}`)
  if (c.global)
    parts.push(`后置 ${c.global}`)
  return `当前继承 ${n} 条规则${parts.length > 1 ? `（${parts.join(' + ')}）` : ''}。`
})

const nodeHint = computed(() => {
  if (nodeId.value === null)
    return '默认出口不是节点，没有节点规则可继承。'
  if (!node.value)
    return '默认出口的节点已不存在。'
  return nodeRuleCount.value
    ? `「${node.value.name}」有 ${nodeRuleCount.value} 条节点规则。`
    : `「${node.value.name}」还没有节点规则。`
})
</script>

<template>
  <SectionCard title="继承规则" description="顺序：前置全局规则 → 设备自己的例外 → 规则方案 → 节点规则 → 后置全局规则 → 默认出口">
    <div class="sy-inh">
      <div class="min-w-0">
        <div class="font-500 text-body">
          继承节点规则
        </div>
        <div class="text-caption sy-inh-hint">
          {{ nodeHint }}
          <router-link v-if="node" :to="{ name: 'nodes', query: { rules: String(node.id) } }">
            编辑
          </router-link>
        </div>
      </div>
      <a-switch
        :checked="inheritsNode(device)"
        :loading="saving === 'node'"
        aria-label="继承节点规则"
        @change="(v: unknown) => emit('change', { inheritNodeRules: !!v })"
      />
    </div>
    <div class="sy-inh">
      <div class="min-w-0">
        <div class="font-500 text-body">
          继承全局规则
        </div>
        <div class="text-caption sy-inh-hint">
          {{ globalHint }}
          <router-link :to="{ name: 'rules' }">
            编辑
          </router-link>
        </div>
      </div>
      <a-switch
        :checked="inheritsGlobal(device)"
        :loading="saving === 'global'"
        aria-label="继承全局规则"
        @change="(v: unknown) => emit('change', { inheritGlobalRules: !!v })"
      />
    </div>
    <div class="text-caption sy-inh-hint mt-2">
      {{ totalText }}关闭后立即生效。
      <template v-if="all.excluded">
        已排除的全局规则可在「诊断 → 查看完整生效顺序」里恢复。
      </template>
      <template v-else>
        只想跳过某几条全局规则？在「诊断 → 查看完整生效顺序」里点「这台设备不用」。
      </template>
    </div>
  </SectionCard>
</template>

<style scoped>
.sy-inh-hint {
  color: var(--sy-faint);
}
.sy-inh:first-child {
  border-top: 0;
}
.sy-inh {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 8px 0;
  border-top: 1px solid var(--sy-line);
}
</style>
