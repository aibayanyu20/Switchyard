<script setup lang="ts">
import type { UsageBy, UsageRange, UsageRefreshResult, UsageServers, UsageSubscriberRow, UsageSummary } from '@/api/types'
import { DownloadOutlined, SyncOutlined } from '@antdv-next/icons'
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useRouter } from 'vue-router'
import { subscribersApi, usageApi } from '@/api'
import RenewModal from '@/components/subscriptions/RenewModal.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import StatTile from '@/components/ui/StatTile.vue'
import AlertsList from '@/components/usage/AlertsList.vue'
import UsageChart from '@/components/usage/UsageChart.vue'
import UsageServersTable from '@/components/usage/UsageServersTable.vue'
import UsageSubscriberDrawer from '@/components/usage/UsageSubscriberDrawer.vue'
import UsageSubscribersTable from '@/components/usage/UsageSubscribersTable.vue'
import { useNow } from '@/composables/useNow'
import { useAlertsStore } from '@/stores/alerts'
import { confirm, feedback } from '@/utils/feedback'
import { formatBytes } from '@/utils/gateway'

/** 用量 (v0.10): KPIs, stacked trend, alerts, per-user and per-server tables, 立即同步, CSV. */
const router = useRouter()
const alerts = useAlertsStore()
const now = useNow()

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

const summary = shallowRef<UsageSummary | null>(null)
const subRows = ref<UsageSubscriberRow[]>([])
const owner = ref({ up: 0, down: 0 })
const servers = shallowRef<UsageServers | null>(null)
const loading = ref(false)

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
}
async function load() {
  loading.value = true
  try {
    await Promise.all([loadSummary(), loadTables(), alerts.load()])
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
  timer = setInterval(() => void load(), 5 * 60_000)
})
onBeforeUnmount(() => timer && clearInterval(timer))

const kpi = computed(() => summary.value?.kpi)
const rangeLabel = computed(() => rangeOptions.find(o => o.value === range.value)?.label ?? '')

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
  else if (target.kind === 'ext') {
    void router.push({ name: 'subscriptions', query: { tab: 'external', ext: String(target.id) } })
  }
}

const tableTab = ref<'users' | 'servers'>('users')
</script>

<template>
  <PageHeader title="用量" sub="每个人、每台服务器用了多少流量">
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
      <span class="flex-1" />
      <span class="text-caption text-sy-faint">数字是大概值，每 15 分钟从服务器拉一次（需要保存了 SSH 登录信息）</span>
    </div>

    <div class="sy-uv-kpis">
      <StatTile label="今日" :value="formatBytes(kpi?.today ?? 0)" />
      <StatTile label="本月" :value="formatBytes(kpi?.month ?? 0)" />
      <StatTile :label="`最近 ${rangeLabel}`" :value="formatBytes(kpi?.rangeTotal ?? 0)" />
      <StatTile label="活跃用户" :value="kpi?.activeSubscribers ?? 0" sub="24 小时内有流量" />
      <StatTile label="未处理提醒" :value="alerts.count" :tone="alerts.count ? 'warn' : undefined" />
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

    <SectionCard v-if="alerts.count" :title="`提醒（${alerts.count}）`">
      <AlertsList @open="onAlert" />
    </SectionCard>

    <SectionCard>
      <template #extra>
        <span v-if="tableTab === 'users' && (owner.up || owner.down)" class="text-caption text-sy-faint">本机（Switchyard 自己的设备）：{{ formatBytes(owner.up + owner.down) }}</span>
      </template>
      <a-tabs
        v-model:active-key="tableTab"
        :items="[{ key: 'users', label: `用户 ${subRows.length}` }, { key: 'servers', label: `服务器 ${servers?.rows.length ?? 0}` }]"
        class="sy-uv-tabs"
      />
      <UsageSubscribersTable v-if="tableTab === 'users'" :rows="subRows" :loading="loading && !subRows.length" :now="now" @detail="openDetail" @renew="renew" @toggle="toggle" />
      <UsageServersTable v-else :rows="servers?.rows ?? []" :loading="loading && !servers" :now="now" @changed="loadTables" />
    </SectionCard>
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
.sy-uv-kpis {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}
@media (min-width: 640px) {
  .sy-uv-kpis { grid-template-columns: repeat(3, minmax(0, 1fr)); }
}
@media (min-width: 1100px) {
  .sy-uv-kpis { grid-template-columns: repeat(5, minmax(0, 1fr)); }
}
.sy-uv-tabs :deep(.ant-tabs-nav) { margin-bottom: 8px; }
</style>
