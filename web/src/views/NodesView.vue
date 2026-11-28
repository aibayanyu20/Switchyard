<script setup lang="ts">
import type { Node } from '@/api/types'
import { ImportOutlined, PlusOutlined, ThunderboltOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { nodesApi } from '@/api'
import ImportDrawer from '@/components/nodes/ImportDrawer.vue'
import NodeEditModal from '@/components/nodes/NodeEditModal.vue'
import NodeFilters from '@/components/nodes/NodeFilters.vue'
import NodesEmpty from '@/components/nodes/NodesEmpty.vue'
import NodeTable from '@/components/nodes/NodeTable.vue'
import { useNodesStore } from '@/stores/nodes'
import { useStatusStore } from '@/stores/status'
import { feedback } from '@/utils/feedback'

const nodesStore = useNodesStore()
const statusStore = useStatusStore()
const { nodes, loading, sources, protocols } = storeToRefs(nodesStore)

const source = ref<string>()
const protocol = ref<string>()
const keyword = ref('')
const selected = ref<number[]>([])
const busyId = ref<number | null>(null)
const testing = ref(new Set<number>())
const importOpen = ref(false)
const editOpen = ref(false)
const editing = ref<Node | null>(null)

onMounted(() => void nodesStore.load())

// /nodes?import=1 (linked from the onboarding checklist / pickers) opens the import drawer
const route = useRoute()
const router = useRouter()
watch(() => route.query.import, (v) => {
  if (v === undefined)
    return
  importOpen.value = true
  const { import: _drop, ...rest } = route.query
  void router.replace({ query: rest })
}, { immediate: true })

const empty = computed(() => nodesStore.loaded && !nodes.value.length)

/** after an import, measure latency right away so pickers can recommend the fastest node */
function onImported(count: number) {
  void statusStore.load()
  if (count > 0)
    void testLatency([])
}

const filtered = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  return nodes.value.filter(n =>
    (source.value === undefined || n.source === source.value)
    && (protocol.value === undefined || n.protocol === protocol.value)
    && (!kw || n.name.toLowerCase().includes(kw) || n.server.toLowerCase().includes(kw)),
  )
})

// drop selections that disappeared (deleted)
watch(nodes, (ns) => {
  const ids = new Set(ns.map(n => n.id))
  selected.value = selected.value.filter(id => ids.has(id))
})

async function testLatency(ids: number[]) {
  const target = ids.length ? ids : nodes.value.filter(n => n.enabled).map(n => n.id)
  testing.value = new Set(target)
  try {
    const res = await nodesApi.latency(ids)
    nodesStore.applyLatency(res.results ?? [])
    const ok = (res.results ?? []).filter(r => r.latencyMs >= 0).length
    feedback.message.success(`测速完成：${ok} / ${res.results?.length ?? 0} 可用`)
  }
  catch {}
  finally {
    testing.value = new Set()
  }
}

async function toggle(n: Node, enabled: boolean) {
  busyId.value = n.id
  try {
    const res = await nodesApi.update(n.id, { name: n.name, source: n.source, outbound: n.outbound, enabled })
    nodesStore.upsert(res.node)
    void statusStore.load()
  }
  catch {}
  finally {
    busyId.value = null
  }
}

async function remove(n: Node) {
  try {
    await nodesApi.remove(n.id)
    nodesStore.remove(n.id)
    void statusStore.load()
  }
  catch {}
}

function openEdit(n: Node | null) {
  editing.value = n
  editOpen.value = true
}
</script>

<template>
  <div class="page-head">
    <h2 class="page-title">
      节点
    </h2>
    <span class="page-sub">节点 = 你购买或自建的代理服务器，设备通过它访问外网</span>
    <span class="flex-1" />
    <a-space wrap>
      <a-button :loading="testing.size > 0" @click="testLatency(selected)">
        <template #icon>
          <ThunderboltOutlined />
        </template>
        {{ selected.length ? `测速所选（${selected.length}）` : '全部测速' }}
      </a-button>
      <a-button @click="openEdit(null)">
        <template #icon>
          <PlusOutlined />
        </template>
        手动添加
      </a-button>
      <a-button type="primary" @click="importOpen = true">
        <template #icon>
          <ImportOutlined />
        </template>
        导入节点
      </a-button>
    </a-space>
  </div>
  <NodesEmpty v-if="empty" @import="importOpen = true" @create="openEdit(null)" />
  <a-card v-else variant="borderless" :styles="{ body: { padding: 0 } }">
    <div class="p-3 flex flex-wrap items-center gap-2">
      <NodeFilters v-model:source="source" v-model:protocol="protocol" v-model:keyword="keyword" :sources="sources" :protocols="protocols" />
      <span class="flex-1" />
      <span class="text-[12.5px] color-ant-text-tertiary">{{ filtered.length }} / {{ nodes.length }} 个节点</span>
    </div>
    <NodeTable
      v-model:selected="selected"
      :nodes="filtered"
      :loading="loading"
      :busy-id="busyId"
      :testing="testing"
      @edit="openEdit"
      @remove="remove"
      @toggle="toggle"
    />
  </a-card>
  <ImportDrawer v-model:open="importOpen" @imported="onImported" />
  <NodeEditModal v-model:open="editOpen" :node="editing" @saved="statusStore.load()" />
</template>
