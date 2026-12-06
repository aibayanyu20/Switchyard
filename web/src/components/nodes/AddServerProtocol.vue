<script setup lang="ts">
import type { InboundInput } from '@/api/types'
import type { RealityCheckFn } from '@/components/servers/types'
import { CheckCircleFilled } from '@antdv-next/icons'
import { computed, ref, watch } from 'vue'
import { ApiError, serversApi } from '@/api'
import ProtocolPicker from '@/components/servers/ProtocolPicker.vue'
import { useServerCatalog } from '@/composables/useServerCatalog'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { addedPortText, addProtocolProblems, addProtocolSpecs, deployStartNote, missingProtocols, protocolServerOptions } from '@/utils/addNode'
import { serverErrorHelp } from '@/utils/servers'

/**
 * 添加节点 › 在我的服务器上加一个协议 (v0.31): pick a server, then one protocol it does not have
 * yet; 保存并部署 saves the inbound list (PUT /servers/{id}, the port is picked like 修改协议 does)
 * and starts the deploy. The dialog renders the footer through the exposed state.
 */
const props = defineProps<{ serverId?: number | null }>()
const emit = defineEmits<{ leave: [] }>()

const relaysStore = useRelaysStore()
const nodesStore = useNodesStore()
const cat = useServerCatalog()
void cat.load()

const serverId = ref<number | undefined>(props.serverId ?? undefined)
const server = computed(() => relaysStore.byId(serverId.value))
const serverOptions = computed(() => protocolServerOptions(relaysStore.relays))
// one server: nothing to choose
watch(serverOptions, (o) => {
  if (serverId.value === undefined && o.length === 1)
    serverId.value = o[0]!.value
}, { immediate: true })

const picked = ref<Record<string, InboundInput>>({})
// a single protocol: the newest pick replaces the previous one
watch(picked, (m) => {
  const keys = Object.keys(m)
  if (keys.length > 1)
    picked.value = { [keys[keys.length - 1]!]: m[keys[keys.length - 1]!]! }
})
watch(serverId, () => {
  picked.value = {}
  error.value = null
})
const entries = computed(() => (server.value ? missingProtocols(server.value, cat.entries.value) : []))
const added = computed(() => Object.values(picked.value)[0])
const addedEntry = computed(() => cat.byId(Object.keys(picked.value)[0]))
const specs = computed(() => (server.value && added.value ? addProtocolSpecs(server.value, added.value) : []))
const problems = computed(() => {
  if (!server.value)
    return ['请选择服务器']
  if (!added.value)
    return ['请选择一个协议']
  return addProtocolProblems(server.value, specs.value)
})
const portText = computed(() => (server.value ? addedPortText(server.value, specs.value[specs.value.length - 1]) : ''))

const checkReality: RealityCheckFn = async (host) => {
  if (!server.value)
    return { ok: false, ms: 0, detail: '' }
  try {
    const res = await serversApi.realityCheck(server.value.id, [host])
    const r = res.results.find(x => x.host === host) ?? res.results[0]
    if (!r)
      return { ok: false, ms: 0, detail: res.error ?? '' }
    return { ok: r.ok, ms: r.ms, detail: r.error }
  }
  catch (e) {
    if (e instanceof ApiError && e.code === 'credentials_required')
      return { ok: false, ms: 0, detail: '没有保存 SSH 凭据，无法检测；部署时会再检查一次' }
    return { ok: false, ms: 0, detail: e instanceof Error ? e.message : String(e) }
  }
}

// ---- save + deploy ----
const busy = ref(false)
const error = ref<{ code: string, error: string, items: string[] } | null>(null)
const done = ref<{ id: number, name: string, label: string, note: string } | null>(null)
const canSubmit = computed(() => !busy.value && !done.value && !problems.value.length && !server.value?.activeJobId)

