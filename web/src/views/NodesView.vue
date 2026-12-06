<script setup lang="ts">
import type { NodeBatchAction, Node, NodeLiveStat, NodesLive } from '@/api/types'
import type { ListView } from '@/components/common/ListToolbar.vue'
import type { NodeFilter } from '@/utils/cards'
import type { RelayFilter } from '@/utils/relay'
import type { Component } from 'vue'
import type { NodeSourceKind, SummaryPart } from '@/components/nodes/nodeUtils'
import { CloudDownloadOutlined, CloudServerOutlined, DownOutlined, EditOutlined, FilterOutlined, GlobalOutlined, LinkOutlined, PlusOutlined, RightOutlined, ThunderboltOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, onMounted, provide, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { nodesApi, settingsApi } from '@/api'
import ListToolbar from '@/components/common/ListToolbar.vue'
import AddNodeDialog from '@/components/nodes/AddNodeDialog.vue'
import NodeCardGrid from '@/components/nodes/NodeCardGrid.vue'
import NodeFilters from '@/components/nodes/NodeFilters.vue'
import NodeTable from '@/components/nodes/NodeTable.vue'
import { groupNodesBySource, groupSummary, groupSummaryText, nodeSourceKind, orderTwins, SOURCE_KIND_TIP, trafficOrder } from '@/components/nodes/nodeUtils'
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
import { matchNodeFilter, nodeFilterCounts, nodeUsage, selectAllState, toggleIds } from '@/utils/cards'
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
/** below 768 the toolbar's filters live in its bottom drawer (full-width controls there) */
const phone = useMediaQuery('(max-width: 767px)')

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

// v0.32 /nodes?q=<name> (the 连接 page's 线路 links): the search box starts with it
watch(() => route.query.q, (v) => {
  if (typeof v !== 'string')
    return
  query.value = v
  const { q: _drop, ...rest } = route.query
  void router.replace({ query: rest })
}, { immediate: true })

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

/** every filter but the status one (the status filter's counts are taken on this list) */
const narrowed = computed(() => {
  const kw = query.value.trim().toLowerCase()
  return nodes.value.filter(n =>
    (source.value === undefined || n.source === source.value)
    && (protocol.value === undefined || n.protocol === protocol.value)
    && matchRelayFilter(n, relayFilter.value)
    && (!kw || n.name.toLowerCase().includes(kw) || n.server.toLowerCase().includes(kw)),
  )
})
// r17 「全部 25 · 可用 17 · 超时 3 · 已停用 2」: a count is what clicking it shows
const counts = computed(() => nodeFilterCounts(narrowed.value))
const filterOptions = computed(() => [
  { label: '全部', value: 'all', count: counts.value.all },
  { label: '可用', value: 'ok', count: counts.value.ok },
  { label: '超时', value: 'timeout', count: counts.value.timeout },
  { label: '已停用', value: 'disabled', count: counts.value.disabled },
])
const filtered = computed(() => narrowed.value.filter(n => matchNodeFilter(n, status.value)))
// v0.30: in the default order each 直连 twin sits right after its node behind the relay
const ordered = computed(() => {
  const base = orderTwins(filtered.value)
  if (sortBy.value !== 'traffic')
    return base
  // 按今日流量: a snapshot of today's bytes at the time the sort is picked / the list changes (a
  // live re-sort every 2 s would make cards jump under the pointer); ties keep the grouped order
  return trafficOrder(groupNodesBySource(base).flatMap(g => g.nodes), n => todayTotal(trafficSnapshot.value?.[nodeRef(n.id)]))
})
const visibleIds = computed(() => ordered.value.map(n => n.id))
const groups = computed(() => groupNodesBySource(ordered.value).map(g => ({
  ...g,
  kind: nodeSourceKind(g.nodes[0] ?? {}),
  summary: groupSummary(g.nodes),
})))
/** the table lists the nodes in the cards' order (groups by source, manual last); 按今日流量 as sorted */
const tableNodes = computed(() => (sortBy.value === 'default' ? groups.value.flatMap(g => g.nodes) : ordered.value))
/** the 「·」 before part i goes with it, or when every part before it goes (no leading 「·」 on a phone) */
const dotQuiet = (parts: readonly SummaryPart[], i: number) => !!parts[i]?.quiet || parts.slice(0, i).every(p => p.quiet)
const SOURCE_ICON: Record<NodeSourceKind, Component> = {
  server: CloudServerOutlined,
  external: CloudDownloadOutlined,
  manual: EditOutlined,
  import: LinkOutlined,
}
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
  <div v-else-if="nodesStore.loaded" class="sy-stack sy-nv">
    <ListToolbar
      v-model:view="view"
      v-model:filter="status"
      v-model:selected="selected"
      v-model:query="query"
      title="节点"
      :count="filtered.length"
      :total="filtered.length !== nodes.length ? nodes.length : undefined"
      reserve-count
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
        <!-- the phone drawer: labelled and full width like the filters above it -->
        <label v-if="phone" class="grid gap-1">
          <span class="text-caption text-sy-muted">排序</span>
          <a-select v-model:value="sortBy" :options="sortOptions" class="w-full" />
        </label>
        <template v-else>
          <a-select v-model:value="sortBy" :options="sortOptions" size="small" class="w-[120px]" aria-label="排序" />
          <span class="flex-1" />
        </template>
      </template>
      <template #batch>
        <a-button size="small" :auto-insert-space="false" :loading="testing.size > 0" @click="testLatency(selected)">
          测速
        </a-button>
        <a-button size="small" :auto-insert-space="false" :loading="batchBusy === 'enable'" @click="batch('enable')">
          启用
        </a-button>
        <a-button size="small" :auto-insert-space="false" :loading="batchBusy === 'disable'" @click="batch('disable')">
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
                <a-button type="primary" size="small" :auto-insert-space="false" :disabled="!relayPick" :loading="batchBusy === 'setRelay'" @click="relayPick && batch('setRelay', relayPick)">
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
          <a-button size="small" danger :auto-insert-space="false" :loading="batchBusy === 'delete'">
            删除
          </a-button>
        </a-popconfirm>
      </template>
    </ListToolbar>

    <a-empty v-if="!filtered.length" description="没有符合条件的节点" class="py-10" />
    <template v-else-if="shownView === 'card'">
      <!-- 按今日流量: one list, busiest first (full names, no groups) -->
      <NodeCardGrid
        v-if="sortBy === 'traffic'"
        v-model:selected="selected"
        :nodes="ordered"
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
      <template v-else>
        <section v-for="g in groups" :key="g.source" class="sy-ng" :aria-label="g.label">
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
              :title="`${g.label} · ${groupSummaryText(g.summary)}`"
              @click="toggleGroup(g.source)"
            >
              <RightOutlined class="sy-ng-chev" :class="{ 'sy-ng-chev--open': !collapsed.has(g.source) }" aria-hidden="true" />
              <component :is="SOURCE_ICON[g.kind]" class="sy-ng-icon" :title="SOURCE_KIND_TIP[g.kind]" aria-hidden="true" />
              <span class="sr-only">{{ SOURCE_KIND_TIP[g.kind] }}：</span>
              <span class="sy-ng-label">{{ g.label }}</span>
              <span class="sy-ng-sum sy-num">
                <template v-for="(p, i) in g.summary" :key="p.key">
                  <span v-if="i" class="sy-ng-dot" :class="{ 'sy-ng-quiet': dotQuiet(g.summary, i) }" aria-hidden="true">·</span>
                  <span :class="{ 'sy-ng-quiet': p.quiet }">{{ p.label ? `${p.label} ` : '' }}<span :class="p.tone ? `sy-ng-t-${p.tone}` : undefined">{{ p.value }}</span></span>
                </template>
              </span>
            </button>
            <a-button
              type="text"
              size="small"
              class="sy-ng-test"
              :auto-insert-space="false"
              :aria-label="`测速分组「${g.label}」`"
              :disabled="!g.nodes.some(n => n.enabled) || g.nodes.some(n => testing.has(n.id))"
              @click="testGroup(g.nodes)"
            >
              <template #icon>
                <ThunderboltOutlined />
              </template>
              测速
            </a-button>
          </header>
          <NodeCardGrid
            v-show="!collapsed.has(g.source)"
            v-model:selected="selected"
            :nodes="g.nodes"
            :group-label="g.label"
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
    </template>
    <a-card v-else variant="borderless" :styles="{ body: { padding: 0 } }">
      <NodeTable
        v-model:selected="selected"
        :nodes="tableNodes"
        :groups="groups"
        :usage="usage"
        :now="now"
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
/* one spacing rule: 16 between the toolbar and the groups and between groups (sy-stack), 8 between
   a group's header and its tiles. The toolbar's own 12px bottom margin would make the first gap 28. */
.sy-nv > .sy-lt { margin-bottom: 0; }
.sy-ng {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
}
/* the header's checkbox sits right above the tiles' checkboxes (tile border 1 + padding 12) */
.sy-ng-head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  height: 28px;
  /* both ends line up with the tiles' insides (border 1 + padding 12): the checkbox above theirs,
     测速's right edge with their ⋯ */
  padding-inline: 13px;
  container-type: inline-size;
}
.sy-ng-check { flex: none; }
.sy-ng-toggle {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex: 1 1 auto;
  min-width: 0;
  height: 28px;
  padding: 0;
  border: 0;
  border-radius: 4px;
  background: none;
  color: var(--sy-fg);
  font: inherit;
  text-align: start;
  white-space: nowrap;
  overflow: hidden;
  cursor: pointer;
}
.sy-ng-toggle:focus-visible { outline: 2px solid var(--sy-accent); outline-offset: 2px; }
.sy-ng-chev {
  flex: none;
  font-size: 12px;
  color: var(--sy-muted);
  transition: transform .2s ease-out;
}
.sy-ng-chev--open {
  transform: rotate(90deg);
}
.sy-ng-icon { flex: none; font-size: 14px; color: var(--sy-faint); }
.sy-ng-label {
  flex: 0 1 auto;
  min-width: 3em;
  overflow: hidden;
  text-overflow: ellipsis;
  font-size: 14px;
  font-weight: 600;
  line-height: 22px;
}
.sy-ng-toggle:hover .sy-ng-label { color: var(--sy-accent); }
/* the summary keeps its width; the label gives way first */
.sy-ng-sum {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  flex: none;
  font-size: 13px;
  line-height: 22px;
  color: var(--sy-muted);
}
.sy-ng-dot { color: var(--sy-faint); }
.sy-ng-t-ok { --tone: var(--sy-ok); color: var(--tone); }
.sy-ng-t-warn { --tone: var(--sy-warn); color: var(--tone); font-weight: 600; }
.sy-ng-t-bad { --tone: var(--sy-bad); color: var(--tone); font-weight: 600; }
.sy-ng-t-faint { color: var(--sy-faint); }
/* light theme: the tone tokens are under 4.5:1 as 13px text on the page background; a step
   darker (the same hue mixed with fg). Dark theme keeps the tokens (all ≥ 4.5:1). */
