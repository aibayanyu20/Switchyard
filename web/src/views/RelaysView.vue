<script setup lang="ts">
import type { Relay } from '@/api/types'
import type { ListView } from '@/components/common/ListToolbar.vue'
import { CloudServerOutlined, PlusOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { relaysApi } from '@/api'
import ListToolbar from '@/components/common/ListToolbar.vue'
import AddRelayWizard from '@/components/relays/AddRelayWizard.vue'
import RelayBinariesCard from '@/components/relays/RelayBinariesCard.vue'
import RelayCard from '@/components/relays/RelayCard.vue'
import RelayDeleteModal from '@/components/relays/RelayDeleteModal.vue'
import RelayEditModal from '@/components/relays/RelayEditModal.vue'
import RelayJobModal from '@/components/relays/RelayJobModal.vue'
import RelayNodesDrawer from '@/components/relays/RelayNodesDrawer.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import ListSkeleton from '@/components/ui/ListSkeleton.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useNow } from '@/composables/useNow'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useStatusStore } from '@/stores/status'
import { feedback } from '@/utils/feedback'

const relaysStore = useRelaysStore()
const nodesStore = useNodesStore()
const statusStore = useStatusStore()
const { relays, loading } = storeToRefs(relaysStore)
const now = useNow()

// card list only (v0.8); ListToolbar still wants a view model
const view = ref<ListView>('card')
const filter = ref('all')
const selected = ref<number[]>([])
const testing = ref(new Set<number>())

const filterOptions = [
  { label: '全部', value: 'all' },
  { label: '运行中', value: 'ready' },
  { label: '有问题', value: 'problem' },
  { label: '未部署', value: 'new' },
]

let timer: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  void relaysStore.load().catch(() => {})
  void nodesStore.ensure()
  // status changes come from deploy jobs and the 5-minute health check
  timer = setInterval(() => void relaysStore.load().catch(() => {}), 15_000)
})
onBeforeUnmount(() => timer && clearInterval(timer))

const empty = computed(() => relaysStore.loaded && !relays.value.length)
const filtered = computed(() => relays.value.filter((r) => {
  switch (filter.value) {
    case 'ready':
      return r.status === 'ready'
    case 'problem':
      return r.status === 'failed' || r.status === 'unreachable'
    case 'new':
      return r.status === 'new'
    default:
      return true
  }
}))
const visibleIds = computed(() => filtered.value.map(r => r.id))
watch(visibleIds, (ids) => {
  const vis = new Set(ids)
  if (selected.value.some(id => !vis.has(id)))
    selected.value = selected.value.filter(id => vis.has(id))
})

// ---- actions ----
const wizardOpen = ref(false)
const current = ref<Relay | null>(null)
const editOpen = ref(false)
const deleteOpen = ref(false)
const nodesOpen = ref(false)
const jobOpen = ref(false)
const jobKind = ref<'deploy' | 'uninstall'>('deploy')
const live = computed(() => (current.value ? relaysStore.byId(current.value.id) ?? current.value : null))

function openWith(r: Relay, which: 'edit' | 'delete' | 'nodes' | 'deploy' | 'uninstall') {
  current.value = r
  if (which === 'edit')
    editOpen.value = true
  else if (which === 'delete')
    deleteOpen.value = true
  else if (which === 'nodes')
    nodesOpen.value = true
  else {
    jobKind.value = which
    jobOpen.value = true
  }
}

async function test(ids: number[]) {
  testing.value = new Set([...testing.value, ...ids])
  let ok = 0
  await Promise.all(ids.map(async (id) => {
    try {
      const res = await relaysApi.test(id)
      relaysStore.upsert(res.relay)
      if (res.tcp.ok)
        ok++
      if (ids.length === 1) {
        if (!res.tcp.ok)
          feedback.message.error(`连不上中转机：${res.tcp.error || '连接失败'}`)
        else if (res.delay.ok)
          feedback.message.success(`中转机正常：经中转 ${res.delay.latencyMs} ms`)
        else feedback.message.warning(`端口可连接，但经中转测速失败：${res.delay.error}`)
      }
    }
    catch {}
    finally {
      const left = new Set(testing.value)
      left.delete(id)
      testing.value = left
    }
  }))
  if (ids.length > 1)
    feedback.message.success(`测试完成：${ok} / ${ids.length} 可连接`)
  void statusStore.load()
}
</script>

<template>
  <PageHeader title="中转机" sub="在你的 VPS 上一键部署中转，让节点更快更稳">
    <template #primary>
      <a-button type="primary" @click="wizardOpen = true">
        <template #icon>
          <PlusOutlined />
        </template>
        添加中转机
      </a-button>
    </template>
  </PageHeader>
  <div class="sy-stack">
    <ListSkeleton v-if="loading && !relaysStore.loaded" :rows="2" />
    <EmptyState
      v-else-if="empty"
      :icon="CloudServerOutlined"
      title="还没有中转机"
      description="有一台 VPS？填上 SSH 信息就能一键部署"
    >
      <template #action>
        <a-button type="primary" size="large" @click="wizardOpen = true">
          添加中转机
        </a-button>
      </template>
    </EmptyState>
    <template v-else-if="relaysStore.loaded">
      <ListToolbar
        v-model:view="view"
        v-model:filter="filter"
        v-model:selected="selected"
        title="中转机"
        :count="relays.length"
        :filter-options="filterOptions"
        :visible-ids="visibleIds"
        hide-view-toggle
        storage-key="relays"
      >
        <template #batch>
          <a-button size="small" :loading="[...testing].some(id => selected.includes(id))" @click="test([...selected])">
            测试
          </a-button>
        </template>
      </ListToolbar>
      <a-empty v-if="!filtered.length" description="没有符合条件的中转机" class="py-10" />
      <div v-else class="sy-card-grid">
        <RelayCard
          v-for="r in filtered"
          :key="r.id"
          :relay="r"
          :selected="selected.includes(r.id)"
          :testing="testing.has(r.id)"
          :now="now"
          @update:selected="v => (selected = v ? [...selected.filter(x => x !== r.id), r.id] : selected.filter(x => x !== r.id))"
          @test="test([r.id])"
          @deploy="openWith(r, 'deploy')"
          @nodes="openWith(r, 'nodes')"
          @edit="openWith(r, 'edit')"
          @uninstall="openWith(r, 'uninstall')"
          @remove="openWith(r, 'delete')"
        />
      </div>
    </template>
    <SectionCard
      title="离线安装包"
      description="服务器下载不了 sing-box 时，可以在这里手动上传"
      collapsible
      :default-open="false"
    >
      <RelayBinariesCard />
    </SectionCard>
  </div>
  <AddRelayWizard v-model:open="wizardOpen" />
  <RelayEditModal v-model:open="editOpen" :relay="live" />
  <RelayDeleteModal v-model:open="deleteOpen" :relay="live" />
  <RelayNodesDrawer v-model:open="nodesOpen" :relay="live" />
  <RelayJobModal v-model:open="jobOpen" :relay="live" :kind="jobKind" />
</template>
