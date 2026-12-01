<script setup lang="ts">
import { BellOutlined, RightOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import { useAlertsStore } from '@/stores/alerts'
import { ALERT_KIND_LABEL, alertLink } from '@/utils/subscriptions'

/** 控制台: 「有 N 条提醒」 (流量快用完、到期、采集中断 …) linking to 流量与用量. Hidden when there are none. */
const alerts = useAlertsStore()
// v0.16: 流量额度 alerts (this host, then servers) first — they need action before the month ends
const QUOTA_FIRST: Record<string, number> = { host_quota: 0, server_quota: 1 }
const LEVEL: Record<string, number> = { crit: 0, warn: 1, info: 2 }
const top = computed(() => [...alerts.open]
  .sort((a, b) => (QUOTA_FIRST[a.kind] ?? 9) - (QUOTA_FIRST[b.kind] ?? 9) || (LEVEL[a.level] ?? 3) - (LEVEL[b.level] ?? 3))
  .slice(0, 3))
// one alert: go straight to what it is about (e.g. 本机流量 → the host card)
const to = computed(() => (alerts.count === 1 && alerts.open[0] ? alertLink(alerts.open[0].ref) : null) ?? { name: 'usage' })
const worst = computed(() => alerts.open.some(a => a.level === 'crit') ? 'bad' : 'warn')
</script>

<template>
  <RouterLink v-if="alerts.count" :to="to" class="sy-ac" :class="`sy-tone-${worst}`">
    <span class="sy-ac-icon" aria-hidden="true"><BellOutlined /></span>
    <span class="min-w-0 flex-1">
      <span class="block text-body font-600">有 {{ alerts.count }} 条提醒要处理</span>
      <span v-for="a in top" :key="a.id" class="block text-body-sm text-sy-muted truncate">
        {{ ALERT_KIND_LABEL[a.kind] ?? a.kind }}：{{ a.message }}
      </span>
    </span>
    <RightOutlined class="text-sy-faint" />
  </RouterLink>
</template>

<style scoped>
.sy-ac {
  display: flex;
  align-items: center;
  gap: 14px;
  min-width: 0;
  padding: 14px 16px;
  border: 1px solid color-mix(in srgb, var(--tone) 55%, var(--sy-line));
  border-radius: var(--sy-radius-lg);
  background: var(--sy-surface);
  color: var(--sy-fg);
  text-decoration: none;
}
.sy-ac:hover { box-shadow: var(--sy-e1); }
@media (prefers-color-scheme: dark) {
  :root:not([data-theme='light']) .sy-ac { border-color: color-mix(in srgb, var(--tone) 35%, transparent); }
}
:root[data-theme='dark'] .sy-ac { border-color: color-mix(in srgb, var(--tone) 35%, transparent); }
.sy-ac-icon {
  flex: none;
  display: grid;
  place-items: center;
  width: 40px;
  height: 40px;
  border-radius: var(--sy-radius-lg);
  background: var(--tone-soft);
  color: var(--tone);
  font-size: 18px;
}
</style>
