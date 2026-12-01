<script setup lang="ts">
import type { NodesLive, NodeTrafficResponse, NodeTrafficRow, NodeTrafficSeriesResponse, UsageRange } from '@/api/types'
import { computed, ref, shallowRef, watch } from 'vue'
import { trafficApi } from '@/api'
import UsageChart from '@/components/usage/UsageChart.vue'
import { useLiveTopic } from '@/composables/useLive'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { formatBytes, formatRate } from '@/utils/format'

/**
 * v0.16 流量与用量 › 节点: bytes that left through each node (relay rows also show what was
 * dialled THROUGH them as 中转), for the chosen range, plus the live speed; a row opens its
 * series. Counted on this machine from sing-box's own connection table, so it needs no agent.
 */
const props = defineProps<{ range: UsageRange }>()
const mobile = useMediaQuery('(max-width: 767px)')
const { data: live } = useLiveTopic<NodesLive>('nodes')

const res = shallowRef<NodeTrafficResponse | null>(null)
const loading = ref(false)
const failed = ref(false)

async function load() {
  loading.value = true
  try {
    res.value = await trafficApi.nodes(props.range)
    failed.value = false
  }
  catch {
    failed.value = true
  }
  finally {
    loading.value = false
  }
}
watch(() => props.range, load, { immediate: true })
defineExpose({ reload: load })

const KIND_LABEL: Record<string, string> = { node: '节点', relay: '中转机', direct: '直连', unattributed: '未归属' }
const rows = computed(() => res.value?.rows ?? [])
const liveOf = (ref: string) => (ref === 'unattributed' ? live.value?.unattributed : live.value?.nodes?.[ref])
const total = computed(() => rows.value.reduce((n, r) => n + r.up + r.down, 0))

const columns = computed(() => [
  { title: '出口', key: 'name' },
  { title: '实时', key: 'live', width: 170, align: 'right' as const },
  { title: '下载', key: 'down', width: 110, align: 'right' as const, sorter: (a: NodeTrafficRow, b: NodeTrafficRow) => a.down - b.down },
  { title: '上传', key: 'up', width: 110, align: 'right' as const, sorter: (a: NodeTrafficRow, b: NodeTrafficRow) => a.up - b.up },
  { title: '经它中转', key: 'hop', width: 120, align: 'right' as const },
  { title: '今日', key: 'today', width: 110, align: 'right' as const, sorter: (a: NodeTrafficRow, b: NodeTrafficRow) => (a.today.up + a.today.down) - (b.today.up + b.today.down) },
])

// ---- series drawer ----
const open = ref(false)
const picked = ref<NodeTrafficRow | null>(null)
const series = shallowRef<NodeTrafficSeriesResponse | null>(null)
const seriesLoading = ref(false)
async function openRow(r: NodeTrafficRow) {
  picked.value = r
  open.value = true
  series.value = null
  seriesLoading.value = true
  try {
    series.value = await trafficApi.nodeSeries(r.ref, props.range)
  }
  catch {}
  finally {
    seriesLoading.value = false
  }
}
const chartSeries = computed(() => {
  const pts = series.value?.points ?? []
  const out = [{ key: 'exit', name: '经它出去', points: pts.map(p => ({ at: p.at, up: p.up, down: p.down })) }]
  if (picked.value?.kind === 'relay')
    out.push({ key: 'hop', name: '经它中转', points: pts.map(p => ({ at: p.at, up: p.hopUp, down: p.hopDown })) })
  return out
})
function rowProps(r: NodeTrafficRow) {
  return {
    onClick: () => void openRow(r),
    style: { cursor: 'pointer' },
  }
}
</script>

