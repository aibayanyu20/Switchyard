<script setup lang="ts">
import type { ExternalSub } from '@/api/types'
import { CloudDownloadOutlined, EllipsisOutlined, HolderOutlined } from '@antdv-next/icons'
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { VueDraggable } from 'vue-draggable-plus'
import { externalSubsApi } from '@/api'
import EmptyState from '@/components/ui/EmptyState.vue'
import ListSkeleton from '@/components/ui/ListSkeleton.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import { useNow } from '@/composables/useNow'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { relativeTime } from '@/utils/cards'
import { confirm, feedback } from '@/utils/feedback'
import { viaChips } from '@/utils/fetchVia'
import { formatTime } from '@/utils/format'
import { formatBytes } from '@/utils/gateway'
import { intervalText, userinfoSummary } from '@/utils/subscriptions'
import ExternalSubDrawer from './ExternalSubDrawer.vue'
import ExternalSubEditModal from './ExternalSubEditModal.vue'
import QuotaBar from './QuotaBar.vue'

/** 外部订阅 tab: provider usage, last refresh, counts; 立即更新 / 编辑 / 删除; drag = priority. */
const store = useSubscriptionsStore()
const nodesStore = useNodesStore()
const relays = useRelaysStore()
void relays.ensure()
const route = useRoute()
const now = useNow()
const loading = ref(false)
const list = ref<ExternalSub[]>([])
watch(() => store.externals, v => (list.value = [...v].sort((a, b) => a.position - b.position)), { immediate: true, deep: true })

async function load() {
  loading.value = true
  try {
    await store.loadExternals()
  }
  catch {}
  finally {
    loading.value = false
  }
}
onMounted(load)

const refreshing = ref(new Set<number>())
async function refresh(e: ExternalSub) {
  refreshing.value = new Set([...refreshing.value, e.id])
  try {
    const r = await externalSubsApi.refresh(e.id)
    store.upsertExternal(r.subscription)
    if (r.error)
      feedback.message.error(`更新失败：${r.error}`)
    else if (r.result)
      feedback.message.success(`已更新：新增 ${r.result.added}、更新 ${r.result.updated}、移除 ${r.result.removed} 个节点，${r.result.rules} 条规则`)
    void nodesStore.load()
  }
  catch {}
  finally {
    const s = new Set(refreshing.value)
    s.delete(e.id)
    refreshing.value = s
  }
}

async function remove(e: ExternalSub) {
  if (!(await confirm({ title: `删除外部订阅「${e.name}」？`, content: '它的节点和规则会一起删掉；还有设备或规则在用的节点会保留成普通节点。', okText: '删除', danger: true })))
    return
  try {
    const r = await externalSubsApi.remove(e.id)
    store.externals = store.externals.filter(x => x.id !== e.id)
    feedback.message.success(r.keptNodes?.length ? `已删除，保留了 ${r.keptNodes.length} 个还在用的节点` : '已删除')
    void nodesStore.load()
  }
  catch {}
}

async function onReorder() {
  const ids = list.value.map(e => e.id)
  try {
    store.externals = (await externalSubsApi.order(ids)) ?? []
    feedback.message.success('已调整先后顺序')
  }
  catch {
    void load()
  }
}

// ---- dialogs ----
const editOpen = ref(false)
const editing = ref<ExternalSub | null>(null)
const detailOpen = ref(false)
const detailId = ref<number | null>(null)
const detail = computed(() => store.externals.find(e => e.id === detailId.value) ?? null)
function add() {
  editing.value = null
  editOpen.value = true
}
function edit(e: ExternalSub) {
  editing.value = e
  editOpen.value = true
}
function openDetail(e: ExternalSub) {
  detailId.value = e.id
  detailOpen.value = true
}
watch(() => [route.query.ext, store.loaded.externals] as const, ([x, ok]) => {
  const id = Number(x)
  const e = ok && id ? store.externals.find(y => y.id === id) : undefined
  if (e)
    openDetail(e)
}, { immediate: true })

function menu(e: ExternalSub) {
  return [
    { key: 'edit', label: '编辑' },
    { key: 'toggle', label: e.enabled ? '停用' : '启用' },
    { type: 'divider' as const },
    { key: 'remove', label: '删除', danger: true },
  ]
}
async function onMenu(e: ExternalSub, key: string | number) {
  if (key === 'edit')
    edit(e)
  else if (key === 'remove')
    void remove(e)
  else if (key === 'toggle') {
    try {
      const r = await externalSubsApi.update(e.id, { enabled: !e.enabled })
      store.upsertExternal(r.subscription)
      void nodesStore.load()
    }
    catch {}
  }
}

function state(e: ExternalSub) {
  if (!e.enabled)
    return { tone: 'neutral' as const, label: '已停用' }
  if (e.lastError)
    return { tone: 'bad' as const, label: '更新失败' }
  if (!e.lastOkAt)
    return { tone: 'neutral' as const, label: '还没更新过' }
  return { tone: 'ok' as const, label: '正常' }
}

defineExpose({ add })
</script>

