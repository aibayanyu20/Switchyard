<script setup lang="ts">
import type { Node, NodeInput, OutboundObject } from '@/api/types'
import type { ManualProtocol, OutboundForm } from '@/utils/outboundForm'
import { computed, reactive, ref, watch } from 'vue'
import { nodesApi } from '@/api'
import MonacoEditor from '@/components/common/MonacoEditor.vue'
import RelaySelect from '@/components/relays/RelaySelect.vue'
import AdvancedSection from '@/components/ui/AdvancedSection.vue'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { confirm, feedback } from '@/utils/feedback'
import { buildOutboundSchema } from '@/utils/jsonSchemas'
import {
  defaultNodeName,
  emptyOutboundForm,
  FORM_PROTOCOLS,
  formSupport,
  formToOutbound,
  outboundFormProblem,
  outboundToForm,
  parseOutboundJson,
  SS_METHODS,
} from '@/utils/outboundForm'

/**
 * 手动填写 (v0.8): per-protocol fields instead of JSON. 「用 JSON 编辑」 switches to the raw
 * outbound (both directions; keys the form does not know are kept). The parent dialog renders
 * the footer through the exposed { canSave, saving, save(test) }; save resolves true when the
 * dialog may close.
 */
const props = defineProps<{ node?: Node | null }>()
const emit = defineEmits<{ saved: [node: Node] }>()

const OUTBOUND_SCHEMA = buildOutboundSchema()
const nodesStore = useNodesStore()
const relaysStore = useRelaysStore()
void relaysStore.ensure()
const narrow = useMediaQuery('(max-width: 639px)')

const protocol = ref<ManualProtocol>('socks')
const form = reactive<OutboundForm>(emptyOutboundForm())
/** the outbound the form edits on top of (keeps unknown keys) */
const base = ref<OutboundObject | null>(null)
const meta = reactive({ name: '', source: '', enabled: true })
const relayId = ref(0)
const initialRelayId = ref(0)
const mode = ref<'form' | 'json'>('form')
const json = ref('')
const jsonError = ref('')
/** id of a node created by this form (a later 保存 updates it instead of creating another) */
const createdId = ref<number | null>(null)
const touched = ref(false)

function loadFrom(n: Node | null | undefined) {
  createdId.value = null
  touched.value = false
  meta.name = n?.name ?? ''
  meta.source = n?.source ?? ''
  meta.enabled = n?.enabled ?? true
  initialRelayId.value = n?.relayId ?? 0
  relayId.value = initialRelayId.value
  base.value = n ? n.outbound : null
  if (n && formSupport(n.outbound) === 'none') {
    protocol.value = 'json'
    mode.value = 'json'
    json.value = JSON.stringify(n.outbound, null, 2)
    return
  }
  mode.value = 'form'
  const f = n ? outboundToForm(n.outbound) : emptyOutboundForm('socks')
  Object.assign(form, f)
  protocol.value = f.type
}
watch(() => props.node, loadFrom, { immediate: true })

const partial = computed(() => mode.value === 'form' && formSupport(base.value) === 'partial')

watch(protocol, (p) => {
  if (p === 'json') {
    toJson()
    return
  }
  // set together with the form by loadFrom / toForm: nothing to reset
  if (mode.value === 'form' && form.type === p)
    return
  if (mode.value === 'json') {
    // picked a protocol while in JSON: start that protocol's form, keep server / port
    const parsed = parseOutboundJson(json.value)
    const keep = parsed.ok ? outboundToForm(parsed.value) : form
    Object.assign(form, { ...emptyOutboundForm(p), server: keep.server, port: keep.port })
    base.value = parsed.ok && parsed.value.type === p ? parsed.value : null
    mode.value = 'form'
    return
  }
  const { server, port } = form
  const fresh = emptyOutboundForm(p)
  Object.assign(form, { ...fresh, server, port, password: p === 'socks' || p === 'http' ? form.password : '' })
  form.type = p
})

