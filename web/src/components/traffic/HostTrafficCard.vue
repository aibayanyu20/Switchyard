<script setup lang="ts">
import type { HostTrafficStatus } from '@/api/types'
import { SettingOutlined } from '@antdv-next/icons'
import { computed, ref } from 'vue'
import LiveStale from '@/components/common/LiveStale.vue'
import QuotaBar from '@/components/subscriptions/QuotaBar.vue'
import HostTrafficDialog from '@/components/traffic/HostTrafficDialog.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useLiveTopic } from '@/composables/useLive'
import { formatBytes, formatRate } from '@/utils/format'
import { modeChip, periodLabel, warnPercentsOf } from '@/utils/traffic'

/**
 * v0.16 本机 (this Switchyard host): its network card's live in/out speed, today, this billing
 * period against the quota (with projection), and 设置 (network card + quota). Pushed over the
 * live `host` topic. On non-Linux hosts the server reports available:false — shown as one line.
 */
const { data, stale, refresh } = useLiveTopic<HostTrafficStatus>('host', { fallbackMs: 30_000 })
const dialogOpen = ref(false)

const host = computed(() => data.value)
const quota = computed(() => host.value?.quota)
const period = computed(() => periodLabel(quota.value?.periodStart, quota.value?.periodEnd))
const thresholds = computed(() => warnPercentsOf(host.value?.settings?.warnPercents))
const chip = computed(() => modeChip(host.value?.settings?.trafficMode))
const NIC_NOTE = '这是网卡的总流量，和云服务商计量的口径一样。旁路由的局域网设备流量进出都经过这块网卡，所以入站和出站都包含代理流量；按用户统计的用量是另一套估算。'
</script>

<template>
  <SectionCard id="host" title="本机流量">
    <template #extra>
      <LiveStale :show="stale" />
      <span v-if="host?.available" class="text-caption text-sy-faint">
        网卡 <span class="mono">{{ host.iface || '—' }}</span>{{ host.ifaceAuto ? '（自动）' : '' }}
        <InfoTip :text="NIC_NOTE" />
      </span>
      <a-button size="small" :disabled="!host?.available" @click="dialogOpen = true">
        <template #icon>
          <SettingOutlined />
        </template>
        设置
      </a-button>
    </template>

    <div v-if="!host" class="sy-htc-grid" aria-busy="true">
      <div v-for="i in 3" :key="i" class="sy-htc-cell">
        <span class="text-caption text-sy-faint">&nbsp;</span>
        <span class="text-title mono text-sy-faint">—</span>
      </div>
    </div>
    <div v-else-if="!host.available" class="text-body-sm text-sy-muted">
      {{ host.reason || '本机流量统计只支持 Linux' }}
    </div>
    <div v-else class="grid gap-4">
      <div class="sy-htc-grid" :class="{ 'sy-stale': stale }">
        <div class="sy-htc-cell">
          <span class="text-caption text-sy-muted">入站（下载到本机）</span>
          <span class="text-title mono sy-htc-down">{{ formatRate(host.rxRate) }}</span>
          <span class="text-caption text-sy-faint">今日 <span class="mono">{{ formatBytes(host.today?.rx ?? 0) }}</span></span>
        </div>
        <div class="sy-htc-cell">
          <span class="text-caption text-sy-muted">出站（从本机发出）</span>
          <span class="text-title mono sy-htc-up">{{ formatRate(host.txRate) }}</span>
          <span class="text-caption text-sy-faint">今日 <span class="mono">{{ formatBytes(host.today?.tx ?? 0) }}</span></span>
        </div>
        <div class="sy-htc-cell">
          <span class="text-caption text-sy-muted">本期合计<template v-if="period"> · <span class="mono">{{ period }}</span></template></span>
          <span class="text-title mono">{{ formatBytes((quota?.rx ?? 0) + (quota?.tx ?? 0)) }}</span>
          <span class="text-caption text-sy-faint">入 <span class="mono">{{ formatBytes(quota?.rx ?? 0) }}</span> · 出 <span class="mono">{{ formatBytes(quota?.tx ?? 0) }}</span></span>
        </div>
      </div>
      <div v-if="quota?.quotaBytes" class="grid gap-1">
        <div class="text-body-sm font-500">
          流量额度<span v-if="chip" class="text-sy-faint font-400"> · {{ chip }}</span>
        </div>
        <QuotaBar
          :used="quota.used"
          :quota="quota.quotaBytes"
          :projected="quota.projected"
          :thresholds="thresholds"
          :mode="quota.mode"
          :period-end="quota.periodEnd"
          :level="quota.level"
        />
      </div>
      <div v-else class="text-body-sm text-sy-muted">
        没设置流量额度。云服务器按月限流量的话，
        <a-button type="link" size="small" class="px-0!" @click="dialogOpen = true">
          设置额度
        </a-button>
        后快用完会提醒你。
      </div>
    </div>
  </SectionCard>
  <HostTrafficDialog v-model:open="dialogOpen" :status="host" @saved="refresh" />
</template>

<style scoped>
.sy-htc-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 12px;
}
@media (max-width: 639px) {
  .sy-htc-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .sy-htc-cell:last-child { grid-column: 1 / -1; }
}
.sy-htc-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
  padding: 12px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
}
.sy-htc-cell .text-title { min-width: 9ch; }
.sy-htc-down { color: var(--sy-down, var(--sy-accent)); }
.sy-htc-up { color: var(--sy-up, var(--sy-signal)); }
</style>
