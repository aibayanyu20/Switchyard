<script setup lang="ts">
import type { JobKind, Relay, RelayCredentials, ServerPingLive, ServersLive, UsageServerRow } from '@/api/types'
import type { Ref } from 'vue'
import type { ListView } from '@/components/common/ListToolbar.vue'
import type { ChipKey, PingPatch } from '@/utils/probeDashboard'
import { CloudServerOutlined, PlusOutlined, SyncOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, defineAsyncComponent, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { serversApi, usageApi } from '@/api'
import ListToolbar from '@/components/common/ListToolbar.vue'
import ProbeSummary from '@/components/servers/ProbeSummary.vue'
import ServerCard from '@/components/servers/ServerCard.vue'
import ServerFilterChips from '@/components/servers/ServerFilterChips.vue'
import ServerTable from '@/components/servers/ServerTable.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import ListSkeleton from '@/components/ui/ListSkeleton.vue'
import LoadError from '@/components/ui/LoadError.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useFavorites } from '@/composables/useFavorites'
import { useLiveTopic } from '@/composables/useLive'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useNow } from '@/composables/useNow'
import { useLiveStore } from '@/stores/live'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useStatusStore } from '@/stores/status'
import { feedback } from '@/utils/feedback'
import { buildRow, chipCounts, chipMatch, favFirst, pingEveryMinOf, pingNowNote, pingScheduleText, pingView, roleMatch, searchMatch } from '@/utils/probeDashboard'
import { serverDetailLocation, serverTestMessage, serverTestOk } from '@/utils/serverDetail'
import { liveView } from '@/utils/serverStatus'
import { isExitServer } from '@/utils/servers'

// v0.16: dialogs, drawers and the 离线安装包 card load on first use (smaller first paint)
const AddRelayWizard = defineAsyncComponent(() => import('@/components/relays/AddRelayWizard.vue'))
const RelayBinariesCard = defineAsyncComponent(() => import('@/components/relays/RelayBinariesCard.vue'))
const RelayDeleteModal = defineAsyncComponent(() => import('@/components/relays/RelayDeleteModal.vue'))
const RelayEditModal = defineAsyncComponent(() => import('@/components/relays/RelayEditModal.vue'))
const AddServerWizard = defineAsyncComponent(() => import('@/components/servers/AddServerWizard.vue'))
const AdoptLegacyModal = defineAsyncComponent(() => import('@/components/servers/AdoptLegacyModal.vue'))
const ServerDeleteModal = defineAsyncComponent(() => import('@/components/servers/ServerDeleteModal.vue'))
const ServerJobModal = defineAsyncComponent(() => import('@/components/servers/ServerJobModal.vue'))

/** 我的服务器 (v0.9): self-hosted exits and 中转机 — one record per VPS. Replaces 中转机 (/relays redirects here). */
const relaysStore = useRelaysStore()
const nodesStore = useNodesStore()
const statusStore = useStatusStore()
const route = useRoute()
const router = useRouter()
const { relays: servers, loading } = storeToRefs(relaysStore)
const now = useNow()

const view = ref<ListView>('card')
// v0.31 卡片 / 表格 (remembered by ListToolbar under sy-view:servers); phones always get cards
const mobile = useMediaQuery('(max-width: 767px)')
const shownView = computed<ListView>(() => (mobile.value ? 'card' : view.value))
/** v0.31 role filter (the old 有问题 / 未部署 are chips now) */
const filter = ref('all')
const query = ref('')
const chip = ref<ChipKey | null>(null)
const selected = ref<number[]>([])
const testing = ref(new Set<number>())
const favorites = useFavorites('servers')

const filterOptions = [
  { label: '全部', value: 'all' },
  { label: '出口', value: 'exit' },
  { label: '中转', value: 'relay' },
]

// v0.10: this period's traffic + statistics switch per server (card meter, 本期流量 tile);
// v0.31 range=24h: the rows are the same for every range, the traffic series is smaller
const usage = ref(new Map<number, UsageServerRow>())
async function loadUsage() {
  try {
    const r = await usageApi.servers('24h')
    usage.value = new Map((r.rows ?? []).map(x => [x.id, x]))
  }
  catch {}
}

