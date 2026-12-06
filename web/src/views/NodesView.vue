<script setup lang="ts">
import type { NodeBatchAction, Node, NodeLiveStat, NodesLive } from '@/api/types'
import type { ListView } from '@/components/common/ListToolbar.vue'
import type { NodeFilter } from '@/utils/cards'
import type { RelayFilter } from '@/utils/relay'
import { DownOutlined, FilterOutlined, GlobalOutlined, PlusOutlined, RightOutlined, ThunderboltOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, onMounted, provide, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { nodesApi, settingsApi } from '@/api'
import ListToolbar from '@/components/common/ListToolbar.vue'
import AddNodeDialog from '@/components/nodes/AddNodeDialog.vue'
import NodeCardGrid from '@/components/nodes/NodeCardGrid.vue'
import NodeFilters from '@/components/nodes/NodeFilters.vue'
import NodeTable from '@/components/nodes/NodeTable.vue'
import { groupNodesBySource, orderTwins } from '@/components/nodes/nodeUtils'
import RelaySelect from '@/components/relays/RelaySelect.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import ListSkeleton from '@/components/ui/ListSkeleton.vue'
import LoadError from '@/components/ui/LoadError.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import { useClipboard } from '@/composables/useClipboard'
import { useLiveTopic } from '@/composables/useLive'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useNow } from '@/composables/useNow'
import { useDevicesStore } from '@/stores/devices'
import { useGlobalRulesStore } from '@/stores/globalRules'
import { useNodesStore } from '@/stores/nodes'
import { useAdvancedForced, usePrefsStore } from '@/stores/prefs'
import { useRelaysStore } from '@/stores/relays'
import { useStatusStore } from '@/stores/status'
import { useUiStore } from '@/stores/ui'
import { notifyBatch } from '@/utils/batch'
import { matchNodeFilter, nodeUsage, selectAllState, toggleIds } from '@/utils/cards'
import { feedback } from '@/utils/feedback'
import { layeredNodeRefs } from '@/utils/layers'
import { matchRelayFilter } from '@/utils/relay'
import { NODE_LIVE_KEY, nodeRef, todayTotal } from '@/utils/traffic'

const nodesStore = useNodesStore()
const devicesStore = useDevicesStore()
const globalStore = useGlobalRulesStore()
const statusStore = useStatusStore()
const relaysStore = useRelaysStore()
const prefs = usePrefsStore()
const ui = useUiStore()
const { nodes, loading, sources, protocols, testing } = storeToRefs(nodesStore)
const { copy } = useClipboard()
const now = useNow()
const route = useRoute()
const router = useRouter()
/** the table is desktop-only */
const wide = useMediaQuery('(min-width: 992px)')

const view = ref<ListView>('card')
const status = ref<NodeFilter>('all')
const source = ref<string>()
const protocol = ref<string>()
const query = ref('')
const relayFilter = ref<RelayFilter>()
const filtersOpen = ref(false)
/** 设置中转… popover */
const relayPickOpen = ref(false)
const relayPick = ref<number>()
const selected = ref<number[]>([])
const busyId = ref<number | null>(null)
const batchBusy = ref<NodeBatchAction | null>(null)
const editOpen = ref(false)
const editing = ref<Node | null>(null)

/** 默认 (by source group) or 按流量 (today's bytes, busiest first) */
type NodeSort = 'default' | 'traffic'
const sortBy = ref<NodeSort>('default')
const sortOptions = [
  { label: '默认排序', value: 'default' },
  { label: '按今日流量', value: 'traffic' },
]

// v0.16 live per-node traffic: one map per push, shared with every card (inject) and the table
const { data: nodesLive } = useLiveTopic<NodesLive>('nodes')
const liveMap = shallowRef<Record<string, NodeLiveStat> | null>(null)
/** what 按今日流量 sorts by: taken when the sort is picked (or at the first push) */
const trafficSnapshot = shallowRef<Record<string, NodeLiveStat> | null>(null)
watch(nodesLive, (v) => {
  liveMap.value = v?.available ? (v.nodes ?? {}) : null
  if (sortBy.value === 'traffic' && !trafficSnapshot.value)
    trafficSnapshot.value = liveMap.value
}, { immediate: true })
provide(NODE_LIVE_KEY, liveMap)
watch(sortBy, (v) => {
  trafficSnapshot.value = v === 'traffic' ? liveMap.value : null
})