async function submit() {
  const s = server.value
  if (!s || !canSubmit.value)
    return
  busy.value = true
  error.value = null
  const label = addedEntry.value?.short ?? addedEntry.value?.label ?? ''
  try {
    const res = await serversApi.update(s.id, { inbounds: specs.value.map(x => ({ ...x })) })
    relaysStore.upsert(res.server)
    void nodesStore.load()
    let note = ''
    try {
      await serversApi.deploy(s.id, { binarySource: 'auto' })
    }
    catch (e) {
      note = deployStartNote(e instanceof ApiError ? e.code || 'failed' : 'failed', e instanceof Error ? e.message : String(e))
    }
    void relaysStore.refresh(s.id)
    done.value = { id: s.id, name: s.name, label, note }
  }
  catch (e) {
    const err = e instanceof ApiError ? e : null
    const msg = e instanceof Error ? e.message : String(e)
    const refs = (Array.isArray(err?.body.refs) ? (err!.body.refs as unknown[]).map(String) : []).filter(r => !msg.includes(r))
    error.value = { code: err?.code ?? '', error: msg, items: [...refs, ...(err?.problems ?? [])] }
  }
  finally {
    busy.value = false
  }
}

defineExpose({ canSubmit, busy, done, submit, problems })
</script>

<template>
  <div v-if="done" class="grid gap-3">
    <div class="flex items-start gap-3">
      <CheckCircleFilled class="text-sy-ok sy-asp-icon mt-0.5" />
      <div class="min-w-0 grid gap-1">
        <div class="text-title">
          {{ done.note ? `已保存：「${done.name}」加了 ${done.label}，还没有部署` : `已保存，正在部署「${done.name}」` }}
        </div>
        <div class="text-body-sm text-sy-muted">
          部署完成后，「节点」页会多一个 {{ done.label }} 节点，也会出现在订阅里。部署进度、要在安全组放行的端口，都在服务器页面上。
        </div>
        <a-alert v-if="done.note" type="warning" show-icon :title="done.note" />
      </div>
    </div>
    <div>
      <RouterLink :to="{ name: 'server', params: { id: String(done.id) }, query: { section: 'deploy' } }" @click="emit('leave')">
        去服务器页面看部署进度 ›
      </RouterLink>
    </div>
  </div>
  <div v-else class="grid gap-4">
    <div class="grid gap-1.5">
      <div class="text-body font-500">
        加在哪台服务器上
      </div>
      <a-select
        v-model:value="serverId"
        class="w-full"
        placeholder="选择服务器"
        :options="serverOptions"
        aria-label="选择服务器"
      />
      <div v-if="server?.activeJobId" class="text-caption text-sy-warn">
        这台服务器正在部署，等它完成后再加。
      </div>
    </div>

    <template v-if="server">
      <div class="grid gap-1.5">
        <div class="text-body font-500">
          加一个什么协议
        </div>
        <div class="text-caption text-sy-muted">
          只列出这台服务器还没有的协议。每个协议生成一个节点，原来的节点不受影响。
        </div>
        <a-alert v-if="cat.error.value" type="error" show-icon :title="`协议列表加载失败：${cat.error.value}`" />
        <a-skeleton v-else-if="!cat.catalog.value" active :paragraph="{ rows: 3 }" />
        <div v-else-if="!entries.length" class="text-body-sm text-sy-muted">
          这台服务器已经有全部的协议了。
        </div>
        <div v-else class="sy-asp-list">
          <ProtocolPicker
            v-model="picked"
            :entries="entries"
            :unsupported="cat.catalog.value.unsupported"
            :check-reality="checkReality"
            :show-tip="false"
            hide-port
          />
        </div>
      </div>
      <div v-if="added" class="text-body-sm text-sy-muted">
        {{ portText }}。保存后会自动开始部署（大约一两分钟），部署完成后服务器页面会告诉你要在安全组放行哪些端口。
      </div>
    </template>

    <a-alert v-if="error" type="error" show-icon :title="error.error">
      <template v-if="error.items.length || serverErrorHelp(error.code)" #description>
        <div class="text-body-sm grid gap-1">
          <span v-if="serverErrorHelp(error.code)">{{ serverErrorHelp(error.code) }}</span>
          <ul v-if="error.items.length" class="m-0 pl-4">
            <li v-for="x in error.items" :key="x">
              {{ x }}
            </li>
          </ul>
        </div>
      </template>
    </a-alert>
    <div v-else-if="added && problems.length" class="text-body-sm text-sy-bad sy-break">
      {{ problems[0] }}
    </div>
  </div>
</template>

<style scoped>
.sy-asp-icon { font-size: 22px; }
.sy-asp-list {
  max-height: 46vh;
  overflow: auto;
  padding-right: 2px;
}
</style>
