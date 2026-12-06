<script setup lang="ts">
import type { Node, Relay, RelayJob, SuggestItem, SuggestResult } from '@/api/types'
import { CheckCircleFilled, ExperimentOutlined } from '@antdv-next/icons'
import { computed, ref, watch } from 'vue'
import { ApiError, nodesApi, relaysApi } from '@/api'
import RelayBadge from '@/components/nodes/RelayBadge.vue'
import { useRelayJob } from '@/composables/useRelayJob'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { notifyBatch } from '@/utils/batch'
import { jobProgress, mergeSuggestSelection, recommendColor, recommendLabel, relayGainText, relaySelectionChanges, suggestCellText } from '@/utils/relay'
import RelayErrorAlert from './RelayErrorAlert.vue'

/**
 * 选择节点: which nodes go through this relay. Grouped by source (全选此来源 = 订阅级),
 * with 自动检测 (suggest job: direct vs via relay). 完成 = setRelay for new picks +
 * clearRelay for deselected nodes that were on this relay.
 */
/** skipText: label of the leave button (the server page uses 取消) */
const props = withDefaults(defineProps<{ relay: Relay, skipText?: string }>(), { skipText: '跳过' })
const emit = defineEmits<{ done: [count: number], skip: [] }>()

const nodesStore = useNodesStore()
const relaysStore = useRelaysStore()
void nodesStore.ensure()

const selected = ref<number[]>([])
const finished = ref<number | null>(null)
const saving = ref(false)
const keyword = ref('')

// nodes of 我的服务器 take their relay from their server (「经过哪台中转」): never picked here
const pickable = computed(() => nodesStore.nodes.filter(n => !n.serverId))
const pickableIds = computed(() => new Set(pickable.value.map(n => n.id)))
const managedHere = computed(() => nodesStore.nodes.filter(n => !!n.serverId && n.relayId === props.relay.id))

function resetSelection() {
  selected.value = pickable.value.filter(n => n.relayId === props.relay.id).map(n => n.id)
}
// separate sources: compared one by one (a refreshed relay object must not reset the step)
watch([() => props.relay.id, () => nodesStore.loaded], () => {
  resetSelection()
  finished.value = null
}, { immediate: true })

// ---- suggest ----
const jobId = ref<string | null>(null)
const { job, running, expired, cancel, seed } = useRelayJob(jobId)
const startError = ref<{ code: string, error: string } | null>(null)
const starting = ref(false)
const suggest = computed<SuggestResult | null>(() => {
  const j = job.value as RelayJob | null
  return j && j.kind === 'suggest' && j.status === 'succeeded' && j.result && 'items' in j.result ? j.result : null
})
const byNode = computed(() => new Map((suggest.value?.items ?? []).map(i => [i.nodeId, i])))

async function runSuggest() {
  startError.value = null
  starting.value = true
  try {
    const res = await relaysApi.suggest(props.relay.id)
    jobId.value = res.job.id
    seed(res.job)
  }
  catch (e) {
    startError.value = { code: e instanceof ApiError ? e.code : '', error: e instanceof Error ? e.message : String(e) }
  }
  finally {
    starting.value = false
  }
}

watch(suggest, (s) => {
  if (s)
    selected.value = mergeSuggestSelection(selected.value, s.items).filter(id => pickableIds.value.has(id))
})

const testStep = computed(() => job.value?.steps.find(s => s.id === 'test'))

// ---- list ----
const groups = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  const m = new Map<string, Node[]>()
  for (const n of pickable.value) {
    if (kw && !n.name.toLowerCase().includes(kw) && !n.server.toLowerCase().includes(kw))
      continue
    const src = n.source || '手动添加'
    m.set(src, [...(m.get(src) ?? []), n])
  }
  return [...m.entries()].sort(([a], [b]) => a.localeCompare(b, 'zh-CN')).map(([source, nodes]) => ({ source, nodes }))
})

function groupState(nodes: Node[]) {
  const sel = new Set(selected.value)
  const n = nodes.filter(x => sel.has(x.id)).length
  return { checked: n > 0 && n === nodes.length, indeterminate: n > 0 && n < nodes.length }
}
function toggleGroup(nodes: Node[], on: boolean) {
  const ids = new Set(nodes.map(n => n.id))
  const rest = selected.value.filter(id => !ids.has(id))
  selected.value = on ? [...rest, ...ids] : rest
}
function toggle(id: number, on: boolean) {
  const rest = selected.value.filter(x => x !== id)
  selected.value = on ? [...rest, id] : rest
}

const changes = computed(() => relaySelectionChanges(nodesStore.nodes, props.relay.id, selected.value))
const dirty = computed(() => changes.value.set.length + changes.value.clear.length > 0)
const nameOf = (id: number) => nodesStore.nodes.find(n => n.id === id)?.name