function currentOutbound(): OutboundObject {
  return formToOutbound({ ...form }, base.value)
}

function toJson() {
  if (mode.value === 'form')
    json.value = JSON.stringify(currentOutbound(), null, 2)
  mode.value = 'json'
  jsonError.value = ''
}

function toForm() {
  const parsed = parseOutboundJson(json.value)
  if (!parsed.ok) {
    jsonError.value = parsed.error
    return
  }
  if (formSupport(parsed.value) === 'none') {
    jsonError.value = `表单不支持这种节点（${parsed.value.type}），请继续用 JSON 编辑`
    return
  }
  base.value = parsed.value
  const f = outboundToForm(parsed.value)
  Object.assign(form, f)
  mode.value = 'form'
  protocol.value = f.type
}

const jsonParsed = computed(() => parseOutboundJson(json.value))
const problem = computed(() => {
  if (mode.value === 'json')
    return jsonParsed.value.ok ? '' : jsonParsed.value.error
  return outboundFormProblem(form)
})
const showProblem = computed(() => touched.value && !!problem.value)
const namePlaceholder = computed(() => mode.value === 'form' ? defaultNodeName(form) : '比如：香港 01')
const sourceOptions = computed(() => nodesStore.sources.filter(Boolean).map(s => ({ value: s })))

const saving = ref(false)
const canSave = computed(() => !problem.value && !saving.value)
const editingId = computed(() => props.node?.id ?? createdId.value)

/** Save (and optionally test). Resolves true when the dialog can close. */
async function save(test: boolean): Promise<boolean> {
  touched.value = true
  if (problem.value || saving.value)
    return false
  const outbound = mode.value === 'json' && jsonParsed.value.ok ? jsonParsed.value.value : currentOutbound()
  const input: NodeInput = {
    name: meta.name.trim() || (mode.value === 'form' ? defaultNodeName(form) : String(outbound.type)),
    source: meta.source.trim(),
    enabled: meta.enabled,
    outbound,
  }
  if (relayId.value !== initialRelayId.value)
    input.relayId = relayId.value || null
  saving.value = true
  try {
    const wasNew = !props.node && createdId.value === null
    const id = editingId.value
    const res = id ? await nodesApi.update(id, input) : await nodesApi.create(input)
    const saved = res.node
    nodesStore.upsert(saved)
    if (!props.node)
      createdId.value = saved.id
    if (relayId.value !== initialRelayId.value) {
      for (const r of [relayId.value, initialRelayId.value]) {
        if (r)
          void relaysStore.refresh(r)
      }
      initialRelayId.value = relayId.value
    }
    if (test) {
      let bad = false
      try {
        bad = (await nodesStore.testLatency([saved.id])).bad > 0
      }
      catch {}
      if (bad) {
        const keep = await confirm({
          title: '测不通，仍然保留这个节点？',
          content: '可能是地址、端口或密码填错了，也可能是这台服务器暂时连不上它。',
          okText: '保留',
          cancelText: wasNew ? '删除并返回编辑' : '返回编辑',
        })
        if (!keep) {
          if (wasNew) {
            try {
              await nodesApi.remove(saved.id)
              nodesStore.remove(saved.id)
              createdId.value = null
            }
            catch {}
          }
          return false
        }
      }
      else {
        const ms = nodesStore.nodes.find(n => n.id === saved.id)?.latencyMs
        feedback.message.success(typeof ms === 'number' && ms >= 0 ? `节点可用：${ms} ms` : '已保存')
      }
    }
    else {
      feedback.message.success(props.node ? '节点已保存' : '节点已添加')
    }
    emit('saved', nodesStore.nodes.find(n => n.id === saved.id) ?? saved)
    return true
  }
  catch {
    return false
  }
  finally {
    saving.value = false
  }
}

