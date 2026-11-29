<script setup lang="ts">
import type { Node, Rule } from '@/api/types'
import { computed, ref, watch } from 'vue'
import { nodesApi } from '@/api'
import RuleEditor from '@/components/device/RuleEditor.vue'
import MergeOrder from '@/components/rules/MergeOrder.vue'
import { useAction } from '@/composables/useAsync'
import { useLeaveGuard } from '@/composables/useLeaveGuard'
import { useDevicesStore } from '@/stores/devices'
import { useNodesStore } from '@/stores/nodes'
import { devicesOnNode } from '@/utils/layers'
import { nodeRef } from '@/utils/outbound'

/** Edit a node's rules (v0.4): applied to devices whose 默认出口 is this node. */
const props = defineProps<{ node: Node | null }>()
const open = defineModel<boolean>('open', { required: true })

const nodesStore = useNodesStore()
const devicesStore = useDevicesStore()

const dirty = ref(false)
watch(open, (v) => {
  if (v) {
    dirty.value = false
    void devicesStore.ensure()
  }
})

const saveAction = useAction(async (rules: Rule[]) => {
  if (!props.node)
    return
  const res = await nodesApi.saveRules(props.node.id, rules)
  nodesStore.upsert(res.node)
})

const users = computed(() => props.node ? devicesOnNode(devicesStore.devices, props.node.id) : { inheriting: [], optedOut: [] })

// unsaved rules: ask before closing the drawer or leaving the page
const { confirmDiscard } = useLeaveGuard(computed(() => open.value && dirty.value))
async function close() {
  if (await confirmDiscard())
    open.value = false
}
</script>

<template>
  <a-drawer
    :open="open"
    :title="node ? `节点规则 · ${node.name}` : '节点规则'"
    :size="760"
    destroy-on-hidden
    :mask-closable="!dirty"
    @close="close"
  >
    <template v-if="node">
      <a-alert type="info" show-icon class="mb-4">
        <template #title>
          这些规则只对「默认出口」是「{{ node.name }}」的设备生效
        </template>
        <template #description>
          <div class="grid gap-2">
            <span>适合写「谁走这个节点，谁就这样分流」，比如走香港节点时 Netflix 直连、拦截广告。设备自己的规则仍然优先。</span>
            <MergeOrder current="node" />
          </div>
        </template>
      </a-alert>

      <div class="mb-4">
        <div class="text-body-sm font-500 mb-1.5">
          会用到这些规则的设备（{{ users.inheriting.length }}）
        </div>
        <div v-if="users.inheriting.length" class="flex flex-wrap gap-1.5">
          <router-link v-for="d in users.inheriting" :key="d.id" :to="{ name: 'device', params: { id: d.id } }" class="sy-chip sy-chip-accent">
            {{ d.name }}
          </router-link>
        </div>
        <div v-else class="text-body-sm text-sy-faint">
          暂时没有设备的默认出口是这个节点，规则会先保存，等有设备用它时自动生效。
        </div>
        <div v-if="users.optedOut.length" class="mt-2 flex flex-wrap items-center gap-1.5 text-caption text-sy-faint">
          <span>默认出口是它、但关闭了「继承节点规则」：</span>
          <router-link v-for="d in users.optedOut" :key="d.id" :to="{ name: 'device', params: { id: d.id } }" class="sy-chip sy-chip-plain">
            {{ d.name }}
          </router-link>
        </div>
      </div>

      <RuleEditor
        bare
        context="node"
        :rules="node.rules ?? []"
        :default-outbound="nodeRef(node.id)"
        :saving="saveAction.pending.value"
        @save="saveAction.exec"
        @dirty-change="v => (dirty = v)"
      />
    </template>
  </a-drawer>
</template>
