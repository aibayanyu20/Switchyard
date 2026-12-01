<script setup lang="ts">
import type { Relay, UsageServerRow } from '@/api/types'
import type { Ref } from 'vue'
import type { ListView } from '@/components/common/ListToolbar.vue'
import { CloudServerOutlined, PlusOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, defineAsyncComponent, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { serversApi, usageApi } from '@/api'
import ListToolbar from '@/components/common/ListToolbar.vue'
import ServerCard from '@/components/servers/ServerCard.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import ListSkeleton from '@/components/ui/ListSkeleton.vue'
import LoadError from '@/components/ui/LoadError.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useNow } from '@/composables/useNow'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useStatusStore } from '@/stores/status'
import { feedback } from '@/utils/feedback'
import { inboundsOkText, isExitServer } from '@/utils/servers'

// v0.16: dialogs, drawers and the 离线安装包 card load on first use (smaller first paint)
const AddRelayWizard = defineAsyncComponent(() => import('@/components/relays/AddRelayWizard.vue'))
const RelayBinariesCard = defineAsyncComponent(() => import('@/components/relays/RelayBinariesCard.vue'))
const RelayDeleteModal = defineAsyncComponent(() => import('@/components/relays/RelayDeleteModal.vue'))
const RelayEditModal = defineAsyncComponent(() => import('@/components/relays/RelayEditModal.vue'))
const RelayJobModal = defineAsyncComponent(() => import('@/components/relays/RelayJobModal.vue'))
const RelayNodesDrawer = defineAsyncComponent(() => import('@/components/relays/RelayNodesDrawer.vue'))
const AddServerWizard = defineAsyncComponent(() => import('@/components/servers/AddServerWizard.vue'))
const AdoptLegacyModal = defineAsyncComponent(() => import('@/components/servers/AdoptLegacyModal.vue'))
const EditProtocolsModal = defineAsyncComponent(() => import('@/components/servers/EditProtocolsModal.vue'))
const ServerDeleteModal = defineAsyncComponent(() => import('@/components/servers/ServerDeleteModal.vue'))
const ServerDetailDrawer = defineAsyncComponent(() => import('@/components/servers/ServerDetailDrawer.vue'))
const ServerJobModal = defineAsyncComponent(() => import('@/components/servers/ServerJobModal.vue'))
const ShareNodeModal = defineAsyncComponent(() => import('@/components/servers/ShareNodeModal.vue'))

/** 我的服务器 (v0.9): self-hosted exits and 中转机 — one record per VPS. Replaces 中转机 (/relays redirects here). */
const relaysStore = useRelaysStore()
const nodesStore = useNodesStore()
const statusStore = useStatusStore()
const route = useRoute()
const router = useRouter()
const { relays: servers, loading } = storeToRefs(relaysStore)
const now = useNow()

const view = ref<ListView>('card')
const filter = ref('all')
const selected = ref<number[]>([])
const testing = ref(new Set<number>())

const filterOptions = [
  { label: '全部', value: 'all' },
  { label: '出口', value: 'exit' },
  { label: '中转', value: 'relay' },
  { label: '有问题', value: 'problem' },
  { label: '未部署', value: 'new' },
]

// v0.10: this period's traffic + statistics switch per server (card line)
const usage = ref(new Map<number, UsageServerRow>())
async function loadUsage() {
  try {
    const r = await usageApi.servers('30d')
    usage.value = new Map((r.rows ?? []).map(x => [x.id, x]))
  }
  catch {}
}

// v0.16: a failed first load shows LoadError (not an empty page)
const loadError = ref<string | null>(null)
const reloading = ref(false)
async function reload() {
  reloading.value = true
  try {
    await relaysStore.load()
    loadError.value = null
  }
  catch (e) {
    loadError.value = e instanceof Error ? e.message : String(e)
  }
  finally {
    reloading.value = false
  }
}

let timer: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  void reload()
  void loadUsage()
  void nodesStore.ensure()
  timer = setInterval(() => void reload(), 15_000)
  if (route.query.add) {
    wizardOpen.value = true
    void router.replace({ query: { ...route.query, add: undefined } })
  }
})
onBeforeUnmount(() => timer && clearInterval(timer))

const empty = computed(() => relaysStore.loaded && !servers.value.length)
const loadFailed = computed(() => !!loadError.value && !relaysStore.loaded)
const filtered = computed(() => servers.value.filter((r) => {
  switch (filter.value) {
    case 'exit':
      return isExitServer(r)
    case 'relay':
      return !isExitServer(r) || r.roleRelay !== false
    case 'problem':
      return r.status === 'failed' || r.status === 'unreachable'
    case 'new':
      return r.status === 'new' || !!r.pendingDeploy
    default:
      return true
  }
}))
const visibleIds = computed(() => filtered.value.map(r => r.id))
watch(visibleIds, (ids) => {
  const vis = new Set(ids)
  if (selected.value.some(id => !vis.has(id)))
    selected.value = selected.value.filter(id => vis.has(id))
})

