<script setup lang="ts">
import type { NodeBatchAction, Node } from '@/api/types'
import type { ListView } from '@/components/common/ListToolbar.vue'
import type { NodeFilter } from '@/utils/cards'
import { ImportOutlined, PlusOutlined, ThunderboltOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { nodesApi, settingsApi } from '@/api'
import ListToolbar from '@/components/common/ListToolbar.vue'
import ImportDrawer from '@/components/nodes/ImportDrawer.vue'
import NodeCardGrid from '@/components/nodes/NodeCardGrid.vue'
import NodeEditModal from '@/components/nodes/NodeEditModal.vue'
import NodeFilters from '@/components/nodes/NodeFilters.vue'
import NodeRulesDrawer from '@/components/nodes/NodeRulesDrawer.vue'
import NodesEmpty from '@/components/nodes/NodesEmpty.vue'
import NodeTable from '@/components/nodes/NodeTable.vue'
import { useClipboard } from '@/composables/useClipboard'
import { useNow } from '@/composables/useNow'
import { useDevicesStore } from '@/stores/devices'
import { useGlobalRulesStore } from '@/stores/globalRules'
import { useNodesStore } from '@/stores/nodes'
import { useStatusStore } from '@/stores/status'
import { notifyBatch } from '@/utils/batch'
import { matchNodeFilter, nodeUsage } from '@/utils/cards'
import { feedback } from '@/utils/feedback'
import { layeredNodeRefs } from '@/utils/layers'

const nodesStore = useNodesStore()
const devicesStore = useDevicesStore()
const globalStore = useGlobalRulesStore()
const statusStore = useStatusStore()
const { nodes, loading, sources, protocols } = storeToRefs(nodesStore)
const { copy } = useClipboard()
const now = useNow()

const view = ref<ListView>('card')
const status = ref<NodeFilter>('all')
const source = ref<string>()
const protocol = ref<string>()
const keyword = ref('')
const selected = ref<number[]>([])
const busyId = ref<number | null>(null)
const batchBusy = ref<NodeBatchAction | null>(null)
const testing = ref(new Set<number>())
const importOpen = ref(false)
const editOpen = ref(false)
const editing = ref<Node | null>(null)

const filterOptions = [
  { label: '全部', value: 'all' },
  { label: '可用', value: 'ok' },
  { label: '超时', value: 'timeout' },
  { label: '已停用', value: 'disabled' },
]

onMounted(() => {
  void nodesStore.load()
  // always refresh: "被使用" must reflect the latest device rules
  void devicesStore.load()
  // global rules referencing a node also block its deletion
  void globalStore.load()
  void loadRuleSetDetour()
})

// the server also refuses to delete the node set as 规则集下载出口, so count it as a user
const ruleSetDetour = ref<string | null>(null)
async function loadRuleSetDetour() {
  try {
    ruleSetDetour.value = (await settingsApi.get()).settings.ruleSetDetour
  }
  catch {}
}

// /nodes?import=1 (linked from the onboarding checklist / pickers) opens the import drawer
const route = useRoute()
const router = useRouter()
watch(() => route.query.import, (v) => {
  if (v === undefined)
    return
  importOpen.value = true
  const { import: _drop, ...rest } = route.query
  void router.replace({ query: rest })
}, { immediate: true })

// /nodes?rules=<id> (from a device's 生效规则 / 继承规则) opens that node's rule drawer
const rulesOpen = ref(false)
const rulesNodeId = ref<number | null>(null)
const rulesNode = computed(() => nodes.value.find(n => n.id === rulesNodeId.value) ?? null)
function openRules(n: Node) {
  rulesNodeId.value = n.id
  rulesOpen.value = true
}
watch(() => [route.query.rules, nodesStore.loaded] as const, ([v, loaded]) => {
  if (v === undefined || !loaded)
    return
  const id = Number(v)
  if (nodes.value.some(n => n.id === id)) {
    rulesNodeId.value = id
    rulesOpen.value = true
  }
  const { rules: _drop, ...rest } = route.query
  void router.replace({ query: rest })
}, { immediate: true })

const empty = computed(() => nodesStore.loaded && !nodes.value.length)
/** devices + rule-set detour + other nodes' rules + global rules (all block deletion server-side) */
const usage = computed(() => {
  const m = nodeUsage(devicesStore.devices, ruleSetDetour.value)
  for (const [id, who] of layeredNodeRefs(nodes.value, globalStore.rules))
    m.set(id, [...(m.get(id) ?? []), ...who])
  return m
})

/** after an import, measure latency right away so pickers can recommend the fastest node */
function onImported(count: number) {
  void statusStore.load()
  if (count > 0)
    void testLatency([])
}

const filtered = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  return nodes.value.filter(n =>
    matchNodeFilter(n, status.value)
    && (source.value === undefined || n.source === source.value)
    && (protocol.value === undefined || n.protocol === protocol.value)
    && (!kw || n.name.toLowerCase().includes(kw) || n.server.toLowerCase().includes(kw)),
  )
})
const visibleIds = computed(() => filtered.value.map(n => n.id))

// selection only ever covers visible nodes (filter changes and deletions drop the rest)
watch(visibleIds, (ids) => {
  const vis = new Set(ids)
  if (selected.value.some(id => !vis.has(id)))
    selected.value = selected.value.filter(id => vis.has(id))
})

const nameOf = (id: number) => nodes.value.find(n => n.id === id)?.name