const filterOptions = [
  { label: '全部', value: 'all' },
  { label: '可用', value: 'ok' },
  { label: '超时', value: 'timeout' },
  { label: '已停用', value: 'disabled' },
]

onMounted(() => {
  void nodesStore.load()
  // always refresh: 「谁在用」 must reflect the latest device rules
  void devicesStore.load()
  // global rules referencing a node also block its deletion
  void globalStore.load()
  void loadRuleSetDetour()
  void relaysStore.load().catch(() => {})
})

// default view: the table once there are many nodes (unless the user picked one before)
const savedView = (() => {
  try {
    return !!localStorage.getItem('sy-view:nodes')
  }
  catch {
    return false
  }
})()
watch(() => nodesStore.loaded, (loaded) => {
  if (loaded && !savedView && wide.value && nodes.value.length >= 20)
    view.value = 'table'
}, { immediate: true })
const shownView = computed<ListView>(() => (wide.value ? view.value : 'card'))

// the server also refuses to delete the node set as 规则集下载出口, so count it as a user
const ruleSetDetour = ref<string | null>(null)
async function loadRuleSetDetour() {
  try {
    ruleSetDetour.value = (await settingsApi.get()).settings.ruleSetDetour
  }
  catch {}
}

// /nodes?import=1 (onboarding, pickers) opens the global 添加节点 dialog
watch(() => route.query.import, (v) => {
  if (v === undefined)
    return
  ui.openAddNode('paste')
  const { import: _drop, ...rest } = route.query
  void router.replace({ query: rest })
}, { immediate: true })
// nodes imported through the global dialog: refresh health / counts
watch(() => ui.lastImport, () => void statusStore.load())

// v0.16: node rules are their own page; /nodes?rules=<id> (from a device's 生效规则 / 继承规则) goes there
function openRules(n: Node) {
  void router.push({ name: 'node-rules', params: { id: n.id } })
}
watch(() => route.query.rules, (v) => {
  if (v === undefined)
    return
  const id = Number(v)
  if (Number.isInteger(id) && id > 0) {
    void router.replace({ name: 'node-rules', params: { id } })
    return
  }
  const { rules: _drop, ...rest } = route.query
  void router.replace({ query: rest })
}, { immediate: true })

const usesRules = () => nodes.value.some(n => !!n.rules?.length)
const advancedForced = useAdvancedForced(usesRules)

const empty = computed(() => nodesStore.loaded && !nodes.value.length)
const loadError = computed(() => (nodesStore.error && !nodesStore.loaded ? nodesStore.error : null))
/** devices + rule-set detour + other nodes' rules + global rules (all block deletion server-side) */
const usage = computed(() => {
  const m = nodeUsage(devicesStore.devices, ruleSetDetour.value)
  for (const [id, who] of layeredNodeRefs(nodes.value, globalStore.rules))
    m.set(id, [...(m.get(id) ?? []), ...who])
  return m
})

