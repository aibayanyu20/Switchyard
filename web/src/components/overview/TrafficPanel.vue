<script setup lang="ts">
import type { GatewayLive, HostTrafficStatus } from '@/api/types'
import type { RateSample } from '@/utils/traffic'
import { computed, shallowRef, watch } from 'vue'
import { RouterLink } from 'vue-router'
import LiveStale from '@/components/common/LiveStale.vue'
import LiveRateChart from '@/components/overview/LiveRateChart.vue'
import QuotaBar from '@/components/subscriptions/QuotaBar.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useLiveTopic } from '@/composables/useLive'
import { formatBytes, formatRate } from '@/utils/format'
import { periodLabel, pushSample, warnPercentsOf } from '@/utils/traffic'

/**
 * v0.16 控制台 实时流量: everything that passes through Switchyard (proxy + 旁路由), pushed every
 * 2 s while shown — ↓/↑ now, today, this host's billing period, a 2-minute chart and the
 * 直连 / 走节点 / 短连接 split. Numbers show 「—」 until the first push.
 */
const SLOTS = 60
const { data: gw, stale } = useLiveTopic<GatewayLive>('gateway', { fast: true })
const { data: host } = useLiveTopic<HostTrafficStatus>('host', { fallbackMs: 30_000 })

const history = shallowRef<readonly RateSample[]>([])
watch(gw, (g) => {
  if (!g?.available || !g.polledAt)
    return
  history.value = pushSample(history.value, { at: g.polledAt, up: g.upRate, down: g.downRate }, SLOTS)
})

const ready = computed(() => !!gw.value?.available)
const down = computed(() => (ready.value ? formatRate(gw.value!.downRate) : '—'))
const up = computed(() => (ready.value ? formatRate(gw.value!.upRate) : '—'))
const split = computed(() => {
  const s = gw.value?.split
  if (!ready.value || !s)
    return null
  const r = (x: { upRate: number, downRate: number } | undefined) => (x?.upRate ?? 0) + (x?.downRate ?? 0)
  return [
    { key: 'direct', label: '直连', rate: r(s.direct) },
    { key: 'proxied', label: '走节点', rate: r(s.proxied) },
    { key: 'other', label: '短连接 / 未归属', rate: r(s.other) },
  ]
})
const hostQuota = computed(() => (host.value?.available ? host.value.quota : null))
const hostPeriod = computed(() => periodLabel(hostQuota.value?.periodStart, hostQuota.value?.periodEnd))
const thresholds = computed(() => warnPercentsOf(host.value?.settings?.warnPercents))
const unavailableReason = computed(() => {
  if (gw.value && !gw.value.available)
    return '暂时拿不到流量数据：代理服务可能还没启动，或正在重启'
  return ''
})
const TIP = '设备通过代理或旁路由经过 Switchyard 的全部流量。下载 = 从网上下到设备，上传 = 从设备发出去。'
</script>