// ---- dialogs ----
const wizardOpen = ref(false)
const relayWizardOpen = ref(false)
const current = ref<Relay | null>(null)
const live = computed(() => (current.value ? relaysStore.byId(current.value.id) ?? current.value : null))
const editOpen = ref(false)
const protocolsOpen = ref(false)
const detailOpen = ref(false)
const detailTab = ref('overview')
const nodesOpen = ref(false)
const jobOpen = ref(false)
const relayJobOpen = ref(false)
const jobKind = ref<'deploy' | 'uninstall'>('deploy')
const deleteOpen = ref(false)
const relayDeleteOpen = ref(false)
const shareOpen = ref(false)
const shareNode = ref<{ id: number, name: string } | null>(null)
const adoptOpen = ref(false)
/** the next ServerJobModal deploy takes over an old install */
const adoptDeploy = ref(false)

/** true from the first time `open` turns on (then stays mounted for the close animation) */
function opened(open: Ref<boolean>): Ref<boolean> {
  const seen = ref(open.value)
  watch(open, (v) => {
    if (v)
      seen.value = true
  })
  return seen
}
const seen = {
  wizard: opened(wizardOpen),
  relayWizard: opened(relayWizardOpen),
  edit: opened(editOpen),
  protocols: opened(protocolsOpen),
  detail: opened(detailOpen),
  nodes: opened(nodesOpen),
  job: opened(jobOpen),
  relayJob: opened(relayJobOpen),
  adopt: opened(adoptOpen),
  delete: opened(deleteOpen),
  relayDelete: opened(relayDeleteOpen),
  share: opened(shareOpen),
}

type Action = 'edit' | 'protocols' | 'detail' | 'info' | 'share' | 'nodes' | 'deploy' | 'uninstall' | 'remove' | 'adopt'
function act(r: Relay, which: Action) {
  current.value = r
  const exit = isExitServer(r)
  switch (which) {
    case 'edit':
      editOpen.value = true
      break
    case 'protocols':
      protocolsOpen.value = true
      break
    case 'detail':
    case 'info':
    case 'share':
      detailTab.value = which === 'share' ? 'protocols' : which === 'info' ? 'info' : 'overview'
      detailOpen.value = true
      break
    case 'nodes':
      nodesOpen.value = true
      break
    case 'adopt':
      adoptOpen.value = true
      break
    case 'deploy':
    case 'uninstall':
      adoptDeploy.value = false
      jobKind.value = which
      if (exit)
        jobOpen.value = true
      else relayJobOpen.value = true
      break
    case 'remove':
      if (exit)
        deleteOpen.value = true
      else relayDeleteOpen.value = true
  }
}

function openShare(id: number, name: string) {
  shareNode.value = { id, name }
  shareOpen.value = true
}

/** 接管旧安装 prepared: run the deploy with adoptLegacy (always the exit-server job modal) */
function deployAdopt(s: Relay) {
  current.value = relaysStore.byId(s.id) ?? s
  jobKind.value = 'deploy'
  adoptDeploy.value = true
  jobOpen.value = true
}
watch(jobOpen, (v) => {
  if (!v && adoptDeploy.value) {
    adoptDeploy.value = false
    void loadUsage()
  }
})

function deployAfterSave(s: Relay) {
  act(s, 'deploy')
}

async function test(ids: number[]) {
  testing.value = new Set([...testing.value, ...ids])
  let ok = 0
  await Promise.all(ids.map(async (id) => {
    try {
      const res = await serversApi.test(id)
      relaysStore.upsert(res.server ?? res.relay)
      const fine = res.tcp.ok || (res.inbounds ?? []).some(i => i.delayMs >= 0)
      if (fine)
        ok++
      if (ids.length === 1) {
        const items = res.inbounds ?? []
        if (items.length) {
          const t = inboundsOkText(items)
          if (items.every(i => i.delayMs >= 0))
            feedback.message.success(`服务器正常：${t}`)
          else if (items.some(i => i.delayMs >= 0))
            feedback.message.warning(`部分可用：${t}`)
          else feedback.message.error(`连不上：${items.find(i => i.error)?.error || res.tcp.error || '所有协议测速都失败了'}`)
        }
        else if (!res.tcp.ok) {
          feedback.message.error(`连不上中转机：${res.tcp.error || '连接失败'}`)
        }
        else if (res.delay.ok) {
          feedback.message.success(`中转机正常：经中转 ${res.delay.latencyMs} ms`)
        }
        else {
          feedback.message.warning(`端口可连接，但经中转测速失败：${res.delay.error}`)
        }
      }
    }
    catch {}
    finally {
      const left = new Set(testing.value)
      left.delete(id)
      testing.value = left
    }
  }))
  if (ids.length > 1)
    feedback.message.success(`检测完成：${ok} / ${ids.length} 可用`)
  void nodesStore.load()
  void statusStore.load()
}
</script>