async function save() {
  const { set, clear } = changes.value
  saving.value = true
  try {
    if (set.length)
      notifyBatch(await nodesApi.batch(set, 'setRelay', props.relay.id), '设置中转', nameOf)
    if (clear.length)
      notifyBatch(await nodesApi.batch(clear, 'clearRelay'), '取消中转', nameOf)
    await nodesStore.load()
    void relaysStore.refresh(props.relay.id)
    finished.value = nodesStore.nodes.filter(n => n.relayId === props.relay.id).length
    emit('done', finished.value)
  }
  catch {}
  finally {
    saving.value = false
  }
}

function cellClass(it: SuggestItem | undefined, which: 'direct' | 'viaRelay') {
  if (!it)
    return ''
  return it[which].ok ? 'color-ant-success' : 'color-ant-error'
}
</script>

<template>
  <div v-if="finished !== null" class="grid gap-4 py-2">
    <div class="flex items-start gap-3">
      <CheckCircleFilled class="text-sy-ok sy-done-icon mt-0.5" />
      <div>
        <div class="text-title">
          已完成：{{ finished }} 个节点会经由「{{ relay.name }}」访问。
        </div>
        <div class="text-body-sm color-ant-text-secondary mt-0.5">
          以后可以在
          <router-link :to="{ name: 'nodes' }">
            节点
          </router-link>
          页面单独修改，或者在中转机卡片上点「选择节点」。
        </div>
      </div>
    </div>
    <div>
      <a-button size="small" @click="finished = null">
        再改改
      </a-button>
    </div>
  </div>
  <div v-else class="grid gap-3">
    <div class="text-body-sm color-ant-text-secondary">
      勾选需要经由「{{ relay.name }}」的节点：流量先到中转机，再由中转机连到节点。不确定的话，点「自动检测」让面板分别试一下直连和经中转。
    </div>
    <div class="flex flex-wrap items-center gap-2">
      <a-button :loading="starting || running" :disabled="!nodesStore.nodes.length" @click="runSuggest">
        <template #icon>
          <ExperimentOutlined />
        </template>
        自动检测哪些节点需要中转
      </a-button>
      <a-button v-if="running" size="small" type="text" @click="cancel()">
        取消检测
      </a-button>
      <span class="flex-1" />
      <a-input-search v-model:value="keyword" placeholder="搜索节点" allow-clear size="small" class="w-[180px]" />
    </div>
    <RelayErrorAlert v-if="startError" :code="startError.code" :error="startError.code === 'not_deployed' ? '请先部署中转机' : startError.error" />
    <div v-if="running && job" class="flex items-center gap-3">
      <a-progress :percent="jobProgress(job)" size="small" status="active" class="flex-1 m-0!" />
      <span class="text-caption color-ant-text-tertiary shrink-0">
        {{ testStep?.progress ? `已测 ${testStep.progress.done} / ${testStep.progress.total}` : (job.steps.find(s => s.status === 'running')?.title ?? '检测中') }}
      </span>
    </div>
    <a-alert v-else-if="job && job.status === 'failed'" type="error" show-icon :title="job.error || '检测失败'" :description="job.hint || undefined" />
    <a-alert v-else-if="expired" type="info" show-icon title="检测结果已过期，请重新检测" />
    <div v-if="suggest" class="text-body-sm color-ant-text-tertiary">
      检测地址 <span class="mono">{{ suggest.testUrl }}</span>，已按结果调整勾选（需要中转的勾上，直连即可的取消；未检测的节点和都不通的节点保持原样）。
    </div>

    <a-empty v-if="!pickable.length && !managedHere.length" description="还没有节点，先去导入节点" />
    <div v-else class="sy-nodes">
      <!-- imported nodes; the ones of 我的服务器 follow, read-only -->
      <section v-for="g in groups" :key="g.source" class="sy-group">
        <header class="sy-group-head">
          <a-checkbox
            :checked="groupState(g.nodes).checked"
            :indeterminate="groupState(g.nodes).indeterminate"
            @change="(e: any) => toggleGroup(g.nodes, !!e.target.checked)"
          >
            <span class="font-500">{{ g.source }}</span>
            <span class="color-ant-text-tertiary ml-1">（{{ g.nodes.length }}）</span>
          </a-checkbox>
          <span class="flex-1" />
          <span class="text-caption color-ant-text-tertiary">全选此来源</span>
        </header>
        <div v-if="suggest" class="sy-row sy-row-head">
          <span />
          <span>节点</span>
          <span>直连</span>
          <span>经中转</span>
          <span>建议</span>
        </div>
        <label v-for="n in g.nodes" :key="n.id" class="sy-row" :class="{ 'sy-row-suggest': !!suggest }">
          <a-checkbox :checked="selected.includes(n.id)" @change="(e: any) => toggle(n.id, !!e.target.checked)" />
          <span class="min-w-0 flex flex-wrap items-center gap-x-2 gap-y-1">
            <span class="truncate" :class="{ 'color-ant-text-tertiary': !n.enabled }">{{ n.name }}</span>
            <span class="text-caption color-ant-text-tertiary mono">{{ n.protocol }}</span>
            <RelayBadge v-if="n.relayId && n.relayId !== relay.id" :relay-id="n.relayId" />
            <span v-if="byNode.get(n.id) && relayGainText(byNode.get(n.id)!)" class="sy-chip sy-chip-ok">{{ relayGainText(byNode.get(n.id)!) }}</span>
            <span v-if="n.protocol === 'http' || byNode.get(n.id)?.udp === false" class="sy-chip">不支持 UDP</span>
          </span>
          <template v-if="suggest">
            <span class="mono text-caption" :class="cellClass(byNode.get(n.id), 'direct')" :title="byNode.get(n.id)?.direct.error || undefined">
              {{ byNode.get(n.id) ? suggestCellText(byNode.get(n.id)!.direct) : '—' }}
            </span>
            <span class="mono text-caption" :class="cellClass(byNode.get(n.id), 'viaRelay')" :title="byNode.get(n.id)?.viaRelay.error || undefined">
              {{ byNode.get(n.id) ? suggestCellText(byNode.get(n.id)!.viaRelay) : '—' }}
            </span>
            <span>
              <a-tag v-if="byNode.get(n.id)" :color="recommendColor(byNode.get(n.id)!.recommend)" :bordered="false" class="m-0!">
                {{ recommendLabel(byNode.get(n.id)!.recommend) }}
              </a-tag>
            </span>
          </template>
        </label>
      </section>
      <section v-if="managedHere.length" class="sy-group">
        <header class="sy-group-head">
          <span class="font-500">我的服务器生成的节点</span>
          <span class="color-ant-text-tertiary">（{{ managedHere.length }}）</span>
          <span class="flex-1" />
          <span class="text-caption color-ant-text-tertiary">在服务器详情里设置</span>
        </header>
        <div v-for="n in managedHere" :key="n.id" class="sy-row sy-row-static">
          <a-checkbox checked disabled />
          <span class="min-w-0 flex flex-wrap items-center gap-x-2 gap-y-1">
            <span class="truncate" :class="{ 'color-ant-text-tertiary': !n.enabled }">{{ n.name }}</span>
            <router-link v-if="n.serverId" :to="{ name: 'server', params: { id: String(n.serverId) }, query: { section: 'protocols' } }" class="text-caption">
              在服务器详情里设置
            </router-link>
          </span>
        </div>
      </section>
    </div>

    <div class="flex flex-wrap items-center gap-2 pt-2 sy-foot">
      <span class="text-body-sm color-ant-text-secondary">
        已选 {{ selected.length }} 个
        <template v-if="dirty">（新增 {{ changes.set.length }}，取消 {{ changes.clear.length }}）</template>
      </span>
      <span class="flex-1" />
      <a-button @click="emit('skip')">
        {{ skipText }}
      </a-button>
      <a-button type="primary" :loading="saving" :disabled="!dirty" @click="save">
        完成
      </a-button>
    </div>
  </div>
