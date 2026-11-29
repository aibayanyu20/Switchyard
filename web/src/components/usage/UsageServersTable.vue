<script setup lang="ts">
import type { UsageServerRow } from '@/api/types'
import { ref } from 'vue'
import { serverExtrasApi } from '@/api'
import QuotaBar from '@/components/subscriptions/QuotaBar.vue'
import { relativeTime } from '@/utils/cards'
import { feedback } from '@/utils/feedback'
import { formatTime } from '@/utils/format'
import { formatBytes } from '@/utils/gateway'
import { GB } from '@/utils/subscriptions'

/** 服务器表: this period's traffic vs the VPS plan (with a month-end projection), 采集状态, 统计开关, 套餐编辑. */
defineProps<{ rows: UsageServerRow[], loading: boolean, now: number }>()
const emit = defineEmits<{ changed: [] }>()

const columns = [
  { title: '服务器', key: 'name', dataIndex: 'name', width: 160 },
  { title: '本期流量 / 套餐', key: 'traffic', width: 240 },
  { title: '所选范围（用户）', key: 'range', width: 140 },
  { title: '采集', key: 'sync', width: 200 },
  { title: '统计', key: 'stats', width: 80 },
  { title: '', key: 'actions', width: 90 },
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

// ---- 套餐 editor ----
const editOpen = ref(false)
const editing = ref<UsageServerRow | null>(null)
const quotaGb = ref<number | null>(null)
const resetDay = ref(1)
const saving = ref(false)
const dayOptions = Array.from({ length: 28 }, (_, i) => ({ label: `每月 ${i + 1} 日`, value: i + 1 }))
function edit(r: UsageServerRow) {
  editing.value = r
  quotaGb.value = r.trafficQuotaGb || null
  resetDay.value = r.trafficResetDay || 1
  editOpen.value = true
}
async function save() {
  const r = editing.value
  if (!r)
    return
  saving.value = true
  try {
    await serverExtrasApi.save(r.id, { trafficQuotaGb: Math.max(0, Math.round(quotaGb.value ?? 0)), trafficResetDay: resetDay.value })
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
    size="middle"
    :pagination="false"
    :scroll="{ x: 920 }"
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
        <QuotaBar :used="record.periodTraffic" :quota="record.trafficQuotaGb * GB" :projected="record.projected" compact />
        <div class="text-caption text-sy-faint">
          <template v-if="record.projected">
            按目前速度，本期约 <span :class="record.trafficQuotaGb && record.projected > record.trafficQuotaGb * GB ? 'text-sy-warn' : ''">{{ formatBytes(record.projected) }}</span>
          </template>
          <template v-else>
            每月 {{ record.trafficResetDay || 1 }} 日重置
          </template>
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
          设置套餐
        </a-button>
      </template>
    </template>
  </a-table>
  <a-modal v-model:open="editOpen" :title="`套餐 · ${editing?.name ?? ''}`" ok-text="保存" :confirm-loading="saving" destroy-on-hidden @ok="save">
    <div class="text-body-sm text-sy-muted mb-3">
      填上 VPS 套餐的每月流量，快用完时会提醒你。
    </div>
    <a-form layout="vertical" @submit.prevent>
      <a-form-item label="每月流量" extra="留空 = 不知道 / 不限">
        <a-input-number v-model:value="quotaGb" :min="0" :max="1000000" :precision="0" placeholder="不限" addon-after="GB" class="w-[200px]!" />
      </a-form-item>
      <a-form-item label="重置日" class="mb-0!">
        <a-select v-model:value="resetDay" :options="dayOptions" class="max-w-[200px]" />
      </a-form-item>
    </a-form>
  </a-modal>
</template>
