<script setup lang="ts">
import { BellOutlined, RightOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import { useAlertsStore } from '@/stores/alerts'
import { ALERT_KIND_LABEL } from '@/utils/subscriptions'

/** 首页: 「有 N 条提醒」 (流量快用完、到期、采集中断 …) linking to 用量. Hidden when there are none. */
const alerts = useAlertsStore()
const top = computed(() => alerts.open.slice(0, 3))
const worst = computed(() => alerts.open.some(a => a.level === 'crit') ? 'bad' : 'warn')
</script>

<template>
  <RouterLink v-if="alerts.count" :to="{ name: 'usage' }" class="sy-ac" :class="`sy-tone-${worst}`">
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
  border: 1px solid var(--tone);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-surface);
  color: var(--sy-fg);
  text-decoration: none;
}
.sy-ac:hover { box-shadow: var(--sy-e1); }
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