</template>

<style scoped>
.sy-nodes {
  display: grid;
  gap: 10px;
  max-height: 46vh;
  overflow: auto;
  padding-right: 2px;
}
.sy-group {
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  overflow: hidden;
}
.sy-group-head {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  background: var(--sy-sunken);
}
.sy-row {
  display: grid;
  grid-template-columns: 22px minmax(0, 1fr);
  align-items: center;
  gap: 8px;
  padding: 7px 12px;
  border-top: 1px solid var(--sy-line);
  cursor: pointer;
  font-size: 13px;
}
.sy-row-suggest,
.sy-row-head {
  grid-template-columns: 22px minmax(0, 1fr) 64px 64px 72px;
}
.sy-row-static { cursor: default; }
.sy-row-head {
  cursor: default;
  font-size: 12px;
  color: var(--sy-faint);
  padding-top: 4px;
  padding-bottom: 4px;
}
.sy-foot { border-top: 1px solid var(--sy-line); }
.sy-done-icon { font-size: 22px; }
@media (max-width: 520px) {
  .sy-row-suggest,
  .sy-row-head {
    grid-template-columns: 22px minmax(0, 1fr) 52px 52px;
  }
  .sy-row-suggest > :last-child,
  .sy-row-head > :last-child { display: none; }
}
</style>