async function testLatency(ids: number[]) {
  const target = ids.length ? ids : nodes.value.filter(n => n.enabled).map(n => n.id)
  testing.value = new Set([...testing.value, ...target])
  try {
    const res = await nodesApi.latency(ids)
    nodesStore.applyLatency(res.results ?? [])
    const ok = (res.results ?? []).filter(r => r.latencyMs >= 0).length
    feedback.message.success(`测速完成：${ok} / ${res.results?.length ?? 0} 可用`)
  }
  catch {}
  finally {
    const left = new Set(testing.value)
    for (const id of target)
      left.delete(id)
    testing.value = left
  }
}

async function toggle(n: Node, enabled: boolean) {
  busyId.value = n.id
  try {
    const res = await nodesApi.update(n.id, { name: n.name, source: n.source, outbound: n.outbound, enabled })
    nodesStore.upsert(res.node)
    void statusStore.load()
  }
  catch {}
  finally {
    busyId.value = null
  }
}

async function remove(n: Node) {
  try {
    await nodesApi.remove(n.id)
    nodesStore.remove(n.id)
    void statusStore.load()
  }
  catch {}
}

const VERB: Record<NodeBatchAction, string> = { enable: '启用', disable: '停用', delete: '删除' }

async function batch(action: NodeBatchAction) {
  const ids = [...selected.value]
  if (!ids.length)
    return
  batchBusy.value = action
  try {
    const res = await nodesApi.batch(ids, action)
    notifyBatch(res, VERB[action], nameOf)
    if (action === 'delete') {
      for (const id of res.done ?? [])
        nodesStore.remove(id)
    }
    else {
      await nodesStore.load()
    }
    selected.value = selected.value.filter(id => (res.failed ?? []).some(f => f.id === id))
    void statusStore.load()
  }
  catch {}
  finally {
    batchBusy.value = null
  }
}

function openEdit(n: Node | null) {
  editing.value = n
  editOpen.value = true
}
</script>

<template>
  <div class="page-head">
    <h2 class="page-title">
      节点
    </h2>
    <span class="page-sub">节点 = 你购买或自建的代理服务器，设备通过它访问外网</span>
    <span class="flex-1" />
    <a-space wrap>
      <a-button :loading="testing.size > 0 && !selected.length" @click="testLatency([])">
        <template #icon>
          <ThunderboltOutlined />
        </template>
        全部测速
      </a-button>
      <a-button @click="openEdit(null)">
        <template #icon>
          <PlusOutlined />
        </template>
        手动添加
      </a-button>
      <a-button type="primary" @click="importOpen = true">
        <template #icon>
          <ImportOutlined />
        </template>
        导入节点
      </a-button>
    </a-space>
  </div>
  <NodesEmpty v-if="empty" @import="importOpen = true" @create="openEdit(null)" />
  <template v-else>
    <ListToolbar
      v-model:view="view"
      v-model:filter="status"
      v-model:selected="selected"
      title="节点列表"
      :count="nodes.length"
      :filter-options="filterOptions"
      :visible-ids="visibleIds"
      storage-key="nodes"
    >
      <template #filters>
        <NodeFilters v-model:source="source" v-model:protocol="protocol" v-model:keyword="keyword" :sources="sources" :protocols="protocols" />
        <span class="flex-1" />
        <span class="text-[12.5px] color-ant-text-tertiary">显示 {{ filtered.length }} / {{ nodes.length }}</span>
      </template>
      <template #batch>
        <a-button size="small" :loading="testing.size > 0 && !!selected.length" @click="testLatency(selected)">
          测速
        </a-button>
        <a-button size="small" :loading="batchBusy === 'enable'" @click="batch('enable')">
          启用
        </a-button>
        <a-button size="small" :loading="batchBusy === 'disable'" @click="batch('disable')">
          停用
        </a-button>
        <a-popconfirm :title="`删除所选 ${selected.length} 个节点？`" description="正被设备或规则使用的节点会保留并提示原因。" ok-text="删除" :ok-button-props="{ danger: true }" @confirm="batch('delete')">
          <a-button size="small" danger :loading="batchBusy === 'delete'">
            删除
          </a-button>
        </a-popconfirm>
      </template>
    </ListToolbar>
    <template v-if="view === 'card'">
      <a-skeleton v-if="loading && !nodesStore.loaded" active />
      <a-empty v-else-if="!filtered.length" description="没有符合条件的节点" class="py-10" />
      <NodeCardGrid
        v-else
        v-model:selected="selected"
        :nodes="filtered"
        :usage="usage"
        :testing="testing"
        :busy-id="busyId"
        :now="now"
        @edit="openEdit"
        @remove="remove"
        @toggle="toggle"
        @test="n => testLatency([n.id])"
        @copy="n => copy(n.shareLink, '分享链接')"
        @rules="openRules"
      />
    </template>
    <a-card v-else variant="borderless" :styles="{ body: { padding: 0 } }">
      <NodeTable
        v-model:selected="selected"
        :nodes="filtered"
        :loading="loading"
        :busy-id="busyId"
        :testing="testing"
        @edit="openEdit"
        @remove="remove"
        @toggle="toggle"
        @rules="openRules"
      />
    </a-card>
  </template>
  <NodeRulesDrawer v-model:open="rulesOpen" :node="rulesNode" />
  <ImportDrawer v-model:open="importOpen" @imported="onImported" />
  <NodeEditModal v-model:open="editOpen" :node="editing" @saved="statusStore.load()" />
</template>