<template>
  <div class="sy-stack">
    <div class="text-body-sm text-sy-muted">
      机场订阅会定时自动更新节点和规则。多个外部订阅时，排在上面的规则先生效（拖动左边的把手调整）。
    </div>
    <ListSkeleton v-if="!store.loaded.externals && loading" :rows="2" />
    <EmptyState v-else-if="store.loaded.externals && !list.length" :icon="CloudDownloadOutlined" title="还没有外部订阅" description="添加机场的订阅链接，节点和规则会定时自动更新">
      <template #action>
        <a-button type="primary" size="large" @click="add">
          添加外部订阅
        </a-button>
      </template>
    </EmptyState>
    <VueDraggable v-else v-model="list" handle=".sy-esp-grip" :animation="150" :disabled="list.length < 2" class="grid gap-3" @end="onReorder">
      <article v-for="(e, i) in list" :key="e.id" class="sy-esp-card" :class="{ 'is-off': !e.enabled }">
        <header class="sy-esp-head">
          <HolderOutlined v-if="list.length > 1" class="sy-esp-grip" :aria-label="`拖动调整「${e.name}」的先后`" />
          <span v-if="list.length > 1" class="sy-chip sy-chip-plain mono">{{ i + 1 }}</span>
          <button type="button" class="sy-esp-title" @click="openDetail(e)">
            <CloudDownloadOutlined class="text-sy-accent" />
            <span class="truncate">{{ e.name }}</span>
          </button>
          <StatusBadge v-bind="state(e)" />
          <span class="flex-1" />
          <a-dropdown :menu="{ items: menu(e), onClick: ({ key }: { key: string | number }) => onMenu(e, key) }" :trigger="['click']" placement="bottomRight">
            <a-button type="text" size="small" aria-label="更多操作">
              <template #icon>
                <EllipsisOutlined />
              </template>
            </a-button>
          </a-dropdown>
        </header>
        <div class="text-caption text-sy-faint mono truncate" :title="e.urlHint">
          {{ e.urlHint }}
        </div>
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div class="sy-esp-box">
            <div class="text-caption text-sy-faint mb-1">
              机场套餐
            </div>
            <template v-if="userinfoSummary(e.userinfo)">
              <QuotaBar :used="userinfoSummary(e.userinfo)!.used" :quota="userinfoSummary(e.userinfo)!.total" compact />
              <div class="text-caption text-sy-muted mt-1">
                {{ userinfoSummary(e.userinfo)!.expire ? `到期 ${userinfoSummary(e.userinfo)!.expire}` : '没有到期信息' }}
              </div>
            </template>
            <div v-else class="text-body-sm text-sy-muted">
              机场没有返回用量信息
            </div>
          </div>
          <div class="sy-esp-box">
            <div class="text-caption text-sy-faint mb-1">
              上次更新
            </div>
            <div class="text-body-sm" :title="e.lastFetchAt ? formatTime(e.lastFetchAt) : undefined">
              {{ e.lastFetchAt ? relativeTime(e.lastFetchAt, now) : '还没更新过' }}<span class="text-sy-faint"> · {{ intervalText(e.intervalMin) }}</span>
            </div>
            <div v-if="e.lastError" class="text-caption text-sy-bad sy-break mt-0.5">
              {{ e.lastError }}
            </div>
            <div v-else-if="e.lastResult" class="text-caption text-sy-muted mt-0.5">
              新增 {{ e.lastResult.added }} · 更新 {{ e.lastResult.updated }} · 移除 {{ e.lastResult.removed }}<template v-if="e.lastResult.disabled">
                · 停用 {{ e.lastResult.disabled }}
              </template>
            </div>
          </div>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <span class="sy-chip">{{ e.nodeCount }} 个节点</span>
          <span class="sy-chip">{{ e.importRules ? `${e.ruleCount} 条规则` : '不导入规则' }}</span>
          <span v-if="e.warnCount" class="sy-chip sy-chip-warn">{{ e.warnCount }} 条提示</span>
          <span v-if="e.importRules && e.applyLocal" class="sy-chip sy-chip-plain">规则也用于本机设备</span>
          <span v-for="c in viaChips(e, relays.relays)" :key="c" class="sy-chip sy-chip-accent">{{ c }}</span>
          <span v-if="e.userinfo && e.userinfo.total" class="text-caption text-sy-faint ml-auto">已用 {{ formatBytes(e.userinfo.upload + e.userinfo.download) }}</span>
        </div>
        <footer class="flex flex-wrap gap-3">
          <a-button type="link" size="small" class="px-0!" :loading="refreshing.has(e.id)" @click="refresh(e)">
            立即更新
          </a-button>
          <a-button type="link" size="small" class="px-0!" @click="openDetail(e)">
            节点和规则
          </a-button>
          <a-button type="link" size="small" class="px-0!" @click="edit(e)">
            编辑
          </a-button>
        </footer>
      </article>
    </VueDraggable>
  </div>
  <ExternalSubEditModal v-model:open="editOpen" :sub="editing" />
  <ExternalSubDrawer v-model:open="detailOpen" :sub="detail" />
</template>

<style scoped>
.sy-esp-card {
  display: grid;
  gap: 10px;
  min-width: 0;
  padding: 14px 16px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-surface);
}
.sy-esp-card.is-off { opacity: .65; }
.sy-esp-head { display: flex; align-items: center; gap: 8px; min-width: 0; }
.sy-esp-grip { cursor: grab; color: var(--sy-faint); }
.sy-esp-title {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  font-weight: 600;
  color: inherit;
  cursor: pointer;
}
.sy-esp-title:hover { color: var(--sy-accent); }
.sy-esp-box {
  min-width: 0;
  padding: 10px 12px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
}
</style>