:root[data-theme='light'] .sy-ng-t-ok,
:root[data-theme='light'] .sy-ng-t-warn,
:root[data-theme='light'] .sy-ng-t-bad { color: color-mix(in srgb, var(--tone) 80%, var(--sy-fg)); }
.sy-ng-test.ant-btn { flex: none; height: 24px; color: var(--sy-muted); }
.sy-ng-test.ant-btn:not(:disabled):hover { color: var(--sy-accent); }
.sy-ng-test.ant-btn:disabled { color: var(--sy-faint); }
/* the house ring (antd's own 3px ring is hardly visible on the dark page) */
.sy-ng-test.ant-btn:focus-visible { outline: 2px solid var(--sy-accent); outline-offset: 1px; }
/* a phone: the header keeps its one line: the quiet parts (「可用 4/4」 with nothing amiss,
   「N 个已停用」) go, 测速 is its icon (the button keeps its aria-label) */
@container (max-width: 480px) {
  .sy-ng-quiet { display: none; }
  /* the label keeps a readable start (「某某机场…」, 84px = 6 characters), then the summary gives
     way: the summary is capped (toggle − chevron 12 − icon 14 − 3 gaps 24 − 84), not the label
     widened (a min-width left a gap after a short label like 丽萨美国) */
  .sy-ng-label { min-width: 0; }
  .sy-ng-sum { max-width: calc(100% - 134px); min-width: 0; overflow: hidden; }
  .sy-ng-test.ant-btn > :not(.ant-btn-icon) { display: none; }
  .sy-ng-test.ant-btn { width: 24px; padding: 0; }
}
</style>
