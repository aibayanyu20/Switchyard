<script setup lang="ts">
import type { Rule } from '@/api/types'
import { computed, onMounted, ref, useTemplateRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ApiError, nodesApi } from '@/api'
import MergeOrder from '@/components/rules/MergeOrder.vue'
import RulesWorkbench from '@/components/rules/RulesWorkbench.vue'
import ListSkeleton from '@/components/ui/ListSkeleton.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useAction } from '@/composables/useAsync'
import { useLeaveGuard } from '@/composables/useLeaveGuard'
import { useDevicesStore } from '@/stores/devices'
import { useNodesStore } from '@/stores/nodes'
import { confirmOverwrite } from '@/utils/feedback'
import { devicesOnNode } from '@/utils/layers'
import { nodeRef } from '@/utils/outbound'
import { sameSavedRules } from '@/utils/ruleItems'

/** v0.16 节点规则 page (was NodeRulesDrawer): applied to devices whose 默认出口 is this node. */
const props = defineProps<{ id: number }>()

const route = useRoute()
const router = useRouter()
const nodesStore = useNodesStore()
const devicesStore = useDevicesStore()
onMounted(() => {
  void nodesStore.ensure()
  void devicesStore.ensure()
})

const node = computed(() => nodesStore.nodes.find(n => n.id === props.id) ?? null)
const notFound = computed(() => nodesStore.loaded && !node.value)
const users = computed(() => devicesOnNode(devicesStore.devices, props.id))
const latency = computed(() => {
  const ms = node.value?.latencyMs
  if (ms === null || ms === undefined)
    return '还没测速'
  return ms < 0 ? '测速失败' : `${ms} ms`
})

// ?view=code|visual (deep link); the workbench may refuse a switch and puts the old value back
const viewQuery = computed<'visual' | 'code' | undefined>({
  get: () => (route.query.view === 'code' ? 'code' : route.query.view === 'visual' ? 'visual' : undefined),
  set: (v) => { void router.replace({ query: { ...route.query, view: v } }) },
})

const dirty = ref(false)
useLeaveGuard(dirty)

const rulesProblems = ref<string[]>([])
const editor = useTemplateRef<InstanceType<typeof RulesWorkbench>>('editor')
const saveAction = useAction(async (rules: Rule[], base: readonly Rule[]) => {
  try {
    const now = ((await nodesApi.list()).nodes ?? []).find(n => n.id === props.id)
    if (now && !sameSavedRules(base, now.rules ?? [], 'node')) {
      nodesStore.upsert(now)
      if (!await confirmOverwrite('节点规则'))
        return
    }
    const res = await nodesApi.saveRules(props.id, rules)
    nodesStore.upsert(res.node)
    await editor.value?.adopt()
    rulesProblems.value = []
  }
  catch (e) {
    rulesProblems.value = e instanceof ApiError ? e.problems : []
    throw e
  }
})
watch(() => JSON.stringify(node.value?.rules ?? []), () => {
  rulesProblems.value = []
})
</script>

<template>
  <div>
    <PageHeader
      :title="node ? `节点规则 · ${node.name}` : '节点规则'"
      sub="只对「默认出口」是这个节点的设备生效；设备自己的分流规则仍然优先。"
      :back="{ name: 'nodes' }"
    />
    <a-result v-if="notFound" status="404" title="节点不存在" sub-title="它可能已被删除。">
      <template #extra>
        <RouterLink :to="{ name: 'nodes' }">
          <a-button type="primary">
            返回节点列表
          </a-button>
        </RouterLink>
      </template>
    </a-result>
    <ListSkeleton v-else-if="!node" :rows="3" />
    <template v-else>
      <div class="sy-nr-meta text-body-sm">
        <span class="sy-chip">{{ node.protocol }}</span>
        <span :class="{ 'sy-nr-off': !node.enabled }">{{ node.enabled ? '已启用' : '已停用' }}</span>
        <span>· {{ latency }}</span>
      </div>
      <RulesWorkbench
        ref="editor"
        :key="node.id"
        v-model:view="viewQuery"
        scope="node"
        :label="node.name"
        :rules="node.rules ?? []"
        :default-outbound="nodeRef(node.id)"
        :saving="saveAction.pending.value"
        :server-problems="rulesProblems"
        subtitle="适合写「谁走这个节点，谁就这样分流」，比如走香港节点时 Netflix 直连、拦截广告。"
        @save="saveAction.exec"
        @dirty-change="(v: boolean) => (dirty = v)"
      >
        <template #side>
          <SectionCard :title="`用到这些规则的设备（${users.inheriting.length}）`">
            <div v-if="users.inheriting.length" class="flex flex-wrap gap-1.5">
              <RouterLink v-for="d in users.inheriting" :key="d.id" :to="{ name: 'device', params: { id: d.id } }" class="sy-chip sy-chip-accent">
                {{ d.name }}
              </RouterLink>
            </div>
            <div v-else class="text-body-sm text-sy-faint">
              暂时没有设备的默认出口是这个节点，规则会先保存，等有设备用它时自动生效。
            </div>
            <div v-if="users.optedOut.length" class="mt-2 flex flex-wrap items-center gap-1.5 text-caption text-sy-faint">
              <span>默认出口是它、但关闭了「继承节点规则」：</span>
              <RouterLink v-for="d in users.optedOut" :key="d.id" :to="{ name: 'device', params: { id: d.id } }" class="sy-chip sy-chip-plain">
                {{ d.name }}
              </RouterLink>
            </div>
          </SectionCard>
          <SectionCard title="规则怎么生效？" collapsible :default-open="false">
            <MergeOrder current="node" />
          </SectionCard>
        </template>
      </RulesWorkbench>
    </template>
  </div>
</template>

<style scoped>
.sy-nr-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin: -4px 0 16px;
  color: var(--sy-muted);
}
.sy-nr-off {
  color: var(--sy-faint);
}
</style>
