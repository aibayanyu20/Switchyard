<script setup lang="ts">
import type { ParseResponse } from '@/api'
import type { Node, Settings } from '@/api/types'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useTemplateRef, watch } from 'vue'
import { ApiError, nodesApi, settingsApi } from '@/api'
import { http } from '@/api/http'
import FetchServerSelect from '@/components/relays/FetchServerSelect.vue'
import RelaySelect from '@/components/relays/RelaySelect.vue'
import AdvancedSection from '@/components/ui/AdvancedSection.vue'
import { useRelaysStore } from '@/stores/relays'
import { NODES_DIRECT_LABEL, VIA_HELP } from '@/utils/fetchVia'
import ImportPreview from './ImportPreview.vue'
import { defaultImportSource, detectImportInput, importErrorKind, importKindLabel } from './nodeUtils'

/**
 * 粘贴导入 (v0.8): one box for a subscription URL, share links or a whole config. The kind is
 * detected as you type, the preview appears by itself (paste = instant, typing = 400 ms), all
 * found nodes are pre-selected. The parent dialog renders the footer through the exposed
 * { count, busy, submit }. Also reusable on its own (emits done).
 */
const emit = defineEmits<{ done: [result: { count: number, ids: number[] }] }>()

const relaysStore = useRelaysStore()
void relaysStore.ensure()
const hasRelays = computed(() => relaysStore.relays.length > 0)

const text = ref('')
const source = ref('')
/** the last auto-filled 组名 (the user's own edit stops the auto-fill) */
let autoSource = ''
/** v0.7: 节点经由中转机, 0 = 不经过中转 */
const relayId = ref(0)
/** 下载订阅经由 (URL only): 0 = 直接下载, else a server whose saved SSH login downloads it */
const fetchServerId = ref(0)
const kind = computed(() => detectImportInput(text.value))
const kindLabel = computed(() => importKindLabel(text.value))

const preview = ref<ParseResponse | null>(null)
const parsing = ref(false)
const importing = ref(false)
const error = ref<{ kind: 'empty' | 'network' | 'none' | 'other', message: string } | null>(null)
const selected = ref<number[]>([])

const textarea = useTemplateRef<{ focus: () => void }>('textarea')
onMounted(() => void nextTick(() => textarea.value?.focus()))

// ---- auto preview ----
let timer: ReturnType<typeof setTimeout> | undefined
let seq = 0
let pasted = false
onBeforeUnmount(() => clearTimeout(timer))

watch(text, (t) => {
  clearTimeout(timer)
  preview.value = null
  error.value = null
  if (source.value === autoSource) {
    autoSource = t.trim() ? defaultImportSource(t) : ''
    source.value = autoSource
  }
  if (!t.trim())
    return
  if (pasted) {
    pasted = false
    void runPreview()
  }
  else {
    timer = setTimeout(() => void runPreview(), 400)
  }
})

function onPaste() {
  pasted = true
}

function body(): { url: string, fetchServerId?: number } | { text: string } {
  if (kind.value !== 'url')
    return { text: text.value }
  return fetchServerId.value ? { url: text.value.trim(), fetchServerId: fetchServerId.value } : { url: text.value.trim() }
}

// a different download path gives a different answer: preview again
watch(fetchServerId, () => {
  if (kind.value === 'url' && text.value.trim())
    void runPreview()
})

async function runPreview() {
  if (!text.value.trim())
    return
  const my = ++seq
  parsing.value = true
  error.value = null
  try {
    const res = await http.post<ParseResponse>('/nodes/parse', body(), { silent: true })
    if (my !== seq)
      return
    preview.value = { ...res, nodes: res.nodes ?? [], errors: res.errors ?? [] }
    selected.value = (res.nodes ?? []).map((_, i) => i)
    if (!res.nodes?.length)
      error.value = { kind: kind.value === 'url' ? 'empty' : 'none', message: '' }
  }
  catch (e) {
    if (my !== seq)
      return
    const err = e instanceof ApiError ? e : null
    error.value = {
      kind: importErrorKind(err ? { status: err.status, message: err.message } : { status: 0, message: String(e) }),
      message: err ? (err.problems.length ? err.problems.join('；') : err.message) : (e instanceof Error ? e.message : String(e)),
    }
  }
  finally {
    if (my === seq)
      parsing.value = false
  }
}

const errorText = computed(() => {
  const e = error.value
  if (!e)
    return ''
  switch (e.kind) {
    case 'empty':
      return '订阅返回了空内容。有些机场要求特定客户端，可在 高级 → 订阅 UA 改成 clash-verge 再试'
    case 'network':
      return fetchServerId.value
        ? '经服务器下载订阅失败（没有改用直接下载）'
        : hasRelays.value
          ? '下载订阅失败：面板访问不到这个地址。可在 高级 → 下载订阅经由 选一台服务器再试'
          : '下载订阅失败：面板访问不到这个地址。在「我的服务器」添加一台国外服务器后，可以经它下载'
    case 'none':
      return '没有识别到节点链接'
    default:
      return e.message || '导入失败'
  }
})

// ---- 订阅 UA (a global setting; saved before the next download) ----
const settings = ref<Settings | null>(null)
const ua = ref('')
const advanced = useTemplateRef<{ open: () => void }>('advanced')
async function loadSettings() {
  if (settings.value)
    return
  try {
    settings.value = (await settingsApi.get()).settings
    ua.value = settings.value.subscriptionUa
  }
  catch {}
}
void loadSettings()

