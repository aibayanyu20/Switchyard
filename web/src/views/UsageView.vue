<script setup lang="ts">
import type { GatewayTrafficResponse, UsageBy, UsageRange, UsageRefreshResult, UsageServers, UsageSubscriberRow, UsageSummary } from '@/api/types'
import { DownloadOutlined, SyncOutlined } from '@antdv-next/icons'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { subscribersApi, trafficApi, usageApi } from '@/api'
import RenewModal from '@/components/subscriptions/RenewModal.vue'
import HostTrafficCard from '@/components/traffic/HostTrafficCard.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import StatTile from '@/components/ui/StatTile.vue'
import AlertsList from '@/components/usage/AlertsList.vue'
import NodeTrafficPanel from '@/components/usage/NodeTrafficPanel.vue'
import UsageChart from '@/components/usage/UsageChart.vue'
import UsageServersTable from '@/components/usage/UsageServersTable.vue'
import UsageSubscriberDrawer from '@/components/usage/UsageSubscriberDrawer.vue'
import UsageSubscribersTable from '@/components/usage/UsageSubscribersTable.vue'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useNow } from '@/composables/useNow'
import { useAlertsStore } from '@/stores/alerts'
import { confirm, feedback } from '@/utils/feedback'
import { formatBytes } from '@/utils/format'
import { alertLink } from '@/utils/subscriptions'

/**
 * 流量与用量 (v0.10, v0.16): this machine (本机网卡 + everything through Switchyard) on top, then
 * tabs 节点 / 用户 / 服务器. 节点 is measured here from sing-box; 用户 / 服务器 come from the
 * servers' sy-agent every 15 min (立即同步 pulls now). ?tab= deep-links a tab, #host the card.
 */
const route = useRoute()
const router = useRouter()
const alerts = useAlertsStore()
const now = useNow()
const mobile = useMediaQuery('(max-width: 639px)')

const range = ref<UsageRange>('7d')
const by = ref<UsageBy>('subscriber')
const rangeOptions = [
  { label: '24 小时', value: '24h' },
  { label: '7 天', value: '7d' },
  { label: '30 天', value: '30d' },
  { label: '90 天', value: '90d' },
]
const byOptions = [
  { label: '按用户', value: 'subscriber' },
  { label: '按服务器', value: 'server' },
]

type Tab = 'nodes' | 'users' | 'servers'
const TABS: readonly Tab[] = ['nodes', 'users', 'servers']
const tableTab = ref<Tab>(TABS.includes(route.query.tab as Tab) ? route.query.tab as Tab : 'nodes')
watch(() => route.query.tab, (t) => {
  if (TABS.includes(t as Tab))
    tableTab.value = t as Tab
})
watch(tableTab, (t) => {
  if (route.query.tab !== t)
    void router.replace({ query: { ...route.query, tab: t }, hash: route.hash })
})

const summary = shallowRef<UsageSummary | null>(null)
const subRows = ref<UsageSubscriberRow[]>([])
const owner = ref({ up: 0, down: 0 })
const servers = shallowRef<UsageServers | null>(null)
const gateway = shallowRef<GatewayTrafficResponse | null>(null)
const loading = ref(false)
const loadFailed = ref(false)
const nodePanel = ref<InstanceType<typeof NodeTrafficPanel> | null>(null)

async function loadSummary() {
  try {
    summary.value = await usageApi.summary(range.value, by.value)
  }
  catch {}
}
async function loadTables() {
  const [s, v] = await Promise.allSettled([usageApi.subscribers(range.value), usageApi.servers(range.value)])
  if (s.status === 'fulfilled') {
    subRows.value = s.value.rows ?? []
    owner.value = s.value.owner ?? { up: 0, down: 0 }
  }
  if (v.status === 'fulfilled')
    servers.value = v.value
  loadFailed.value = s.status === 'rejected' && v.status === 'rejected'
}
async function loadGateway() {
  try {
    gateway.value = await trafficApi.gateway(range.value)
  }
  catch {}
}
async function load() {
  loading.value = true
  try {
    await Promise.all([loadSummary(), loadTables(), loadGateway(), alerts.load()])
  }
  finally {
    loading.value = false
  }
}
watch(range, load)
watch(by, loadSummary)
let timer: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  void load()
  timer = setInterval(() => {
    void load()
    void nodePanel.value?.reload()
  }, 5 * 60_000)
  if (route.hash === '#host')
    void scrollToHost()
})
onBeforeUnmount(() => timer && clearInterval(timer))
watch(() => route.hash, (h) => {
  if (h === '#host')
    void scrollToHost()
})
async function scrollToHost() {
  await nextTick()
  document.getElementById('host')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
}

const kpi = computed(() => summary.value?.kpi)
const rangeLabel = computed(() => rangeOptions.find(o => o.value === range.value)?.label ?? '')

