<script setup lang="ts">
import type { UsageSubscriberRow } from '@/api/types'
import type { UsageSortKey } from '@/utils/subscriptions'
import { computed } from 'vue'
import QuotaBar from '@/components/subscriptions/QuotaBar.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { relativeTime } from '@/utils/cards'
import { formatTime } from '@/utils/format'
import { formatBytes } from '@/utils/gateway'
import { clientName, compareUsageRows, expiryText, subscriberStatus } from '@/utils/subscriptions'

/** 用户表: period use vs quota, range traffic, expiry, last active, peak IPs, last client; 续期 / 停用. */
defineProps<{ rows: UsageSubscriberRow[], loading: boolean, now: number }>()
const emit = defineEmits<{ detail: [row: UsageSubscriberRow], renew: [row: UsageSubscriberRow], toggle: [row: UsageSubscriberRow] }>()
const mobile = useMediaQuery('(max-width: 767px)')

const sorter = (key: UsageSortKey) => (a: UsageSubscriberRow, b: UsageSubscriberRow) => compareUsageRows(a, b, key)
const columns = computed(() => [
  { title: '用户', key: 'name', dataIndex: 'name', sorter: sorter('name'), fixed: mobile.value ? undefined : 'left' as const, width: 180 },
  { title: '本期 / 额度', key: 'period', sorter: sorter('periodUsed'), width: 200 },
  { title: '所选范围', key: 'range', sorter: sorter('range'), defaultSortOrder: 'descend' as const, width: 120 },
  { title: '到期', key: 'expiry', sorter: sorter('expiresAt'), width: 140 },
  { title: '最后在线', key: 'lastActive', sorter: sorter('lastActive'), width: 110 },
  { title: '峰值 IP', key: 'ips', sorter: sorter('peakIps24h'), width: 90 },
  { title: '客户端', key: 'client', width: 130 },
  { title: '', key: 'actions', width: 130 },
])
</script>

<template>
  <a-table
    :columns="columns"
    :data-source="rows"
    :loading="loading"
    row-key="id"
    size="middle"
    :pagination="{ defaultPageSize: 20, hideOnSinglePage: true }"
    :scroll="{ x: 1100 }"
    :locale="{ emptyText: '还没有订阅用户' }"
  >
    <template #bodyCell="{ column, record }">
      <template v-if="column.key === 'name'">
        <button type="button" class="sy-ust-name" @click="emit('detail', record)">
          {{ record.name }}
        </button>
        <div class="mt-0.5">
          <StatusBadge v-bind="subscriberStatus(record, now)" variant="dot" />
        </div>
      </template>
      <template v-else-if="column.key === 'period'">
        <QuotaBar :used="record.periodUsed" :quota="record.quotaBytes" compact />
      </template>
      <template v-else-if="column.key === 'range'">
        <span class="mono">{{ formatBytes(record.rangeUp + record.rangeDown) }}</span>
        <div class="text-caption text-sy-faint mono">
          ↑{{ formatBytes(record.rangeUp) }} ↓{{ formatBytes(record.rangeDown) }}
        </div>
      </template>
      <template v-else-if="column.key === 'expiry'">
        <span class="text-body-sm" :class="expiryText(record.expiresAt, now).tone !== 'neutral' ? `text-sy-${expiryText(record.expiresAt, now).tone}` : ''">
          {{ expiryText(record.expiresAt, now).date || '长期' }}
        </span>
        <div v-if="record.expiresAt" class="text-caption text-sy-faint">
          {{ expiryText(record.expiresAt, now).left }}
        </div>
      </template>
      <template v-else-if="column.key === 'lastActive'">
        <span class="text-body-sm" :title="record.lastActive ? formatTime(record.lastActive) : undefined">{{ relativeTime(record.lastActive, now) || '—' }}</span>
      </template>
      <template v-else-if="column.key === 'ips'">
        <a-tooltip :title="`24 小时内同时在线最多 ${record.peakIps24h} 个 IP；有 ${record.fetchIps24h} 个 IP 拉过订阅`">
          <span class="mono" :class="{ 'text-sy-warn': record.peakIps24h > 3 }">{{ record.peakIps24h }}</span>
        </a-tooltip>
      </template>
      <template v-else-if="column.key === 'client'">
        <span class="text-body-sm" :title="record.lastFetchUa">{{ clientName(record.lastFetchUa) || '—' }}</span>
        <div v-if="record.lastFetchAt" class="text-caption text-sy-faint">
          {{ relativeTime(record.lastFetchAt, now) }}
        </div>
      </template>
      <template v-else-if="column.key === 'actions'">
        <div class="flex gap-2">
          <a-button type="link" size="small" class="px-0!" @click="emit('renew', record)">
            续期
          </a-button>
          <a-button type="link" size="small" class="px-0!" :danger="record.enabled" @click="emit('toggle', record)">
            {{ record.enabled ? '停用' : '启用' }}
          </a-button>
        </div>
      </template>
    </template>
  </a-table>
</template>

<style scoped>
.sy-ust-name {
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  font-weight: 500;
  color: var(--sy-fg);
  text-align: start;
  cursor: pointer;
}
.sy-ust-name:hover { color: var(--sy-accent); }
</style>