// v0.33 实时状态 + 延迟: the panel keeps the SSH status sessions and the latency rounds running by
// itself (not only while this page is open) and pushes both over /api/live (topics servers /
// serverPing; over HTTP when WebSocket does not work: one GET /api/servers/status every 3 s).
// The live store keeps the last value of a topic, so the page shows it at once when it opens
// again: as it is while it is younger than LIVE_STALE_MS, else as 「正在连接」 until the snapshot
// arrives (liveView). The cards stop trusting a value after LIVE_STALE_MS (离线, 「无法获取实时状态」).
const liveStore = useLiveStore()
const serversLive = useLiveTopic<ServersLive>('servers')
const pingLive = useLiveTopic<ServerPingLive>('serverPing')
/** when this page started waiting for a current value (opened, or the browser tab came back) */
const waitFrom = ref(Date.now())
const liveShown = computed(() => liveView(serversLive.data.value?.servers, liveStore.receivedAt.servers, waitFrom.value))
const liveStatus = computed(() => liveShown.value.map)
/** when the shown 实时状态 arrived (the cards' age and uptime tick from there) */
const liveAt = computed(() => liveShown.value.at)
/** the answer of the last 「立即测」, shown until a newer push */
const pingPatch = shallowRef<PingPatch | null>(null)
/** v0.31 家到服务器的延迟 */
const pings = computed(() => pingView(pingLive.data.value?.ping, pingPatch.value, liveStore.receivedAt.serverPing))
function onVisibility() {
  if (document.visibilityState === 'visible')
    waitFrom.value = Date.now()
}

// ---- v0.33 「立即测」 / 「全部测一次」 and how often the rounds run ----
const pinging = ref(new Set<number>())
const pingingAll = ref(false)
async function pingNow(ids?: number[]) {
  if (ids)
    pinging.value = new Set([...pinging.value, ...ids])
  else pingingAll.value = true
  const sentAt = Date.now()
  try {
    const r = await serversApi.ping(ids)
    const prev = pingPatch.value && pingPatch.value.at > liveStore.receivedAt.serverPing ? pingPatch.value.ping : {}
    pingPatch.value = { at: Date.now(), ping: { ...prev, ...(r?.ping ?? {}) } }
    // the answer may come before every server is done (the backend waits 30 s at most), or say
    // the round was skipped: say what really happened
    const note = pingNowNote(r?.ping, ids, sentAt)
    if (note)
      feedback.message[note.level](note.text)
  }
  catch (e) {
    feedback.message.error(`没测成：${e instanceof Error ? e.message : String(e)}`)
  }
  finally {
    if (ids) {
      const left = new Set(pinging.value)
      for (const id of ids)
        left.delete(id)
      pinging.value = left
    }
    else {
      pingingAll.value = false
    }
  }
}
/** minutes between scheduled rounds (30 / 60); null until loaded (an older backend: no select) */
const pingEvery = ref<number | null>(null)
const pingEverySaving = ref(false)
const pingEveryOptions = [
  { label: '每 30 分钟', value: 30 },
  { label: '每 1 小时', value: 60 },
]
async function loadPingSettings() {
  try {
    pingEvery.value = (await serversApi.pingSettings()).everyMin
  }
  catch {}
}
async function setPingEvery(v: number) {
  const old = pingEvery.value
  if (v === old)
    return
  pingEvery.value = v
  pingEverySaving.value = true
  try {
    pingEvery.value = (await serversApi.setPingSettings(v)).everyMin
    feedback.message.success(v === 60 ? '改好了：每 1 小时测一轮' : '改好了：每 30 分钟测一轮')
  }
  catch (e) {
    pingEvery.value = old
    feedback.message.error(`没改成：${e instanceof Error ? e.message : String(e)}`)
  }
  finally {
    pingEverySaving.value = false
  }
}
// another tab or browser changed the interval: the push carries it (`every`), keep the select in
// step (else picking the shown value would change nothing)
const pushedEvery = computed(() => pingEveryMinOf(pingLive.data.value?.ping))
watch(pushedEvery, (v) => {
  if (v !== null && !pingEverySaving.value && pingEvery.value !== null)
    pingEvery.value = v
})
const pingHelp = computed(() => `从家里到每台服务器的延迟${pingScheduleText({ every: (pingEvery.value ?? 30) * 60 })}。`)
const pingPopOpen = ref(false)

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
  void loadPingSettings()
  // the list (deploy state, jobs) every 15 s, only while the browser tab is visible
  timer = setInterval(() => {
    if (document.visibilityState === 'visible')
      void reload()
  }, 15_000)
  document.addEventListener('visibilitychange', onVisibility)
  if (route.query.add) {
    wizardOpen.value = true
    void router.replace({ query: { ...route.query, add: undefined } })
  }
})
onBeforeUnmount(() => {
  if (timer)
    clearInterval(timer)
  document.removeEventListener('visibilitychange', onVisibility)
})