// ---- 经过 Switchyard 的流量 (gateway total, stacked 走节点 / 直连 / 其他) ----
const gwSeries = computed(() => {
  const pts = gateway.value?.points ?? []
  if (!pts.length)
    return []
  return [
    { key: 'proxied', name: '走节点', points: pts.map(p => ({ at: p.at, up: p.proxiedUp, down: p.proxiedDown })) },
    { key: 'direct', name: '直连', points: pts.map(p => ({ at: p.at, up: p.directUp, down: p.directDown })) },
    {
      key: 'other',
      name: '短连接 / 未归属',
      points: pts.map(p => ({
        at: p.at,
        up: Math.max(0, p.up - p.proxiedUp - p.directUp),
        down: Math.max(0, p.down - p.proxiedDown - p.directDown),
      })),
    },
  ]
})
const gwTotals = computed(() => gateway.value?.totals)

// ---- 立即同步 ----
const syncing = ref(false)
const results = ref<UsageRefreshResult[] | null>(null)
async function refresh() {
  syncing.value = true
  results.value = null
  try {
    const r = await usageApi.refresh()
    results.value = r.results ?? []
    const bad = results.value.filter(x => !x.ok).length
    if (!results.value.length)
      feedback.message.info('没有开启统计的服务器')
    else if (bad)
      feedback.message.warning(`同步完成，${bad} 台服务器失败`)
    else feedback.message.success('同步完成')
    await load()
  }
  catch {}
  finally {
    syncing.value = false
  }
}
const exportHref = computed(() => usageApi.exportUrl(range.value, by.value))

// ---- user actions ----
const renewOpen = ref(false)
const renewing = ref<{ id: number, name: string, expiresAt: string | null, quotaBytes: number } | null>(null)
function renew(r: UsageSubscriberRow) {
  renewing.value = { id: r.id, name: r.name, expiresAt: r.expiresAt, quotaBytes: r.quotaBytes }
  renewOpen.value = true
}
async function toggle(r: UsageSubscriberRow) {
  if (r.enabled && !(await confirm({ title: `停用「${r.name}」？`, content: '服务器上会马上停掉这个人的账号，订阅链接也会失效。可以随时再启用。', okText: '停用', danger: true })))
    return
  try {
    await subscribersApi.update(r.id, { enabled: !r.enabled })
    feedback.message.success(r.enabled ? '已停用' : '已启用')
    void loadTables()
  }
  catch {}
}
const detailOpen = ref(false)
const detail = ref<{ id: number, name: string } | null>(null)
function openDetail(r: { id: number, name: string }) {
  detail.value = r
  detailOpen.value = true
}
function onAlert(target: { kind: string, id: number }) {
  if (target.kind === 'subscriber') {
    const r = subRows.value.find(x => x.id === target.id)
    if (r)
      openDetail(r)
    else void router.push({ name: 'subscriptions', query: { user: String(target.id) } })
  }
  else if (target.kind === 'server') {
    tableTab.value = 'servers'
  }
  else if (target.kind === 'host') {
    void scrollToHost()
  }
  else if (target.kind === 'ext') {
    void router.push({ name: 'subscriptions', query: { tab: 'external', ext: String(target.id) } })
  }
  else if (target.kind === 'connlog') {
    void router.push(alertLink('connlog')!)
  }
}

const tabItems = computed(() => [
  { key: 'nodes', label: '节点' },
  { key: 'users', label: `用户 ${subRows.value.length}` },
  { key: 'servers', label: `服务器 ${servers.value?.rows.length ?? 0}` },
])
const SYNC_NOTE = '用户和服务器的数字是大概值：每 15 分钟从服务器上的采集程序拉一次（需要保存了 SSH 登录信息），点「立即同步」马上拉。节点和本机的流量在这台机器上实时统计。'
</script>