const filtered = computed(() => {
  const kw = query.value.trim().toLowerCase()
  const list = nodes.value.filter(n =>
    matchNodeFilter(n, status.value)
    && (source.value === undefined || n.source === source.value)
    && (protocol.value === undefined || n.protocol === protocol.value)
    && matchRelayFilter(n, relayFilter.value)
    && (!kw || n.name.toLowerCase().includes(kw) || n.server.toLowerCase().includes(kw)),
  )
  if (sortBy.value !== 'traffic')
    return list
  // a snapshot of today's bytes at the time the sort is picked / the list changes; a live
  // re-sort every 2 s would make cards jump under the pointer
  const today = new Map(list.map(n => [n.id, todayTotal(trafficSnapshot.value?.[nodeRef(n.id)])]))
  return [...list].sort((a, b) => (today.get(b.id) ?? 0) - (today.get(a.id) ?? 0))
})
// v0.30: in the default order each 直连 twin sits right after its node behind the relay
const ordered = computed(() => (sortBy.value === 'default' ? orderTwins(filtered.value) : filtered.value))
const visibleIds = computed(() => ordered.value.map(n => n.id))
const groups = computed(() => groupNodesBySource(ordered.value))
// 按分组勾选: per-group checkbox state (a group only holds visible nodes)
const groupSel = computed(() => new Map(groups.value.map(g => [g.source, selectAllState(g.nodes.map(n => n.id), selected.value)])))
function selectGroup(list: Node[], on: boolean) {
  selected.value = toggleIds(selected.value, list.map(n => n.id), on)
}
const extraFilters = computed(() => [source.value, protocol.value, relayFilter.value].filter(v => v !== undefined && v !== 'all').length)

// collapsed group headers (by source)
const collapsed = ref(new Set<string>())
function toggleGroup(src: string) {
  const s = new Set(collapsed.value)
  if (s.has(src))
    s.delete(src)
  else s.add(src)
  collapsed.value = s
}

// selection only ever covers visible nodes (filter changes and deletions drop the rest)
watch(visibleIds, (ids) => {
  const vis = new Set(ids)
  if (selected.value.some(id => !vis.has(id)))
    selected.value = selected.value.filter(id => vis.has(id))
})

const nameOf = (id: number) => nodes.value.find(n => n.id === id)?.name
const enabledCount = computed(() => nodes.value.filter(n => n.enabled).length)

async function testLatency(ids: number[]) {
  try {
    const { ok, bad } = await nodesStore.testLatency(ids)
    feedback.message.success(`测速完成：${ok} / ${ok + bad} 可用`)
  }
  catch {}
}
function testGroup(list: Node[]) {
  const ids = list.filter(n => n.enabled).map(n => n.id)
  if (ids.length)
    void testLatency(ids)
}