const empty = computed(() => relaysStore.loaded && !servers.value.length)
const loadFailed = computed(() => !!loadError.value && !relaysStore.loaded)

// v0.31 one row model per server for the tiles, chips, cards and table
// (the live answer's age decides whether it is still trusted, like on the cards)
const clock = useNow(2000)
const rows = computed(() => {
  const age = liveAt.value ? Math.max(0, clock.value - liveAt.value) : 0
  const favs = favorites.ids.value
  return servers.value.map(s => buildRow(s, {
    live: liveStatus.value.get(s.id),
    age,
    usage: usage.value.get(s.id),
    ping: pings.value.get(s.id),
    fav: favs.has(s.id),
    liveOf: id => liveStatus.value.get(id),
  }))
})
/** role + search; the chip counts are taken here, so a count is what clicking the chip shows */
const searched = computed(() => rows.value.filter(r => roleMatch(r.server, filter.value) && searchMatch(r.server, query.value)))
const counts = computed(() => chipCounts(searched.value, favorites.ids.value))
const filtered = computed(() => {
  const c = chip.value
  return favFirst(c ? searched.value.filter(r => chipMatch(c, r, favorites.ids.value)) : searched.value)
})
const narrowed = computed(() => filter.value !== 'all' || !!query.value.trim() || !!chip.value)
function clearFilters() {
  filter.value = 'all'
  query.value = ''
  chip.value = null
}
// ids of deleted servers leave the favourites once the list is in
watch(() => relaysStore.loaded && servers.value.map(r => r.id), (ids) => {
  if (ids)
    favorites.prune(ids)
}, { immediate: true })
const visibleIds = computed(() => filtered.value.map(r => r.server.id))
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
/** v0.31 the one progress dialog (ServerJobModal) for exits and relay-only records */
const jobOpen = ref(false)
const jobKind = ref<JobKind>('deploy')
/** 「查看进度」 on a card: the dialog opens on this job instead of starting one */
const jobId = ref<string | null>(null)
const deleteOpen = ref(false)
const relayDeleteOpen = ref(false)
const adoptOpen = ref(false)
/** the next ServerJobModal deploy takes over an old install */
const adoptDeploy = ref(false)
/** the server the last 接管 ran on: 「查看进度」 there keeps adoptLegacy for 重试 */
const adoptFor = ref<number | null>(null)
/** unsaved SSH login typed in 添加服务器 / 接管旧安装, for that takeover only */
const adoptCreds = shallowRef<RelayCredentials | null>(null)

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
  job: opened(jobOpen),
  adopt: opened(adoptOpen),
  delete: opened(deleteOpen),
  relayDelete: opened(relayDeleteOpen),
}

type Action = 'edit' | 'protocols' | 'detail' | 'info' | 'share' | 'nodes' | 'deploy' | 'uninstall' | 'remove' | 'adopt'
function act(r: Relay, which: Action) {
  current.value = r
  const exit = isExitServer(r)
  switch (which) {
    case 'edit':
      editOpen.value = true
      break
    // v0.18: details, 修改协议, 分享, 套餐与流量 and 选择经由它的节点 live on the server page
    case 'protocols':
    case 'detail':
    case 'info':
    case 'share':
    case 'nodes':
      void router.push(serverDetailLocation(r.id, which))
      break
    case 'adopt':
      adoptCreds.value = null
      adoptOpen.value = true
      break
    case 'deploy':
    case 'uninstall':
      adoptDeploy.value = false
      if (adoptFor.value === r.id)
        adoptFor.value = null
      jobKind.value = which
      jobId.value = null
      jobOpen.value = true
      break
    case 'remove':
      if (exit)
        deleteOpen.value = true
      else relayDeleteOpen.value = true
  }
}

/** 添加服务器 found an old install: the record exists now, go on in 接管旧安装 */
function adoptNew(s: Relay, c: RelayCredentials) {
  act(s, 'adopt')
  adoptCreds.value = c
}

