<script setup lang="ts">
import type { TableProps } from 'antdv-next'
import type { ConfigVersion } from '@/api/types'
import { ReloadOutlined } from '@antdv-next/icons'
import { onMounted, ref } from 'vue'
import { configApi } from '@/api'
import ConfigStatusTag from '@/components/common/ConfigStatusTag.vue'
import CodeBlock from '@/components/ui/CodeBlock.vue'
import { useAsync } from '@/composables/useAsync'
import { mapApplyError } from '@/utils/applyErrors'
import { formatTime } from '@/utils/format'

const list = useAsync(async () => (await configApi.versions()).versions ?? [])
onMounted(() => void list.run())
defineExpose({ reload: list.run })

const viewOpen = ref(false)
const viewing = ref<ConfigVersion | null>(null)
const viewLoading = ref(false)

async function view(v: ConfigVersion) {
  viewing.value = v
  viewOpen.value = true
  viewLoading.value = true
  try {
    const { version } = await configApi.version(v.id)
    let cfg = version.config ?? ''
    try {
      cfg = JSON.stringify(JSON.parse(cfg), null, 2)
    }
    catch {}
    viewing.value = { ...version, config: cfg }
  }
  catch {}
  finally {
    viewLoading.value = false
  }
}

/** plain-language reason for a failed version ("" when it worked) */
function failReason(v: Pick<ConfigVersion, 'status' | 'error' | 'held'>): string {
  if (v.status === 'applied' || v.status === 'skipped' || v.held || !v.error)
    return ''
  return mapApplyError(v.error).title
}

const onRow: TableProps<ConfigVersion>['onRow'] = r => ({ onClick: () => void view(r), style: { cursor: 'pointer' } })

const columns: TableProps<ConfigVersion>['columns'] = [
  { title: '版本', key: 'id', width: 80 },
  { title: '时间', key: 'createdAt', width: 180 },
  { title: '原因', key: 'reason', dataIndex: 'reason', ellipsis: true },
  { title: '状态', key: 'status', width: 260 },
  { title: '', key: 'actions', width: 80, align: 'right' },
]
</script>

<template>
  <div class="grid gap-3">
    <div class="flex items-center">
      <span class="text-body-sm color-ant-text-secondary">最近 50 次生成的配置，点一行查看完整内容。</span>
      <span class="flex-1" />
      <a-button size="small" :loading="list.loading.value" @click="list.run()">
        <template #icon>
          <ReloadOutlined />
        </template>
        刷新
      </a-button>
    </div>
    <a-table
      :columns="columns"
      :data-source="list.data.value ?? []"
      :loading="list.loading.value"
      row-key="id"
      size="middle"
      :pagination="false"
      :scroll="{ x: 640 }"
      :on-row="onRow"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'id'">
          <span class="mono">#{{ record.id }}</span>
        </template>
        <template v-else-if="column.key === 'createdAt'">
          <span class="mono">{{ formatTime(record.createdAt) }}</span>
        </template>
        <template v-else-if="column.key === 'status'">
          <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
            <ConfigStatusTag :status="record.status" :held="record.held" />
            <span v-if="failReason(record)" class="text-caption color-ant-error">{{ failReason(record) }}</span>
          </div>
        </template>
        <template v-else-if="column.key === 'actions'">
          <a @click.stop.prevent="view(record)">查看</a>
        </template>
      </template>
    </a-table>

    <a-modal v-model:open="viewOpen" :title="viewing ? `配置版本 #${viewing.id}` : ''" :width="900" :footer="null" destroy-on-hidden>
      <template v-if="viewing">
        <div class="flex flex-wrap items-center gap-2 mb-3">
          <ConfigStatusTag :status="viewing.status" :held="viewing.held" />
          <span class="mono text-body-sm color-ant-text-tertiary">{{ formatTime(viewing.createdAt) }}</span>
          <span class="text-body-sm">{{ viewing.reason }}</span>
        </div>
        <a-alert v-if="viewing.error" :type="viewing.held ? 'warning' : 'error'" class="mb-3" :title="failReason(viewing) || undefined">
          <template #description>
            <pre class="m-0 mono whitespace-pre-wrap break-all">{{ viewing.error }}</pre>
          </template>
        </a-alert>
        <a-skeleton v-if="viewLoading" active />
        <CodeBlock v-else-if="viewing.config" :code="viewing.config" />
      </template>
    </a-modal>
  </div>
</template>
