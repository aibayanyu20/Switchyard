import type { Node } from '@/api/types'
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { nodesApi } from '@/api'
import { fastestNode, preferredNodeRef } from '@/components/nodes/nodeUtils'
import { buildOutboundOptions, outboundLabel } from '@/utils/outbound'

/** Shared node list: used by the nodes page and every outbound select. */
export const useNodesStore = defineStore('nodes', () => {
  const nodes = ref<Node[]>([])
  const loaded = ref(false)
  const loading = ref(false)

  async function load() {
    loading.value = true
    try {
      const res = await nodesApi.list()
      nodes.value = res.nodes ?? []
      loaded.value = true
    }
    finally {
      loading.value = false
    }
  }

  async function ensure() {
    if (!loaded.value && !loading.value)
      await load()
  }

  function upsert(n: Node) {
    const i = nodes.value.findIndex(x => x.id === n.id)
    if (i >= 0)
      nodes.value.splice(i, 1, n)
    else nodes.value.push(n)
  }

  function remove(id: number) {
    nodes.value = nodes.value.filter(n => n.id !== id)
  }

  function applyLatency(results: { id: number, latencyMs: number }[]) {
    const now = new Date().toISOString()
    for (const r of results) {
      const n = nodes.value.find(x => x.id === r.id)
      if (n) {
        n.latencyMs = r.latencyMs
        n.latencyAt = now
      }
    }
  }

  const outboundOptions = computed(() => buildOutboundOptions(nodes.value))
  const sources = computed(() => [...new Set(nodes.value.map(n => n.source))].sort())
  const protocols = computed(() => [...new Set(nodes.value.map(n => n.protocol).filter(Boolean))].sort())
  const label = (ref: string) => outboundLabel(ref, nodes.value)
  /** fastest enabled node with a successful test (shown as 推荐) */
  const fastest = computed(() => fastestNode(nodes.value))
  const enabledCount = computed(() => nodes.value.filter(n => n.enabled).length)
  /** default node for a "走代理" choice; see preferredNodeRef */
  const preferredRef = (preferred?: string | null) => preferredNodeRef(nodes.value, preferred)

  return { nodes, loaded, loading, load, ensure, upsert, remove, applyLatency, outboundOptions, sources, protocols, label, fastest, enabledCount, preferredRef }
})
