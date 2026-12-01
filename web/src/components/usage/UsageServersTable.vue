<script setup lang="ts">
import type { UsageServerRow } from '@/api/types'
import type { QuotaFormValue } from '@/utils/traffic'
import { computed, ref } from 'vue'
import { serverExtrasApi } from '@/api'
import QuotaBar from '@/components/subscriptions/QuotaBar.vue'
import TrafficQuotaForm from '@/components/traffic/TrafficQuotaForm.vue'
import { relativeTime } from '@/utils/cards'
import { feedback } from '@/utils/feedback'
import { formatBytes, formatTime, periodLabel } from '@/utils/format'
import { GB } from '@/utils/subscriptions'
import { quotaFormOf, quotaFormProblem, warnPercentsOf } from '@/utils/traffic'

/**
 * 服务器表: this period's traffic vs the VPS plan (by 计费方式, with a month-end projection and
 * the warn thresholds), 采集状态, 统计开关, 设置流量额度.
 */
defineProps<{ rows: UsageServerRow[], loading: boolean, now: number }>()
const emit = defineEmits<{ changed: [] }>()

const columns = [
  { title: '服务器', key: 'name', dataIndex: 'name', width: 160 },
  { title: '本期流量 / 额度', key: 'traffic', width: 280 },
  { title: '所选范围（用户）', key: 'range', width: 140, align: 'right' as const },
  { title: '采集', key: 'sync', width: 200 },
  { title: '统计', key: 'stats', width: 80 },
  { title: '', key: 'actions', width: 110 },
]

const toggling = ref(new Set<number>())
async function toggleStats(r: UsageServerRow, on: boolean) {
  toggling.value = new Set([...toggling.value, r.id])
  try {
    await serverExtrasApi.save(r.id, { statsEnabled: on })
    feedback.message.success(on ? '已开启统计，下次部署时安装采集程序' : '已关闭统计，下次部署时移除采集程序')
    emit('changed')
  }
  catch {}
  finally {
    const s = new Set(toggling.value)
    s.delete(r.id)
    toggling.value = s
  }
}

// ---- 设置流量额度 ----
const editOpen = ref(false)
const editing = ref<UsageServerRow | null>(null)
const form = ref<QuotaFormValue>(quotaFormOf(null))
const saving = ref(false)
const problem = computed(() => quotaFormProblem(form.value))
function edit(r: UsageServerRow) {
  editing.value = r
  form.value = quotaFormOf(r)
  editOpen.value = true
}
async function save() {
  const r = editing.value
  if (!r || problem.value)
    return
  saving.value = true
  try {
    await serverExtrasApi.save(r.id, {
      trafficQuotaGb: form.value.quotaGb,
      trafficResetDay: form.value.resetDay,
      trafficMode: form.value.trafficMode,
      warnPercents: form.value.warnPercents,
    })
    feedback.message.success('已保存')
    editOpen.value = false
    emit('changed')
  }
  catch {}
  finally {
    saving.value = false
  }
}
</script>

<template>
  <a-table
    :columns="columns"
    :data-source="rows"
    :loading="loading"
    row-key="id"
    size="small"
    sticky
    :pagination="false"
    :scroll="{ x: 960 }"
    :locale="{ emptyText: '还没有出口服务器' }"
  >
    <template #bodyCell="{ column, record }">
      <template v-if="column.key === 'name'">
        <span class="font-500">{{ record.name }}</span>
        <div v-if="record.certNotAfter" class="text-caption text-sy-faint">
          证书到 {{ formatTime(record.certNotAfter).slice(0, 10) }}
        </div>
      </template>
      <template v-else-if="column.key === 'traffic'">
        <QuotaBar
          :used="record.periodUsed ?? record.periodTraffic"
          :quota="record.trafficQuotaGb * GB"
          :projected="record.projected"
          :thresholds="warnPercentsOf(record.warnPercents)"
          :mode="record.trafficMode ?? 'both'"
          :level="record.level"
          compact
        />
        <div class="text-caption text-sy-faint">
          <template v-if="record.projected">
            按目前速度本期约 <span :class="record.trafficQuotaGb && record.projected > record.trafficQuotaGb * GB ? 'text-sy-warn' : ''">{{ formatBytes(record.projected) }}</span> ·
          </template>
          <template v-if="periodLabel(record.periodStart, record.periodEnd)">
            本期 <span class="mono">{{ periodLabel(record.periodStart, record.periodEnd) }}</span>
          </template>
          <template v-else>
            每月 {{ record.trafficResetDay || 1 }} 日重置
          </template>
        </div>
        <div v-if="record.periodRx !== undefined && record.trafficMode && record.trafficMode !== 'both'" class="text-caption text-sy-faint">
          入站 <span class="mono">{{ formatBytes(record.periodRx ?? 0) }}</span> · 出站 <span class="mono">{{ formatBytes(record.periodTx ?? 0) }}</span>
        </div>
      </template>
      <template v-else-if="column.key === 'range'">
        <span class="mono">{{ formatBytes(record.rangeUsers) }}</span>
      </template>
      <template v-else-if="column.key === 'sync'">
        <template v-if="!record.statsEnabled">
          <span class="text-body-sm text-sy-faint">已关闭</span>
        </template>
        <template v-else-if="record.lastError">
          <span class="text-body-sm text-sy-bad">失败</span>
          <div class="text-caption text-sy-bad sy-break">
            {{ record.lastError }}
          </div>
        </template>
        <template v-else-if="record.lastOkAt">
          <span class="text-body-sm text-sy-ok" :title="formatTime(record.lastOkAt)">{{ relativeTime(record.lastOkAt, now) }}同步</span>
        </template>
        <span v-else class="text-body-sm text-sy-muted">还没同步过</span>
      </template>
      <template v-else-if="column.key === 'stats'">
        <a-tooltip title="在服务器上装一个很小的采集程序统计每个人的用量；改了以后要重新部署">
          <a-switch size="small" :checked="record.statsEnabled" :loading="toggling.has(record.id)" :aria-label="`${record.name} 用量统计`" @change="(v: unknown) => toggleStats(record, !!v)" />
        </a-tooltip>
      </template>
      <template v-else-if="column.key === 'actions'">
        <a-button type="link" size="small" class="px-0!" @click="edit(record)">
          设置流量额度
        </a-button>
      </template>
    </template>
  </a-table>
  <a-modal
    v-model:open="editOpen"
    :title="`设置流量额度 · ${editing?.name ?? ''}`"
    ok-text="保存"
    :confirm-loading="saving"
    :ok-button-props="{ disabled: !!problem }"
    destroy-on-hidden
    :width="560"
    @ok="save"
  >
    <div class="text-body-sm text-sy-muted mb-4">
      填上 VPS 套餐的每月流量，快用完时会提醒你。只对出站收费的云（如 Google Cloud）选「仅出站」。
    </div>
    <TrafficQuotaForm v-model="form" />
  </a-modal>
</template>
