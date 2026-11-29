<script setup lang="ts">
import type { UsageRange, UsageSubscriberDetail } from '@/api/types'
import { computed, ref, shallowRef, watch } from 'vue'
import { RouterLink } from 'vue-router'
import { usageApi } from '@/api'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { formatTime } from '@/utils/format'
import { clientName } from '@/utils/subscriptions'
import UsageChart from './UsageChart.vue'

/** 用户用量详情: traffic per server over the range + the subscription fetch log. */
const props = defineProps<{ id: number | null, name: string, range: UsageRange, from: string, to: string }>()
const open = defineModel<boolean>('open', { required: true })
const mobile = useMediaQuery('(max-width: 767px)')
const data = shallowRef<UsageSubscriberDetail | null>(null)
const loading = ref(false)

watch([open, () => props.id, () => props.range], async ([o, id]) => {
  if (!o || !id)
    return
  loading.value = true
  data.value = null
  try {
    data.value = await usageApi.subscriber(id, props.range)
  }
  catch {}
  finally {
    loading.value = false
  }
}, { immediate: true })

const log = computed(() => data.value?.fetchLog ?? [])
const columns = [
  { title: '时间', key: 'at', width: 170 },
  { title: 'IP', key: 'ip', dataIndex: 'ip', width: 140 },
  { title: '客户端', key: 'ua' },
  { title: '格式', key: 'target', dataIndex: 'target', width: 100 },
  { title: '结果', key: 'status', width: 80 },
]
</script>

<template>
  <a-drawer v-model:open="open" :title="`用量 · ${name}`" :size="mobile ? '100%' : 720" :placement="mobile ? 'bottom' : 'right'" destroy-on-hidden>
    <div class="sy-stack">
      <section class="grid gap-2">
        <div class="text-body-sm font-500">
          每台服务器的用量
        </div>
        <a-skeleton v-if="loading && !data" active />
        <UsageChart v-else :series="data?.series ?? []" :from="from" :to="to" :step="data?.step ?? 3600" :height="180" empty-text="这段时间没有用量" />
      </section>
      <section class="grid gap-2">
        <div class="flex items-center gap-2">
          <span class="text-body-sm font-500">订阅更新记录</span>
          <span class="text-caption text-sy-faint">谁、什么时候、从哪个 IP、用什么客户端更新过订阅</span>
        </div>
        <a-table :columns="columns" :data-source="log" row-key="id" size="small" :pagination="{ defaultPageSize: 20, hideOnSinglePage: true }" :scroll="{ x: 640 }" :locale="{ emptyText: '还没有更新过订阅' }">
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'at'">
              <span class="mono text-caption">{{ formatTime(record.at) }}</span>
            </template>
            <template v-else-if="column.key === 'ip'">
              <span class="mono text-caption">{{ record.ip }}</span>
            </template>
            <template v-else-if="column.key === 'ua'">
              <span class="text-caption" :title="record.ua">{{ clientName(record.ua) || '—' }}</span>
            </template>
            <template v-else-if="column.key === 'status'">
              <span class="text-caption" :class="record.status < 400 ? 'text-sy-ok' : 'text-sy-bad'">{{ record.status < 400 ? '成功' : record.status }}</span>
            </template>
          </template>
        </a-table>
      </section>
      <RouterLink v-if="id" :to="{ name: 'subscriptions', query: { user: String(id) } }" class="text-body-sm">
        打开订阅用户设置
      </RouterLink>
    </div>
  </a-drawer>
</template>