<template>
  <PageHeader title="我的服务器" sub="把你买的 VPS 一键搭成翻墙出口，或者做中转">
    <template v-if="!empty" #primary>
      <a-button type="primary" @click="wizardOpen = true">
        <template #icon>
          <PlusOutlined />
        </template>
        添加服务器
      </a-button>
    </template>
  </PageHeader>
  <div class="sy-stack">
    <LoadError v-if="loadFailed" title="服务器列表加载失败" :message="loadError" :loading="reloading" @retry="reload" />
    <ListSkeleton v-else-if="loading && !relaysStore.loaded" :rows="2" />
    <EmptyState
      v-else-if="empty"
      framed
      :icon="CloudServerOutlined"
      title="还没有服务器"
      description="有一台自己的 VPS？填上 SSH 信息，一键搭成出口或中转"
    >
      <template #action>
        <a-button type="primary" size="large" @click="wizardOpen = true">
          添加服务器
        </a-button>
      </template>
    </EmptyState>
    <template v-else-if="relaysStore.loaded">
      <ListToolbar
        v-model:view="view"
        v-model:filter="filter"
        v-model:selected="selected"
        title="服务器"
        :count="servers.length"
        :filter-options="filterOptions"
        :visible-ids="visibleIds"
        hide-view-toggle
        storage-key="servers"
      >
        <template #batch>
          <a-button size="small" :loading="[...testing].some(id => selected.includes(id))" @click="test([...selected])">
            检测
          </a-button>
        </template>
      </ListToolbar>
      <a-empty v-if="!filtered.length" description="没有符合条件的服务器" class="py-10" />
      <div v-else class="sy-card-grid">
        <ServerCard
          v-for="r in filtered"
          :key="r.id"
          :server="r"
          :selected="selected.includes(r.id)"
          :testing="testing.has(r.id)"
          :now="now"
          :usage="usage.get(r.id)"
          @update:selected="v => (selected = v ? [...selected.filter(x => x !== r.id), r.id] : selected.filter(x => x !== r.id))"
          @test="test([r.id])"
          @deploy="act(r, 'deploy')"
          @protocols="act(r, 'protocols')"
          @detail="act(r, 'detail')"
          @info="act(r, 'info')"
          @share="act(r, 'share')"
          @nodes="act(r, 'nodes')"
          @edit="act(r, 'edit')"
          @uninstall="act(r, 'uninstall')"
          @remove="act(r, 'remove')"
          @adopt="act(r, 'adopt')"
        />
      </div>
    </template>
    <SectionCard
      title="离线安装包"
      description="服务器下载不了 sing-box 时，可以在这里手动上传"
      collapsible
      :default-open="false"
    >
      <RelayBinariesCard />
    </SectionCard>
  </div>
  <AddServerWizard v-if="seen.wizard.value" v-model:open="wizardOpen" @relay-only="relayWizardOpen = true" @manage="(r: Relay) => act(r, isExitServer(r) ? 'protocols' : 'edit')" />
  <AddRelayWizard v-if="seen.relayWizard.value" v-model:open="relayWizardOpen" />
  <RelayEditModal v-if="seen.edit.value" v-model:open="editOpen" :relay="live" />
  <EditProtocolsModal v-if="seen.protocols.value" v-model:open="protocolsOpen" :server="live" @deploy="deployAfterSave" />
  <ServerDetailDrawer
    v-if="seen.detail.value"
    v-model:open="detailOpen"
    :server="live"
    :tab="detailTab"
    @protocols="protocolsOpen = true"
    @deploy="live && act(live, 'deploy')"
    @share="openShare"
    @nodes="nodesOpen = true"
  />
  <RelayNodesDrawer v-if="seen.nodes.value" v-model:open="nodesOpen" :relay="live" />
  <ServerJobModal v-if="seen.job.value" v-model:open="jobOpen" :server="live" :kind="jobKind" :adopt-legacy="adoptDeploy" :confirmed="adoptDeploy" />
  <AdoptLegacyModal v-if="seen.adopt.value" v-model:open="adoptOpen" :server="live" @deploy="deployAdopt" />
  <RelayJobModal v-if="seen.relayJob.value" v-model:open="relayJobOpen" :relay="live" :kind="jobKind" />
  <ServerDeleteModal v-if="seen.delete.value" v-model:open="deleteOpen" :server="live" />
  <RelayDeleteModal v-if="seen.relayDelete.value" v-model:open="relayDeleteOpen" :relay="live" />
  <ShareNodeModal v-if="seen.share.value" v-model:open="shareOpen" :node-id="shareNode?.id ?? null" :node-name="shareNode?.name" />
</template>