async function toggle(n: Node, enabled: boolean) {
  busyId.value = n.id
  try {
    // relayId absent = keep the stored one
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

const VERB: Record<NodeBatchAction, string> = { enable: '启用', disable: '停用', delete: '删除', setRelay: '设置中转', clearRelay: '取消中转' }

async function batch(action: NodeBatchAction, relayId?: number) {
  const ids = [...selected.value]
  if (!ids.length)
    return
  batchBusy.value = action
  try {
    const res = await nodesApi.batch(ids, action, relayId)
    notifyBatch(res, VERB[action], nameOf)
    if (action === 'setRelay' || action === 'clearRelay') {
      relayPickOpen.value = false
      void relaysStore.load().catch(() => {})
    }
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

function openEdit(n: Node) {
  editing.value = n
  editOpen.value = true
}

const addMenu = computed(() => ({
  items: [
    // v0.31: with 我的服务器, the two ways of the 添加节点 dialog right away
    ...(relaysStore.relays.length ? [{ key: 'server', label: '在我的服务器上加一个协议' }, { key: 'route', label: '给服务器多加一条中转线路' }] : []),
    { key: 'manual', label: '手动填写' },
    { key: 'relay', label: '从中转机部署' },
  ],
  onClick: ({ key }: { key: string | number }) => {
    if (key === 'manual')
      ui.openAddNode('manual')
    else if (key === 'server')
      ui.openAddNode('server')
    else if (key === 'route')
      ui.openAddNode('relay')
    else void router.push({ name: 'relays' })
  },
}))

function groupTitle(g: { label: string, nodes: Node[], fastestMs: number | null }): string {
  return `${g.label} · ${g.nodes.length} 个${g.fastestMs !== null ? ` · 最快 ${g.fastestMs} ms` : ''}`
}
</script>

<template>
  <PageHeader title="节点" sub="代理线路，设备从这里出去">
    <template v-if="nodes.length" #extra>
      <a-button :disabled="!enabledCount" :loading="testing.size > 0" @click="testLatency([])">
        <template #icon>
          <ThunderboltOutlined />
        </template>
        全部测速
      </a-button>
    </template>
    <template v-if="!empty" #primary>
      <a-space-compact>
        <a-button type="primary" @click="ui.openAddNode('choose')">
          <template #icon>
            <PlusOutlined />
          </template>
          添加节点
        </a-button>
        <a-dropdown :menu="addMenu" :trigger="['click']" placement="bottomRight">
          <a-button type="primary" aria-label="更多添加方式">
            <template #icon>
              <DownOutlined />
            </template>
          </a-button>
        </a-dropdown>
      </a-space-compact>
    </template>
  </PageHeader>

  <div v-if="advancedForced" class="text-caption text-sy-faint mb-3">
    检测到你用了高级规则，已自动显示高级功能
  </div>

  <LoadError v-if="loadError" :message="loadError" :loading="loading" @retry="nodesStore.load()" />
  <ListSkeleton v-else-if="!nodesStore.loaded && loading" :rows="3" />
  <EmptyState
    v-else-if="empty"
    :icon="GlobalOutlined"
    title="还没有节点"
    description="粘贴机场订阅或分享链接，就能添加线路"
  >
    <template #action>
      <a-button type="primary" size="large" @click="ui.openAddNode('paste')">
        添加节点
      </a-button>
    </template>
    <template #secondary>
      <a-button type="link" @click="ui.openAddNode('manual')">
        手动填写
      </a-button>
    </template>
  </EmptyState>
  <div v-else-if="nodesStore.loaded" class="sy-stack">
    <ListToolbar
      v-model:view="view"
      v-model:filter="status"
      v-model:selected="selected"
      v-model:query="query"
      title="节点"
      :count="nodes.length"
      :filter-options="filterOptions"
      :visible-ids="visibleIds"
      :hide-view-toggle="!wide"
      search-placeholder="搜索名称或服务器"
      storage-key="nodes"
    >
      <template #filters>
        <a-popover v-if="wide" v-model:open="filtersOpen" trigger="click" placement="bottomLeft" title="筛选">
          <template #content>
            <NodeFilters v-model:source="source" v-model:protocol="protocol" v-model:relay="relayFilter" :sources="sources" :protocols="protocols" :relays="relaysStore.relays" />
          </template>
          <a-button size="small" :type="extraFilters ? 'primary' : 'default'" :ghost="!!extraFilters">
            <template #icon>
              <FilterOutlined />
            </template>
            筛选{{ extraFilters ? ` · ${extraFilters}` : '' }}
          </a-button>
        </a-popover>
        <NodeFilters v-else v-model:source="source" v-model:protocol="protocol" v-model:relay="relayFilter" :sources="sources" :protocols="protocols" :relays="relaysStore.relays" />
        <a-select v-model:value="sortBy" :options="sortOptions" size="small" class="w-[120px]" aria-label="排序" />
        <span class="flex-1" />
        <span v-if="filtered.length !== nodes.length" class="text-caption text-sy-faint">显示 {{ filtered.length }} / {{ nodes.length }}</span>
      </template>
      <template #batch>
        <a-button size="small" :loading="testing.size > 0" @click="testLatency(selected)">
          测速
        </a-button>
        <a-button size="small" :loading="batchBusy === 'enable'" @click="batch('enable')">
          启用
        </a-button>
        <a-button size="small" :loading="batchBusy === 'disable'" @click="batch('disable')">
          停用
        </a-button>
        <a-popover v-if="relaysStore.relays.length" v-model:open="relayPickOpen" trigger="click" title="经由哪台中转机？">
          <template #content>
            <div class="grid gap-2 w-[260px]">
              <RelaySelect v-model:value="relayPick" none-label="" class="w-full" />
              <div class="text-caption text-sy-faint">
                所选节点的流量会先到中转机，再由中转机连到节点。
              </div>
              <div class="flex justify-end">
                <a-button type="primary" size="small" :disabled="!relayPick" :loading="batchBusy === 'setRelay'" @click="relayPick && batch('setRelay', relayPick)">
                  设置
                </a-button>
              </div>
            </div>
          </template>
          <a-button size="small" :loading="batchBusy === 'setRelay'">
            设置中转…
          </a-button>
        </a-popover>
        <a-popconfirm v-if="selected.some(id => nodes.find(n => n.id === id)?.relayId)" :title="`取消所选 ${selected.length} 个节点的中转？`" description="之后它们会直接连接。" ok-text="取消中转" @confirm="batch('clearRelay')">
          <a-button size="small" :loading="batchBusy === 'clearRelay'">
            取消中转
          </a-button>
        </a-popconfirm>
        <a-popconfirm :title="`删除所选 ${selected.length} 个节点？`" description="正被设备或规则使用的节点会保留并提示原因。" ok-text="删除" :ok-button-props="{ danger: true }" @confirm="batch('delete')">
          <a-button size="small" danger :loading="batchBusy === 'delete'">
            删除
          </a-button>
        </a-popconfirm>
      </template>
    </ListToolbar>

    <a-empty v-if="!filtered.length" description="没有符合条件的节点" class="py-10" />
    <template v-else-if="shownView === 'card'">
      <section v-for="g in groups" :key="g.source" class="sy-ng">
        <header class="sy-ng-head">
          <a-checkbox
            :checked="groupSel.get(g.source)?.checked"
            :indeterminate="groupSel.get(g.source)?.indeterminate"
            :aria-label="`选择分组「${g.label}」的全部 ${g.nodes.length} 个节点`"
            class="sy-ng-check"
            @change="(e: any) => selectGroup(g.nodes, !!e.target.checked)"
          />
          <button
            type="button"
            class="sy-ng-toggle"
            :aria-expanded="!collapsed.has(g.source)"
            @click="toggleGroup(g.source)"
          >
            <RightOutlined class="sy-ng-chev" :class="{ 'sy-ng-chev--open': !collapsed.has(g.source) }" aria-hidden="true" />
            <span class="text-body font-500 truncate">{{ groupTitle(g) }}</span>
          </button>
          <a-button type="link" size="small" class="px-0!" :disabled="!g.nodes.some(n => n.enabled) || g.nodes.some(n => testing.has(n.id))" @click="testGroup(g.nodes)">
            测速
          </a-button>
        </header>
        <NodeCardGrid
          v-show="!collapsed.has(g.source)"
          v-model:selected="selected"
          :nodes="g.nodes"
          :usage="usage"
          :testing="testing"
          :busy-id="busyId"
          :now="now"
          :advanced="prefs.advanced"
          @edit="openEdit"
          @remove="remove"
          @toggle="toggle"
          @test="n => testLatency([n.id])"
          @copy="n => copy(n.shareLink, '分享链接')"
          @rules="openRules"
        />
      </section>
    </template>
    <a-card v-else variant="borderless" :styles="{ body: { padding: 0 } }">
      <NodeTable
        v-model:selected="selected"
        :nodes="ordered"
        :groups="groups"
        :loading="loading"
        :busy-id="busyId"
        :testing="testing"
        :advanced="prefs.advanced"
        :live="liveMap"
        @edit="openEdit"
        @remove="remove"
        @toggle="toggle"
        @rules="openRules"
      />
    </a-card>
  </div>

  <AddNodeDialog v-model:open="editOpen" :node="editing" tab="manual" @saved="statusStore.load()" />
</template>

<style scoped>
.sy-ng {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.sy-ng-head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.sy-ng-check { flex: none; }
.sy-ng-toggle {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex: 1 1 auto;
  padding: 4px 0;
  border: 0;
  background: none;
  color: var(--sy-fg);
  font: inherit;
  text-align: start;
  cursor: pointer;
}
.sy-ng-chev {
  font-size: 12px;
  color: var(--sy-faint);
  transition: transform .2s ease-out;
}
.sy-ng-chev--open {
  transform: rotate(90deg);
}
</style>
