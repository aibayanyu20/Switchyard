<script setup lang="ts">
import type { HostTrafficStatus, UsageServerRow } from '@/api/types'
import { computed, onBeforeUnmount, onMounted, shallowRef } from 'vue'
import { RouterLink } from 'vue-router'
import { usageApi } from '@/api'
import QuotaBar from '@/components/subscriptions/QuotaBar.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useLiveTopic } from '@/composables/useLive'
import { GB } from '@/utils/subscriptions'
import { daysUntil, warnPercentsOf } from '@/utils/traffic'

/**
 * v0.16 控制台 流量额度: this host first, then every server with 用量统计 on — this period
 * against its plan, worst first. Servers come from GET /api/usage/servers (refreshed every
 * 5 min; sy-agent data only changes every 15 min), the host from the live `host` topic.
 */
const props = withDefaults(defineProps<{ limit?: number }>(), { limit: 4 })
const { data: host } = useLiveTopic<HostTrafficStatus>('host', { fallbackMs: 30_000 })
const servers = shallowRef<UsageServerRow[] | null>(null)
let timer: ReturnType<typeof setInterval> | undefined

async function load() {
  try {
    servers.value = (await usageApi.servers('24h')).rows ?? []
  }
  catch {
    servers.value ??= []
  }
}
onMounted(() => {
  void load()
  timer = setInterval(() => void load(), 5 * 60_000)
})
onBeforeUnmount(() => timer && clearInterval(timer))

interface Row {
  key: string
  name: string
  used: number
  quota: number
  projected: number
  thresholds: number[]
  mode: UsageServerRow['trafficMode']
  level: UsageServerRow['level']
  periodEnd: string | null
  to: { path: string, query?: Record<string, string>, hash?: string }
  rank: number
}
const LEVEL_RANK = { crit: 3, warn: 2, ok: 1 } as const

const rows = computed<Row[]>(() => {
  const out: Row[] = []
  const h = host.value
  if (h?.available) {
    out.push({
      key: 'host',
      name: `本机 ${h.iface}`.trim(),
      used: h.quota?.used ?? 0,
      quota: h.quota?.quotaBytes ?? 0,
      projected: h.quota?.projected ?? 0,
      thresholds: warnPercentsOf(h.settings?.warnPercents),
      mode: h.quota?.mode ?? h.settings?.trafficMode,
      level: h.quota?.level,
      periodEnd: h.quota?.periodEnd ?? null,
      to: { path: '/usage', query: { tab: 'nodes' }, hash: '#host' },
      rank: 100,
    })
  }
  const list = (servers.value ?? []).filter(s => s.statsEnabled)
  for (const s of list) {
    const quota = (s.trafficQuotaGb ?? 0) * GB
    out.push({
      key: `server:${s.id}`,
      name: s.name,
      used: s.periodUsed ?? s.periodTraffic ?? 0,
      quota,
      projected: s.projected ?? 0,
      thresholds: warnPercentsOf(s.warnPercents),
      mode: s.trafficMode,
      level: s.level,
      periodEnd: s.periodEnd ?? null,
      to: { path: '/usage', query: { tab: 'servers' } },
      rank: (quota ? LEVEL_RANK[s.level ?? 'ok'] * 10 : 0) + (quota ? Math.min(9, (s.pct ?? 0) / 11) : 0),
    })
  }
  return out.sort((a, b) => b.rank - a.rank)
})
const shown = computed(() => rows.value.slice(0, props.limit))
const more = computed(() => Math.max(0, rows.value.length - shown.value.length))
const loaded = computed(() => servers.value !== null || !!host.value)
const nextReset = computed(() => {
  const r = shown.value.find(x => x.quota && x.periodEnd)
  return r ? daysUntil(r.periodEnd) : null
})
</script>

<template>
  <SectionCard title="流量额度">
    <template #extra>
      <RouterLink :to="{ path: '/usage', query: { tab: 'servers' } }" class="text-body-sm sy-qo-more">
        管理额度 ›
      </RouterLink>
    </template>
    <div v-if="!loaded" class="text-body-sm text-sy-faint">
      —
    </div>
    <div v-else-if="!rows.length" class="text-body-sm text-sy-muted">
      还没有可以统计流量的机器。<span v-if="host && !host.available">{{ host.reason || '本机流量统计只支持 Linux' }}；</span>我的服务器开启「用量统计」后，这里会显示每台的本期流量和额度。
    </div>
    <ul v-else class="sy-qo">
      <li v-for="r in shown" :key="r.key" class="sy-qo-row">
        <RouterLink :to="r.to" class="sy-qo-name truncate" :title="r.name">
          {{ r.name }}
        </RouterLink>
        <QuotaBar
          v-if="r.quota"
          :used="r.used"
          :quota="r.quota"
          :projected="r.projected"
          :thresholds="r.thresholds"
          :mode="r.mode"
          :level="r.level"
          compact
        />
        <span v-else class="text-body-sm text-sy-faint">
          未设置额度 · <RouterLink :to="r.to">设置 ›</RouterLink>
        </span>
      </li>
    </ul>
    <div v-if="more || nextReset !== null" class="text-caption text-sy-faint mt-2">
      <span v-if="more">另外 {{ more }} 台在「流量与用量」里</span>
      <template v-if="more && nextReset !== null">
        ·
      </template>
      <span v-if="nextReset !== null">离本期结束还剩 {{ nextReset }} 天</span>
    </div>
  </SectionCard>
</template>

<style scoped>
.sy-qo-more { color: var(--sy-muted); white-space: nowrap; }
.sy-qo-more:hover { color: var(--sy-accent); }
.sy-qo { margin: 0; padding: 0; list-style: none; display: grid; gap: 12px; }
.sy-qo-row {
  display: grid;
  grid-template-columns: minmax(80px, 30%) minmax(0, 1fr);
  align-items: center;
  gap: 12px;
}
.sy-qo-name {
  font-size: 13px;
  line-height: 20px;
  font-weight: 500;
  color: var(--sy-fg);
}
.sy-qo-name:hover { color: var(--sy-accent); }
@media (max-width: 479px) {
  .sy-qo-row { grid-template-columns: minmax(0, 1fr); gap: 4px; }
}
</style>