/** 接管旧安装 prepared: run the deploy with adoptLegacy */
function deployAdopt(s: Relay, c: RelayCredentials | null) {
  adoptCreds.value = c
  current.value = relaysStore.byId(s.id) ?? s
  jobKind.value = 'deploy'
  jobId.value = null
  adoptDeploy.value = true
  adoptFor.value = s.id
  jobOpen.value = true
}
/** v0.31 「查看进度」 / 「查看详情」 on a card */
function showJob(r: Relay, id: string, kind: JobKind) {
  current.value = r
  jobKind.value = kind
  jobId.value = id
  adoptDeploy.value = adoptFor.value === r.id
  jobOpen.value = true
}
watch(jobOpen, (v) => {
  if (v)
    return
  // unsaved SSH login: dropped with the dialog (a 重试 asks again)
  adoptCreds.value = null
  if (adoptDeploy.value)
    void loadUsage()
})

async function test(ids: number[]) {
  testing.value = new Set([...testing.value, ...ids])
  let ok = 0
  await Promise.all(ids.map(async (id) => {
    try {
      const res = await serversApi.test(id)
      relaysStore.upsert(res.server ?? res.relay)
      if (serverTestOk(res))
        ok++
      if (ids.length === 1) {
        const m = serverTestMessage(res, (res.server ?? res.relay)?.inbounds ?? [])
        feedback.message[m.type](m.text)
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
      <ProbeSummary :rows="rows" />
      <div class="sy-sv-listhead">
        <ListToolbar
          v-model:view="view"
          v-model:filter="filter"
          v-model:selected="selected"
          v-model:query="query"
          title="服务器"
          :count="narrowed ? filtered.length : servers.length"
          :total="narrowed ? servers.length : undefined"
          :filter-options="filterOptions"
          :visible-ids="visibleIds"
          search-placeholder="搜索名称、地址、服务商"
          storage-key="servers"
        >
          <template #batch>
            <a-button size="small" :auto-insert-space="false" :loading="[...testing].some(id => selected.includes(id))" @click="test([...selected])">
              检测
            </a-button>
          </template>
          <!-- v0.33 延迟: how often the background rounds run, and one round for every server now -->
          <template #extra>
            <span v-if="!mobile" class="sy-sv-ping">
              <span class="text-caption text-sy-muted">延迟<InfoTip :text="pingHelp" /></span>
              <a-select
                v-if="pingEvery !== null"
                :value="pingEvery"
                :options="pingEveryOptions"
                size="small"
                class="sy-sv-every"
                :loading="pingEverySaving"
                :disabled="pingEverySaving"
                aria-label="多久测一轮延迟"
                @change="(v: any) => setPingEvery(Number(v))"
              />
              <a-button size="small" :auto-insert-space="false" :loading="pingingAll" @click="pingNow()">
                全部测一次
              </a-button>
            </span>
            <a-popover v-else v-model:open="pingPopOpen" trigger="click" placement="bottomRight" title="从家里到服务器的延迟">
              <template #content>
                <div class="sy-sv-pingpop">
                  <p class="sy-sv-pinghelp text-caption text-sy-muted">
                    {{ pingHelp }}
                  </p>
                  <a-select
                    v-if="pingEvery !== null"
                    :value="pingEvery"
                    :options="pingEveryOptions"
                    class="w-full"
                    :loading="pingEverySaving"
                    :disabled="pingEverySaving"
                    aria-label="多久测一轮延迟"
                    @change="(v: any) => setPingEvery(Number(v))"
                  />
                  <a-button block :auto-insert-space="false" :loading="pingingAll" @click="pingNow()">
                    全部测一次
                  </a-button>
                </div>
              </template>
              <a-button size="small" :auto-insert-space="false" aria-label="延迟：多久测一轮、全部测一次">
                <template #icon>
                  <SyncOutlined :spin="pingingAll" />
                </template>
                延迟
              </a-button>
            </a-popover>
          </template>
        </ListToolbar>
        <ServerFilterChips v-model="chip" :counts="counts" />
      </div>
      <a-empty v-if="!filtered.length" description="没有符合条件的服务器" class="py-10">
        <a-button v-if="narrowed" type="link" @click="clearFilters">
          清除筛选
        </a-button>
      </a-empty>
      <ServerTable
        v-else-if="shownView === 'table'"
        v-model:selected="selected"
        :rows="filtered"
        :testing="testing"
        :pinging="pinging"
        @test="(r: Relay) => test([r.id])"
        @ping="(r: Relay) => pingNow([r.id])"
        @deploy="(r: Relay) => act(r, 'deploy')"
        @protocols="(r: Relay) => act(r, 'protocols')"
        @detail="(r: Relay) => act(r, 'detail')"
        @info="(r: Relay) => act(r, 'info')"
        @share="(r: Relay) => act(r, 'share')"
        @nodes="(r: Relay) => act(r, 'nodes')"
        @edit="(r: Relay) => act(r, 'edit')"
        @uninstall="(r: Relay) => act(r, 'uninstall')"
        @remove="(r: Relay) => act(r, 'remove')"
        @adopt="(r: Relay) => act(r, 'adopt')"
        @job="(r: Relay, id: string, kind: JobKind) => showJob(r, id, kind)"
        @favorite="(r: Relay) => favorites.toggle(r.id)"
      />
      <div v-else class="sy-probe-wrap">
        <div class="sy-probe-grid">
          <ServerCard
            v-for="{ server: r, ping: pg, fav, viaReport } in filtered"
            :key="r.id"
            :server="r"
            :selected="selected.includes(r.id)"
            :testing="testing.has(r.id)"
            :now="now"
            :usage="usage.get(r.id)"
            :live="liveStatus.get(r.id)"
            :live-at="liveAt"
            :ping="pg"
            :favorite="fav"
            :pinging="pinging.has(r.id)"
            :via-report="viaReport"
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
            @job="(id: string, kind: JobKind) => showJob(r, id, kind)"
            @favorite="favorites.toggle(r.id)"
            @ping="pingNow([r.id])"
          />
        </div>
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
  <AddServerWizard v-if="seen.wizard.value" v-model:open="wizardOpen" @relay-only="relayWizardOpen = true" @manage="(r: Relay) => act(r, isExitServer(r) ? 'protocols' : 'edit')" @adopt="adoptNew" />
  <AddRelayWizard v-if="seen.relayWizard.value" v-model:open="relayWizardOpen" />
  <RelayEditModal v-if="seen.edit.value" v-model:open="editOpen" :relay="live" />
  <ServerJobModal v-if="seen.job.value" v-model:open="jobOpen" :server="live" :kind="jobKind" :job-id="jobId" :adopt-legacy="adoptDeploy" :confirmed="adoptDeploy" :credentials="adoptCreds" />
  <AdoptLegacyModal v-if="seen.adopt.value" v-model:open="adoptOpen" :server="live" :credentials="adoptCreds" @deploy="deployAdopt" />
  <ServerDeleteModal v-if="seen.delete.value" v-model:open="deleteOpen" :server="live" />
  <RelayDeleteModal v-if="seen.relayDelete.value" v-model:open="relayDeleteOpen" :relay="live" />
</template>

<style scoped>
/* toolbar → filter chips: 8 (one group); the page groups around it are 16 apart (sy-stack) */
.sy-sv-listhead {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
}
.sy-sv-listhead > .sy-lt { margin-bottom: 0; }
/* v0.33 延迟 (desktop, the toolbar's right end): label, how often, 全部测一次 */
.sy-sv-ping {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  white-space: nowrap;
}
.sy-sv-every { width: 112px; }
/* phones: the same in a popover behind 「延迟」 */
.sy-sv-pingpop {
  display: flex;
  flex-direction: column;
  gap: 8px;
  width: min(280px, calc(100vw - 48px));
}
.sy-sv-pinghelp { margin: 0; }
/* v0.31 probe grid: columns follow the content width (container query), not the viewport.
   Each card spans six auto rows (subgrid, see ServerCard) and brings its own 12px bottom margin,
   so the rows have no gap of their own. */
.sy-probe-wrap {
  container-type: inline-size;
}
.sy-probe-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  grid-auto-rows: auto;
  column-gap: 12px;
  row-gap: 0;
  margin-bottom: -12px;
}
@container (min-width: 620px) {
  .sy-probe-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
@container (min-width: 960px) {
  .sy-probe-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); }
}
@container (min-width: 1360px) {
  .sy-probe-grid { grid-template-columns: repeat(4, minmax(0, 1fr)); }
}
</style>
