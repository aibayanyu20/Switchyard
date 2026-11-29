<script setup lang="ts">
import type { Node, NodeInput, OutboundObject } from '@/api/types'
import { computed, reactive, ref, watch } from 'vue'
import { nodesApi } from '@/api'
import MonacoEditor from '@/components/common/MonacoEditor.vue'
import { useAction } from '@/composables/useAsync'
import { useNodesStore } from '@/stores/nodes'
import { buildOutboundSchema } from '@/utils/jsonSchemas'

const props = defineProps<{ node: Node | null }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ saved: [node: Node] }>()

const OUTBOUND_SCHEMA = buildOutboundSchema()

const nodesStore = useNodesStore()
const model = reactive({ name: '', source: '', enabled: true })
const json = ref('')

const TEMPLATE = `{
  "type": "socks",
  "server": "127.0.0.1",
  "server_port": 1080
}`

watch(open, (v) => {
  if (!v)
    return
  const n = props.node
  model.name = n?.name ?? ''
  model.source = n?.source ?? ''
  model.enabled = n?.enabled ?? true
  json.value = n ? JSON.stringify(n.outbound, null, 2) : TEMPLATE
}, { immediate: true })

const parsed = computed<{ ok: true, value: OutboundObject } | { ok: false, error: string }>(() => {
  try {
    const v: unknown = JSON.parse(json.value)
    if (typeof v !== 'object' || v === null || Array.isArray(v))
      return { ok: false, error: '必须是一个 JSON 对象' }
    const o = v as OutboundObject
    if (typeof o.type !== 'string' || !o.type)
      return { ok: false, error: '缺少 "type" 字段' }
    if ('tag' in o)
      return { ok: false, error: '不要填写 "tag"，由系统分配' }
    return { ok: true, value: o }
  }
  catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : 'JSON 解析失败' }
  }
})

const sourceOptions = computed(() => nodesStore.sources.filter(Boolean).map(s => ({ value: s })))
const canSave = computed(() => parsed.value.ok && model.name.trim().length > 0)

function format() {
  if (parsed.value.ok)
    json.value = JSON.stringify(parsed.value.value, null, 2)
}

const { pending, exec } = useAction(async () => {
  if (!parsed.value.ok)
    return
  const input: NodeInput = { name: model.name.trim(), source: model.source.trim(), enabled: model.enabled, outbound: parsed.value.value }
  const res = props.node ? await nodesApi.update(props.node.id, input) : await nodesApi.create(input)
  nodesStore.upsert(res.node)
  emit('saved', res.node)
  open.value = false
})
</script>

<template>
  <a-modal
    v-model:open="open"
    :title="node ? '编辑节点' : '手动添加节点'"
    :width="680"
    :confirm-loading="pending"
    :ok-button-props="{ disabled: !canSave }"
    ok-text="保存"
    destroy-on-hidden
    @ok="exec()"
  >
    <a-form layout="vertical" class="mt-4">
      <div class="grid grid-cols-1 sm:grid-cols-[1fr_1fr_auto] gap-x-4">
        <a-form-item label="名称" required>
          <a-input v-model:value="model.name" :maxlength="128" />
        </a-form-item>
        <a-form-item label="来源">
          <a-auto-complete v-model:value="model.source" :options="sourceOptions" placeholder="留空 = 手动添加" />
        </a-form-item>
        <a-form-item label="启用">
          <a-switch v-model:checked="model.enabled" />
        </a-form-item>
      </div>
      <a-form-item
        label="sing-box outbound（JSON，不含 tag）"
        :validate-status="parsed.ok ? undefined : 'error'"
        :help="parsed.ok ? undefined : parsed.error"
      >
        <MonacoEditor
          v-model="json"
          language="json"
          :schema="OUTBOUND_SCHEMA"
          :auto-height="{ minLines: 10, maxLines: 24 }"
          :invalid="!parsed.ok"
          aria-label="节点 outbound JSON"
          @save="canSave && exec()"
        />
      </a-form-item>
      <div class="flex items-center gap-3 -mt-2">
        <a-button size="small" :disabled="!parsed.ok" @click="format">
          格式化
        </a-button>
        <a href="https://sing-box.sagernet.org/configuration/outbound/" target="_blank" rel="noopener" class="text-[12.5px]">outbound 字段说明</a>
        <span v-if="node?.shareLink" class="text-[12px] color-ant-text-tertiary truncate" :title="node.shareLink">来自分享链接</span>
      </div>
    </a-form>
  </a-modal>
</template>