<template>
  <SectionCard title="实时流量" description="全部经过 Switchyard 的流量">
    <template #extra>
      <LiveStale :show="stale" />
      <InfoTip :text="TIP" />
      <RouterLink :to="{ path: '/usage', query: { tab: 'nodes' } }" class="text-body-sm sy-tp-more">
        流量统计 ›
      </RouterLink>
    </template>

    <div class="sy-tp-tiles" :class="{ 'sy-stale': stale }">
      <div class="sy-tp-tile">
        <span class="text-caption text-sy-muted"><span aria-hidden="true" class="sy-tp-down">↓</span> 下载</span>
        <span class="sy-tp-num mono sy-tp-down">{{ down }}</span>
      </div>
      <div class="sy-tp-tile">
        <span class="text-caption text-sy-muted"><span aria-hidden="true" class="sy-tp-up">↑</span> 上传</span>
        <span class="sy-tp-num mono sy-tp-up">{{ up }}</span>
      </div>
      <div class="sy-tp-tile">
        <span class="text-caption text-sy-muted">今日</span>
        <span class="text-body mono">
          <span aria-hidden="true">↓</span><span class="sr-only">下载</span> {{ gw ? formatBytes(gw.today?.down ?? 0) : '—' }}
        </span>
        <span class="text-body-sm mono text-sy-muted">
          <span aria-hidden="true">↑</span><span class="sr-only">上传</span> {{ gw ? formatBytes(gw.today?.up ?? 0) : '—' }}
        </span>
      </div>
      <RouterLink v-if="hostQuota" :to="{ path: '/usage', query: { tab: 'nodes' }, hash: '#host' }" class="sy-tp-tile sy-tp-tile--link">
        <span class="text-caption text-sy-muted">本机网卡 本期<template v-if="hostPeriod"> · <span class="mono">{{ hostPeriod }}</span></template></span>
        <template v-if="hostQuota.quotaBytes">
          <QuotaBar
            :used="hostQuota.used"
            :quota="hostQuota.quotaBytes"
            :projected="hostQuota.projected"
            :thresholds="thresholds"
            :mode="hostQuota.mode"
            :level="hostQuota.level"
            compact
          />
        </template>
        <template v-else>
          <span class="text-body mono">{{ formatBytes(hostQuota.rx + hostQuota.tx) }}</span>
          <span class="text-caption text-sy-faint">未设置额度</span>
        </template>
      </RouterLink>
    </div>

    <div v-if="unavailableReason" class="text-body-sm text-sy-muted mt-3">
      {{ unavailableReason }}
    </div>
    <template v-else>
      <LiveRateChart class="mt-3" :class="{ 'sy-stale': stale }" :samples="history" :slots="SLOTS" :interval-sec="gw?.intervalSec || 2" />
      <div class="sy-tp-legend text-caption">
        <span><i class="sy-tp-key sy-tp-key--down" aria-hidden="true" />下载</span>
        <span><i class="sy-tp-key sy-tp-key--up" aria-hidden="true" />上传</span>
        <span class="flex-1" />
        <template v-if="split">
          <span v-for="s in split" :key="s.key" class="text-sy-muted">{{ s.label }} <span class="mono">{{ formatRate(s.rate) }}</span></span>
        </template>
      </div>
    </template>
    <div v-if="host && !host.available" class="text-caption text-sy-faint mt-2">
      {{ host.reason || '本机流量统计只支持 Linux' }}
    </div>
  </SectionCard>
</template>

<style scoped>
.sy-tp-more { color: var(--sy-muted); white-space: nowrap; }
.sy-tp-more:hover { color: var(--sy-accent); }
.sy-tp-tiles {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}
@media (min-width: 768px) {
  .sy-tp-tiles { grid-template-columns: 1fr 1fr 1fr 1.4fr; }
}
.sy-tp-tile {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
  padding: 12px 14px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
  color: var(--sy-fg);
  text-decoration: none;
}
.sy-tp-tile--link:hover { box-shadow: inset 0 0 0 1px var(--sy-accent); }
.sy-tp-num {
  font-size: 22px;
  line-height: 30px;
  font-weight: 600;
  min-width: 10ch;
  white-space: nowrap;
}
.sy-tp-down { color: var(--sy-down, var(--sy-accent)); }
.sy-tp-up { color: var(--sy-up, var(--sy-signal)); }
.sy-tp-legend {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 14px;
  margin-top: 6px;
  color: var(--sy-muted);
}
.sy-tp-key {
  display: inline-block;
  width: 10px;
  height: 3px;
  margin-inline-end: 6px;
  border-radius: 2px;
  vertical-align: middle;
}
.sy-tp-key--down { background: var(--sy-down, var(--sy-accent)); }
.sy-tp-key--up { background: var(--sy-up, var(--sy-signal)); }
@media (max-width: 479px) {
  .sy-tp-num { font-size: 18px; line-height: 26px; min-width: 0; }
}
</style>
