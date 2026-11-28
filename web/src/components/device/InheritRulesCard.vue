<script setup lang="ts">
import type { Device } from '@/api/types'
import { computed } from 'vue'
import { useGlobalRulesStore } from '@/stores/globalRules'
import { useNodesStore } from '@/stores/nodes'
import { inheritedCounts, inheritsGlobal, inheritsNode, nodeIdOf } from '@/utils/layers'

const props = defineProps<{ device: Device, saving: 'node' | 'global' | null }>()
const emit = defineEmits<{ change: [patch: { inheritNodeRules?: boolean, inheritGlobalRules?: boolean }] }>()

const nodesStore = useNodesStore()
const globalStore = useGlobalRulesStore()
void nodesStore.ensure()
void globalStore.ensure()

const nodeId = computed(() => nodeIdOf(props.device.defaultOutbound))
const node = computed(() => nodesStore.nodes.find(n => n.id === nodeId.value))
const nodeRuleCount = computed(() => (node.value?.rules ?? []).filter(r => r.enabled).length)
const globalCount = computed(() => globalStore.rules.filter(r => r.enabled).length)
const counts = computed(() => inheritedCounts(props.device, nodesStore.nodes, globalStore.rules))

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
  <a-card title="继承规则" variant="borderless">
    <div class="text-[12.5px] color-ant-text-secondary mb-3 leading-5">
      设备自己的规则最优先，然后依次检查默认出口节点的规则、全局规则，最后走默认出口。
    </div>
    <div class="sy-inh">
      <div class="min-w-0">
        <div class="font-500 text-[13.5px]">
          继承节点规则
        </div>
        <div class="text-[12px] color-ant-text-tertiary">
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
        <div class="font-500 text-[13.5px]">
          继承全局规则
        </div>
        <div class="text-[12px] color-ant-text-tertiary">
          {{ globalCount ? `全局规则共 ${globalCount} 条。` : '还没有全局规则。' }}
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
    <div class="text-[12px] color-ant-text-tertiary mt-2">
      当前继承 {{ counts.node + counts.global }} 条规则。关闭后立即生效。
    </div>
  </a-card>
</template>

<style scoped>
.sy-inh {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 8px 0;
  border-top: 1px solid var(--sy-line);
}
</style>
