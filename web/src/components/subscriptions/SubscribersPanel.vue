<script setup lang="ts">
import type { Subscriber } from '@/api/types'
import { TeamOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import ResourceCard from '@/components/common/ResourceCard.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import ListSkeleton from '@/components/ui/ListSkeleton.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import { useNow } from '@/composables/useNow'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { relativeTime } from '@/utils/cards'
import { formatTime } from '@/utils/format'
import { clientName, expiryText, subscriberStatus } from '@/utils/subscriptions'
import QuotaBar from './QuotaBar.vue'
import SubscriberDrawer from './SubscriberDrawer.vue'
import SubscriberEditModal from './SubscriberEditModal.vue'

/** 订阅用户 tab: one card per person (status, period use vs quota, expiry, last fetch, servers). */
const store = useSubscriptionsStore()
const { subscribers } = storeToRefs(store)
const now = useNow()
const route = useRoute()
const loading = ref(false)
const filter = ref<'all' | 'active' | 'paused' | 'off'>('all')

async function load() {
  loading.value = true
  try {
    await store.loadSubscribers()
  }
  catch {}
  finally {
    loading.value = false
  }
}
onMounted(() => {
  void load()
  void store.ensureProfiles()
})

const filtered = computed(() => subscribers.value.filter((s) => {
  switch (filter.value) {
    case 'active':
      return s.enabled && s.active
    case 'paused':
      return s.enabled && !s.active
    case 'off':
      return !s.enabled
    default:
      return true
  }
}))
const filterOptions = computed(() => [
  { label: `全部 ${subscribers.value.length}`, value: 'all' },
  { label: '正常', value: 'active' },
  { label: '已暂停', value: 'paused' },
  { label: '已停用', value: 'off' },
])

// ---- dialogs ----
// v0.18: one overlay at a time. 添加 = SubscriberEditModal; a person's details, 编辑 and 续期
// all happen inside SubscriberDrawer (edit form / inline 续期 section), never a modal on top of it.
const addOpen = ref(false)
const detailOpen = ref(false)
const detailMode = ref<'view' | 'edit' | 'renew'>('view')
const currentId = ref<number | null>(null)
const current = computed(() => subscribers.value.find(s => s.id === currentId.value) ?? null)

function add() {
  addOpen.value = true
}
function openDrawer(s: Subscriber, mode: 'view' | 'edit' | 'renew') {
  currentId.value = s.id
  detailMode.value = mode
  detailOpen.value = true
}
function edit(s: Subscriber) {
  openDrawer(s, 'edit')
}
function detail(s: Subscriber) {
  openDrawer(s, 'view')
}
function renew(s: Subscriber) {
  openDrawer(s, 'renew')
}
function onSaved(s: Subscriber, created: boolean) {
  if (created)
    detail(s)
}

// deep link: /subscriptions?user=<id>
watch(() => [route.query.user, store.loaded.subscribers] as const, ([u, ok]) => {
  const id = Number(u)
  if (ok && id && subscribers.value.some(s => s.id === id))
    detail(subscribers.value.find(s => s.id === id)!)
}, { immediate: true })

function cardStatus(s: Subscriber) {
  const st = subscriberStatus(s, now.value)
  return st.tone === 'ok' ? 'ok' : st.tone === 'neutral' ? 'off' : st.tone === 'bad' ? 'bad' : 'warn'
}

defineExpose({ add })
</script>

<template>
  <div class="sy-stack">
    <ListSkeleton v-if="!store.loaded.subscribers && loading" :rows="2" />
    <EmptyState
      v-else-if="store.loaded.subscribers && !subscribers.length"
      :icon="TeamOutlined"
      title="还没有订阅用户"
      description="给家人朋友各建一个，他们在手机上导入订阅链接就能用你的服务器"
    >
      <template #action>
        <a-button type="primary" size="large" @click="add">
          添加订阅用户
        </a-button>
      </template>
    </EmptyState>
    <template v-else-if="store.loaded.subscribers">
      <div class="flex flex-wrap items-center gap-2">
        <a-segmented v-model:value="filter" :options="filterOptions" size="small" />
      </div>
      <a-empty v-if="!filtered.length" description="没有符合条件的用户" class="py-10" />
      <div v-else class="sy-card-grid">
        <ResourceCard
          v-for="s in filtered"
          :key="s.id"
          :title="s.name"
          :status="cardStatus(s)"
          :selectable="false"
          :muted="!s.enabled"
          :subtitle="s.ruleProfileName || '不用规则方案'"
          :meta-right="s.allServers ? '全部服务器' : `${s.serverCount} 台服务器`"
        >
          <template #title>
            <button type="button" class="sy-sp-title" @click="detail(s)">
              <span class="truncate">{{ s.name }}</span>
            </button>
          </template>
          <template #tags>
            <StatusBadge v-bind="subscriberStatus(s, now)" />
            <span v-if="s.externalNodeCount > 0" class="sy-chip sy-chip-warn">含 {{ s.externalNodeCount }} 个外部订阅节点</span>
          </template>
          <template #panel>
            <QuotaBar :used="s.periodUp + s.periodDown" :quota="s.quotaBytes" compact />
            <div class="flex flex-wrap gap-x-3 gap-y-1 text-caption text-sy-muted">
              <span>
                到期：<template v-if="expiryText(s.expiresAt, now).date">{{ expiryText(s.expiresAt, now).date }} · </template><span :class="expiryText(s.expiresAt, now).tone !== 'neutral' ? `text-sy-${expiryText(s.expiresAt, now).tone}` : ''">{{ expiryText(s.expiresAt, now).left }}</span>
              </span>
              <span :title="s.lastFetchAt ? formatTime(s.lastFetchAt) : undefined">
                {{ s.lastFetchAt ? `${relativeTime(s.lastFetchAt, now)}更新 · ${clientName(s.lastFetchUa) || '未知客户端'}` : '还没更新过订阅' }}
              </span>
            </div>
          </template>
          <template #footer>
            <a-button type="link" size="small" class="px-0!" @click="detail(s)">
              订阅链接
            </a-button>
            <a-button type="link" size="small" class="px-0!" @click="renew(s)">
              续期
            </a-button>
            <a-button type="link" size="small" class="px-0!" @click="edit(s)">
              编辑
            </a-button>
          </template>
        </ResourceCard>
      </div>
    </template>
  </div>
  <SubscriberEditModal v-model:open="addOpen" :subscriber="null" @saved="onSaved" />
  <SubscriberDrawer v-model:open="detailOpen" v-model:mode="detailMode" :subscriber="current" />
</template>

<style scoped>
.sy-sp-title {
  display: inline-flex;
  min-width: 0;
  max-width: 100%;
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  color: inherit;
  cursor: pointer;
}
.sy-sp-title:hover { color: var(--sy-accent); }
</style>