const protocolOptions = FORM_PROTOCOLS
const methodOptions = SS_METHODS.map(m => ({ label: m, value: m }))
const transportOptions = [
  { label: 'TCP（默认）', value: 'tcp' },
  { label: 'WebSocket', value: 'ws' },
  { label: 'gRPC', value: 'grpc' },
]
const hasAuth = computed(() => form.type === 'socks' || form.type === 'http')
const needsPassword = computed(() => form.type === 'shadowsocks' || form.type === 'trojan' || form.type === 'hysteria2')
const hasUuid = computed(() => form.type === 'vmess' || form.type === 'vless')
const showTlsFields = computed(() => form.type === 'trojan' || form.type === 'hysteria2' || (hasUuid.value && form.tls))

defineExpose({ canSave, saving, save })
</script>

<template>
  <a-form layout="vertical" autocomplete="off" class="sy-manual" @submit.prevent>
    <a-form-item label="协议">
      <a-select v-if="narrow" v-model:value="protocol" :options="protocolOptions" aria-label="协议" />
      <a-radio-group v-else v-model:value="protocol" option-type="button" size="small" class="sy-proto" aria-label="协议">
        <a-radio-button v-for="p in protocolOptions" :key="p.value" :value="p.value" :title="p.label">
          {{ p.value === 'json' ? 'JSON' : p.label }}
        </a-radio-button>
      </a-radio-group>
    </a-form-item>

    <a-form-item label="名称">
      <a-input v-model:value="meta.name" :maxlength="128" :placeholder="namePlaceholder" />
    </a-form-item>

    <template v-if="mode === 'form'">
      <a-alert v-if="partial" type="info" show-icon class="mb-4" title="这个节点有表单不支持的设置，已保留；修改请用 JSON" />
      <div class="grid grid-cols-1 sm:grid-cols-[1fr_140px] gap-x-4">
        <a-form-item label="服务器地址" required>
          <a-input v-model:value="form.server" class="mono" placeholder="IP 或域名，比如 203.0.113.7" />
        </a-form-item>
        <a-form-item label="端口" required>
          <a-input-number v-model:value="form.port" :min="1" :max="65535" :precision="0" class="w-full!" placeholder="443" />
        </a-form-item>
      </div>

      <div v-if="hasAuth" class="grid grid-cols-1 sm:grid-cols-2 gap-x-4">
        <a-form-item label="用户名">
          <a-input v-model:value="form.username" placeholder="没有就留空" />
        </a-form-item>
        <a-form-item label="密码">
          <a-input-password v-model:value="form.password" autocomplete="new-password" placeholder="没有就留空" />
        </a-form-item>
      </div>

      <a-form-item v-if="form.type === 'shadowsocks'" label="加密方式" required>
        <a-select v-model:value="form.method" :options="methodOptions" show-search />
      </a-form-item>
      <a-form-item v-if="needsPassword" label="密码" required>
        <a-input-password v-model:value="form.password" autocomplete="new-password" />
      </a-form-item>

      <template v-if="hasUuid">
        <a-form-item label="UUID" required>
          <a-input v-model:value="form.uuid" class="mono" placeholder="xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx" />
        </a-form-item>
        <div class="grid grid-cols-1 sm:grid-cols-[200px_1fr] gap-x-4">
          <a-form-item label="传输">
            <a-select v-model:value="form.transport" :options="transportOptions" />
          </a-form-item>
          <a-form-item v-if="form.transport !== 'tcp'" :label="form.transport === 'ws' ? '路径' : '服务名（service name）'">
            <a-input v-model:value="form.path" class="mono" :placeholder="form.transport === 'ws' ? '/ws' : 'grpc'" />
          </a-form-item>
        </div>
        <a-form-item v-if="form.transport === 'ws'" label="Host">
          <a-input v-model:value="form.host" class="mono" placeholder="没有就留空" />
        </a-form-item>
        <a-form-item label="TLS">
          <a-switch v-model:checked="form.tls" aria-label="TLS" />
        </a-form-item>
        <template v-if="form.type === 'vless' && form.tls">
          <a-form-item label="Reality">
            <a-switch v-model:checked="form.reality" aria-label="Reality" />
          </a-form-item>
          <div v-if="form.reality" class="grid grid-cols-1 sm:grid-cols-[1fr_160px] gap-x-4">
            <a-form-item label="公钥（public key）" required>
              <a-input v-model:value="form.publicKey" class="mono" />
            </a-form-item>
            <a-form-item label="short id">
              <a-input v-model:value="form.shortId" class="mono" placeholder="可留空" />
            </a-form-item>
          </div>
        </template>
      </template>

      <a-form-item v-if="showTlsFields" label="SNI（服务器名称）">
        <a-input v-model:value="form.sni" class="mono" placeholder="留空 = 用服务器地址" />
      </a-form-item>
    </template>

    <template v-else>
      <a-form-item
        label="sing-box outbound（JSON，不含 tag）"
        :validate-status="jsonParsed.ok && !jsonError ? undefined : 'error'"
        :help="jsonError || (jsonParsed.ok ? undefined : jsonParsed.error)"
      >
        <MonacoEditor
          v-model="json"
          defer-mount
          language="json"
          :schema="OUTBOUND_SCHEMA"
          :auto-height="{ minLines: 10, maxLines: 22 }"
          :invalid="!jsonParsed.ok"
          aria-label="节点 outbound JSON"
          @update:model-value="jsonError = ''"
        />
      </a-form-item>
    </template>

    <div class="sy-row flex-wrap justify-end mb-4 text-body-sm">
      <a v-if="mode === 'form'" href="#" @click.prevent="toJson()">用 JSON 编辑</a>
      <a v-else-if="protocol !== 'json' || formSupport(jsonParsed.ok ? jsonParsed.value : null) !== 'none'" href="#" @click.prevent="toForm()">返回表单</a>
      <a href="https://sing-box.sagernet.org/configuration/outbound/" target="_blank" rel="noopener" class="text-sy-faint">字段说明</a>
    </div>

    <AdvancedSection storage-key="node-manual" title="高级">
      <template v-if="mode === 'form'">
        <a-form-item v-if="form.type === 'vmess'" label="alterId">
          <a-input-number v-model:value="form.alterId" :min="0" :max="65535" :precision="0" class="w-[160px]!" />
        </a-form-item>
        <a-form-item v-if="form.type === 'vless'" label="flow">
          <a-auto-complete v-model:value="form.flow" :options="[{ value: 'xtls-rprx-vision' }]" placeholder="一般留空" class="w-full sm:w-[280px]" />
        </a-form-item>
        <a-form-item v-if="showTlsFields" label="跳过证书验证" extra="不安全，仅在你确定时开启">
          <a-switch v-model:checked="form.insecure" aria-label="跳过证书验证" />
        </a-form-item>
        <div v-if="form.type === 'hysteria2'" class="grid grid-cols-2 gap-x-4">
          <a-form-item label="上行带宽（Mbps）">
            <a-input-number v-model:value="form.upMbps" :min="0" :precision="0" placeholder="不限" class="w-full!" />
          </a-form-item>
          <a-form-item label="下行带宽（Mbps）">
            <a-input-number v-model:value="form.downMbps" :min="0" :precision="0" placeholder="不限" class="w-full!" />
          </a-form-item>
        </div>
      </template>
      <div class="grid grid-cols-1 sm:grid-cols-2 gap-x-4">
        <a-form-item label="分组">
          <a-auto-complete v-model:value="meta.source" :options="sourceOptions" placeholder="留空 = 手动添加" />
        </a-form-item>
        <a-form-item label="经由中转机">
          <RelaySelect v-model:value="relayId" class="w-full" />
        </a-form-item>
      </div>
      <a-form-item v-if="node" label="启用" class="mb-0!">
        <a-switch v-model:checked="meta.enabled" aria-label="启用" />
      </a-form-item>
    </AdvancedSection>

    <a-alert v-if="showProblem" type="warning" show-icon :title="problem" class="mt-4" />
  </a-form>
</template>

<style scoped>
.sy-proto {
  display: flex;
  flex-wrap: wrap;
  row-gap: 8px;
}
</style>