async function saveUaIfChanged() {
  const s = settings.value
  if (!s || ua.value.trim() === s.subscriptionUa)
    return
  const res = await settingsApi.save({ ...s, subscriptionUa: ua.value.trim() })
  settings.value = res.settings
  ua.value = res.settings.subscriptionUa
}

const uaBusy = ref(false)
async function retryWithUa(next = 'clash-verge') {
  advanced.value?.open()
  ua.value = next
  uaBusy.value = true
  try {
    await saveUaIfChanged()
    await runPreview()
  }
  catch {}
  finally {
    uaBusy.value = false
  }
}

// ---- import ----
const nodes = computed<Node[]>(() => preview.value?.nodes ?? [])
const count = computed(() => selected.value.length)

async function submit() {
  if (!count.value || importing.value)
    return
  importing.value = true
  try {
    if (kind.value === 'url')
      await saveUaIfChanged()
    const src = source.value.trim() || defaultImportSource(text.value)
    const relay = relayId.value || null
    const picked = selected.value.map(i => nodes.value[i]).filter((n): n is Node => !!n)
    let ids: number[] = []
    if (picked.length === nodes.value.length) {
      const res = kind.value === 'url'
        ? await nodesApi.importUrl(text.value.trim(), src, relay, fetchServerId.value || null)
        : await nodesApi.import(text.value, src, relay)
      ids = (res.nodes ?? []).map(n => n.id)
    }
    else if (picked.every(n => n.shareLink)) {
      const res = await nodesApi.import(picked.map(n => n.shareLink).join('\n'), src, relay)
      ids = (res.nodes ?? []).map(n => n.id)
    }
    else {
      for (const n of picked) {
        const res = await nodesApi.create({ name: n.name, source: src, outbound: n.outbound, enabled: true, ...(relay ? { relayId: relay } : {}) })
        ids.push(res.node.id)
      }
    }
    emit('done', { count: ids.length, ids })
  }
  catch {}
  finally {
    importing.value = false
  }
}

defineExpose({ count, busy: importing, submit })
</script>

<template>
  <div class="sy-stack">
    <div>
      <a-textarea
        ref="textarea"
        v-model:value="text"
        :auto-size="{ minRows: 5, maxRows: 12 }"
        placeholder="粘贴订阅链接（https://…）、分享链接（ss:// vmess:// vless:// trojan:// hy2://…，一行一个），或整段配置"
        class="mono"
        spellcheck="false"
        aria-label="订阅链接、分享链接或配置"
        @paste="onPaste"
      />
      <div v-if="kindLabel" class="sy-row mt-2 text-caption">
        <span class="sy-chip sy-chip-accent">{{ kindLabel }}</span>
        <span v-if="parsing" class="text-sy-faint">{{ kind === 'url' ? '正在下载订阅…' : '正在识别…' }}</span>
      </div>
    </div>

    <a-alert v-if="error" :type="error.kind === 'none' ? 'warning' : 'error'" show-icon :title="errorText">
      <template v-if="error.kind === 'empty' || error.kind === 'other' || error.kind === 'network'" #description>
        <div class="sy-row flex-wrap">
          <span v-if="error.message && error.kind !== 'other'" class="text-caption text-sy-faint sy-break">{{ error.message }}</span>
          <a-button v-if="error.kind === 'empty'" size="small" :loading="uaBusy" @click="retryWithUa()">
            改 UA 再试
          </a-button>
          <a-button v-else size="small" :loading="parsing" @click="runPreview()">
            重试
          </a-button>
        </div>
      </template>
    </a-alert>

    <a-skeleton v-if="parsing && !preview" active :paragraph="{ rows: 3 }" />
    <ImportPreview
      v-if="preview && nodes.length"
      v-model:selected="selected"
      :nodes="nodes"
      :errors="preview.errors ?? []"
      :subscription="preview.subscription"
    />

    <a-form v-if="preview && nodes.length" layout="vertical" class="sy-paste-form">
      <a-form-item label="组名" class="mb-0!">
        <a-input v-model:value="source" :maxlength="64" placeholder="粘贴导入" />
      </a-form-item>
    </a-form>

    <AdvancedSection ref="advanced" storage-key="node-paste" :title="hasRelays ? '高级：下载方式、中转机、订阅 UA' : '高级：订阅 UA'">
      <a-form layout="vertical">
        <template v-if="hasRelays">
          <div class="text-caption text-sy-faint mb-3 sy-break">
            {{ VIA_HELP }}
          </div>
          <a-form-item v-if="kind === 'url'" label="下载订阅经由">
            <FetchServerSelect v-model:value="fetchServerId" class="w-full sm:w-[280px]" />
          </a-form-item>
          <a-form-item label="节点经由中转机">
            <RelaySelect v-model:value="relayId" :none-label="NODES_DIRECT_LABEL" class="w-full sm:w-[280px]" />
          </a-form-item>
        </template>
        <a-form-item label="订阅 UA" class="mb-0!">
          <a-auto-complete
            v-model:value="ua"
            :options="[{ value: 'clash.meta' }, { value: 'clash-verge' }, { value: 'sing-box' }]"
            placeholder="clash.meta"
            class="w-full sm:w-[280px]"
          />
          <div class="text-caption text-sy-faint mt-1">
            下载订阅时用的客户端名称，对所有订阅生效
          </div>
        </a-form-item>
      </a-form>
    </AdvancedSection>
  </div>
</template>

<style scoped>
.sy-paste-form {
  max-width: 360px;
}
</style>