<template>
  <div class="grid gap-3">
    <div class="text-caption text-sy-muted">
      在这台机器上按连接统计每个出口的流量，不需要服务器装采集程序。「短连接 / 未归属」是两次采样之间就结束的连接，没法算到具体节点上。
    </div>
    <a-alert v-if="failed && !res" type="warning" show-icon title="节点流量读取失败" description="可能是服务端版本较旧，或者暂时连不上。">
      <template #action>
        <a-button size="small" :loading="loading" @click="load">
          重试
        </a-button>
      </template>
    </a-alert>
    <a-table
      v-else
      :columns="columns"
      :data-source="rows"
      :loading="loading"
      row-key="ref"
      size="small"
      sticky
      :pagination="false"
      :scroll="{ x: 760 }"
      :custom-row="rowProps"
      :locale="{ emptyText: '这段时间还没有经过节点的流量' }"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'name'">
          <div class="sy-row min-w-0">
            <span class="font-500 truncate" :class="{ 'text-sy-faint': record.deleted }">{{ record.name }}</span>
            <span v-if="record.kind !== 'node'" class="sy-ntp-kind">{{ KIND_LABEL[record.kind] ?? record.kind }}</span>
            <span v-if="record.deleted" class="sy-ntp-kind">已删除</span>
          </div>
          <div v-if="total && !mobile" class="sy-ntp-share" :style="{ width: `${Math.max(1, ((record.up + record.down) / total) * 100)}%` }" aria-hidden="true" />
        </template>
        <template v-else-if="column.key === 'live'">
          <span v-if="liveOf(record.ref) && (liveOf(record.ref)!.downRate || liveOf(record.ref)!.upRate)" class="mono sy-ntp-live">
            <span class="sy-ntp-down"><span aria-hidden="true">↓</span><span class="sr-only">下载</span>{{ formatRate(liveOf(record.ref)!.downRate) }}</span>
            <span class="sy-ntp-up"> <span aria-hidden="true">↑</span><span class="sr-only">上传</span>{{ formatRate(liveOf(record.ref)!.upRate) }}</span>
          </span>
          <span v-else class="text-sy-faint">—</span>
        </template>
        <template v-else-if="column.key === 'down'">
          <span class="mono">{{ formatBytes(record.down) }}</span>
        </template>
        <template v-else-if="column.key === 'up'">
          <span class="mono">{{ formatBytes(record.up) }}</span>
        </template>
        <template v-else-if="column.key === 'hop'">
          <span v-if="record.hopUp || record.hopDown" class="mono">{{ formatBytes(record.hopUp + record.hopDown) }}</span>
          <span v-else class="text-sy-faint">—</span>
        </template>
        <template v-else-if="column.key === 'today'">
          <span class="mono">{{ formatBytes(record.today.up + record.today.down) }}</span>
        </template>
      </template>
    </a-table>
  </div>

  <a-drawer
    v-model:open="open"
    :title="picked?.name ?? ''"
    :size="mobile ? '100%' : 640"
    :placement="mobile ? 'bottom' : 'right'"
    destroy-on-hidden
  >
    <div v-if="picked" class="grid gap-4">
      <div class="sy-ntp-kpis">
        <div>
          <div class="text-caption text-sy-muted">
            下载
          </div>
          <div class="text-title mono">
            {{ formatBytes(picked.down) }}
          </div>
        </div>
        <div>
          <div class="text-caption text-sy-muted">
            上传
          </div>
          <div class="text-title mono">
            {{ formatBytes(picked.up) }}
          </div>
        </div>
        <div>
          <div class="text-caption text-sy-muted">
            今日
          </div>
          <div class="text-title mono">
            {{ formatBytes(picked.today.up + picked.today.down) }}
          </div>
        </div>
        <div v-if="picked.kind === 'relay'">
          <div class="text-caption text-sy-muted">
            经它中转
          </div>
          <div class="text-title mono">
            {{ formatBytes(picked.hopUp + picked.hopDown) }}
          </div>
        </div>
      </div>
      <a-skeleton v-if="seriesLoading" active />
      <UsageChart
        v-else
        :series="chartSeries"
        :from="res?.from ?? ''"
        :to="res?.to ?? ''"
        :step="series?.step ?? 3600"
        :height="200"
        empty-text="这段时间没有流量"
      />
    </div>
  </a-drawer>
</template>

<style scoped>
.sy-ntp-kind {
  flex: none;
  padding: 0 6px;
  border-radius: 4px;
  background: var(--sy-sunken);
  color: var(--sy-muted);
  font-size: 11px;
  line-height: 18px;
}
.sy-ntp-share {
  height: 3px;
  margin-top: 4px;
  border-radius: 2px;
  background: var(--sy-accent-soft);
}
.sy-ntp-live { font-size: 12px; white-space: nowrap; }
.sy-ntp-down { color: var(--sy-down, var(--sy-accent)); }
.sy-ntp-up { color: var(--sy-up, var(--sy-signal)); }
.sy-ntp-kpis {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(110px, 1fr));
  gap: 12px;
}
</style>
