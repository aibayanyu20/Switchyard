<script setup lang="ts">
import type { TableProps } from 'antdv-next'
import type { LineError, Node } from '@/api/types'
import { computed, ref, watch } from 'vue'
import { nodesApi } from '@/api'
import { useAction } from '@/composables/useAsync'
import { useNodesStore } from '@/stores/nodes'
import { feedback } from '@/utils/feedback'
import { hostPort } from '@/utils/format'
import NodeTags from './NodeTags.vue'

const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ imported: [count: number] }>()

const nodesStore = useNodesStore()
const text = ref('')
const source = ref('')
const preview = ref<{ nodes: Node[], errors: LineError[] } | null>(null)

watch(text, () => { preview.value = null })
watch(open, (v) => {
  if (v) {
    text.value = ''
    source.value = ''
    preview.value = null
  }
})

const sourceOptions = computed(() => nodesStore.sources.filter(Boolean).map(s => ({ value: s })))

const { pending: parsing, exec: parse } = useAction(async () => {
  const res = await nodesApi.parse(text.value)
  preview.value = { nodes: res.nodes ?? [], errors: res.errors ?? [] }
})

const { pending: importing, exec: doImport } = useAction(async () => {
  const res = await nodesApi.import(text.value, source.value.trim())
  const n = res.nodes?.length ?? 0
  feedback.message.success(`已导入 ${n} 个节点`)
  if (res.errors?.length)
    feedback.message.warning(`${res.errors.length} 行无法解析，已跳过`)
  await nodesStore.load()
  emit('imported', n)
  open.value = false
})

type PreviewRow = Node & { rowKey: number }
const previewRows = computed<PreviewRow[]>(() => (preview.value?.nodes ?? []).map((n, i) => ({ ...n, rowKey: i })))

const columns: TableProps<PreviewRow>['columns'] = [
  { title: '名称', key: 'name', dataIndex: 'name', ellipsis: true },
  { title: '协议', key: 'protocol', width: 170 },
  { title: '服务器', key: 'server' },
]
</script>

<template>
  <a-drawer v-model:open="open" title="粘贴导入" :size="720" destroy-on-hidden>
    <div class="grid gap-3">
      <div class="text-[13px] color-ant-text-secondary">
        每行一个分享链接（vless:// vmess:// ss:// trojan:// hysteria2:// tuic:// socks:// http:// anytls://），也可以粘贴 base64 订阅内容。
      </div>
      <a-textarea v-model:value="text" :rows="8" placeholder="vless://…&#10;trojan://…" class="mono" spellcheck="false" />
      <div>
        <a-button :disabled="!text.trim()" :loading="parsing" @click="parse()">
          解析预览
        </a-button>
      </div>

      <template v-if="preview">
        <a-divider class="my-1!" />
        <div class="text-[13px]">
          解析出 <b>{{ preview.nodes.length }}</b> 个节点<template v-if="preview.errors.length">，<span class="color-ant-error">{{ preview.errors.length }} 行出错</span></template>
        </div>
        <a-table :columns="columns" :data-source="previewRows" row-key="rowKey" size="small" :pagination="{ pageSize: 20, hideOnSinglePage: true }">
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'protocol'">
              <NodeTags :node="record" />
            </template>
            <template v-else-if="column.key === 'server'">
              <span class="mono">{{ hostPort(record.server, record.port) }}</span>
            </template>
          </template>
        </a-table>
        <a-alert v-if="preview.errors.length" type="error" show-icon title="以下行无法解析">
          <template #description>
            <ul class="m-0 pl-4 grid gap-1">
              <li v-for="e in preview.errors" :key="e.line">
                第 {{ e.line }} 行：{{ e.error }}
                <div class="mono text-[11.5px] color-ant-text-tertiary break-all">
                  {{ e.input }}
                </div>
              </li>
            </ul>
          </template>
        </a-alert>
      </template>
    </div>
    <template #footer>
      <div class="flex flex-wrap items-center gap-2">
        <span class="text-[13px] color-ant-text-secondary">来源</span>
        <a-auto-complete v-model:value="source" :options="sourceOptions" placeholder="例如：机场 A、自建节点" class="w-[220px]" />
        <span class="flex-1" />
        <a-button @click="open = false">
          取消
        </a-button>
        <a-button type="primary" :disabled="!preview || !preview.nodes.length" :loading="importing" @click="doImport()">
          导入 {{ preview?.nodes.length ?? '' }} 个节点
        </a-button>
      </div>
    </template>
  </a-drawer>
</template>