<template>
  <PageHeader title="流量与用量" sub="这台机器、每个节点、每个人、每台服务器用了多少流量">
    <template #primary>
      <a-button type="primary" :loading="syncing" @click="refresh">
        <template #icon>
          <SyncOutlined />
        </template>
        立即同步
      </a-button>
    </template>
    <template #extra>
      <a-button :href="exportHref" download>
        <template #icon>
          <DownloadOutlined />
        </template>
        导出 CSV
      </a-button>
    </template>
  </PageHeader>

  <div class="sy-stack">
    <div class="flex flex-wrap items-center gap-2">
      <a-segmented v-model:value="range" :options="rangeOptions" />
      <InfoTip :text="SYNC_NOTE" />
    </div>

    <a-alert v-if="results && results.length" :type="results.every(r => r.ok) ? 'success' : 'warning'" show-icon closable @close="results = null">
      <template #title>
        同步结果
      </template>
      <template #description>
        <ul class="m-0 pl-4 text-body-sm">
          <li v-for="r in results" :key="r.serverId">
            {{ r.name }}：<span v-if="r.ok" class="text-sy-ok">成功，拉到 {{ r.hours }} 小时的数据</span><span v-else class="text-sy-bad">{{ r.error || '失败' }}</span>
          </li>
        </ul>
      </template>
    </a-alert>

    <SectionCard v-if="alerts.count" :title="`提醒（${alerts.count}）`">
      <AlertsList @open="onAlert" />
    </SectionCard>

    <div class="sy-uv-top">
      <HostTrafficCard />
      <SectionCard title="经过 Switchyard 的流量" :loading="loading && !!gateway">
        <template #extra>
          <span v-if="gwTotals" class="text-caption text-sy-muted sy-uv-gwtot">
            今日 <span class="mono">{{ formatBytes(gwTotals.today.up + gwTotals.today.down) }}</span>
            · 本月 <span class="mono">{{ formatBytes(gwTotals.month.up + gwTotals.month.down) }}</span>
            · 最近 {{ rangeLabel }} <span class="mono">{{ formatBytes(gwTotals.range.up + gwTotals.range.down) }}</span>
          </span>
        </template>
        <a-skeleton v-if="!gateway && loading" active />
        <UsageChart
          v-else
          :series="gwSeries"
          :from="gateway?.from ?? ''"
          :to="gateway?.to ?? ''"
          :step="gateway?.step ?? 3600"
          :height="180"
          :empty-text="gateway ? '这段时间还没有流量经过 Switchyard' : '读取失败，可能是服务端版本较旧'"
        />
      </SectionCard>
    </div>

    <a-tabs v-model:active-key="tableTab" :items="tabItems" class="sy-uv-tabs" />

    <NodeTrafficPanel v-if="tableTab === 'nodes'" ref="nodePanel" :range="range" />

    <template v-else>
      <a-alert v-if="loadFailed && !subRows.length && !servers" type="warning" show-icon title="用量读取失败">
        <template #action>
          <a-button size="small" :loading="loading" @click="load">
            重试
          </a-button>
        </template>
      </a-alert>

      <div class="sy-uv-kpis">
        <StatTile label="今日" :value="formatBytes(kpi?.today ?? 0)" />
        <StatTile label="本月" :value="formatBytes(kpi?.month ?? 0)" />
        <StatTile :label="`最近 ${rangeLabel}`" :value="formatBytes(kpi?.rangeTotal ?? 0)" />
        <StatTile v-if="!mobile" label="活跃用户" :value="kpi?.activeSubscribers ?? 0" sub="24 小时内有流量" />
      </div>

      <SectionCard title="趋势" :loading="loading && !!summary">
        <template #extra>
          <a-segmented v-model:value="by" :options="byOptions" size="small" />
        </template>
        <a-skeleton v-if="!summary" active />
        <UsageChart
          v-else
          :series="summary.series"
          :from="summary.from"
          :to="summary.to"
          :step="summary.step"
          :empty-text="servers && !servers.rows.length ? '还没有出口服务器。添加服务器并部署后，这里会显示每个人的用量' : '这段时间还没有用量数据。服务器开启统计并部署后，每 15 分钟更新一次'"
        />
      </SectionCard>

      <SectionCard :title="tableTab === 'users' ? '用户' : '服务器'">
        <template #extra>
          <span v-if="tableTab === 'users' && (owner.up || owner.down)" class="text-caption text-sy-faint">本机（Switchyard 自己的设备）：{{ formatBytes(owner.up + owner.down) }}</span>
        </template>
        <UsageSubscribersTable v-if="tableTab === 'users'" :rows="subRows" :loading="loading && !subRows.length" :now="now" @detail="openDetail" @renew="renew" @toggle="toggle" />
        <UsageServersTable v-else :rows="servers?.rows ?? []" :loading="loading && !servers" :now="now" @changed="loadTables" />
      </SectionCard>
    </template>
  </div>

  <RenewModal v-model:open="renewOpen" :subscriber="renewing" @done="loadTables" />
  <UsageSubscriberDrawer
    v-model:open="detailOpen"
    :id="detail?.id ?? null"
    :name="detail?.name ?? ''"
    :range="range"
    :from="summary?.from ?? ''"
    :to="summary?.to ?? ''"
  />
</template>

<style scoped>
.sy-uv-top {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 16px;
}
@media (min-width: 1100px) {
  .sy-uv-top { grid-template-columns: minmax(0, 5fr) minmax(0, 6fr); }
}
.sy-uv-gwtot { white-space: normal; }
.sy-uv-kpis {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 12px;
}
@media (min-width: 640px) {
  .sy-uv-kpis { grid-template-columns: repeat(4, minmax(0, 1fr)); }
}
@media (max-width: 639px) {
  .sy-uv-kpis :deep(.sy-st) { padding: 10px 12px; }
  .sy-uv-kpis :deep(.sy-st-value) { font-size: 16px; line-height: 24px; }
}
.sy-uv-tabs :deep(.ant-tabs-nav) { margin-bottom: 0; }
</style>
