import type { Node } from '@/api/types'
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { nodesApi } from '@/api'
import { fastestNode, preferredNodeRef } from '@/components/nodes/nodeUtils'
import { buildOutboundOptions, outboundLabel } from '@/utils/outbound'
import { useRelaysStore } from './relays'

/** Shared node list: used by the nodes page and every outbound select. */
export const useNodesStore = defineStore('nodes', () => {
  const nodes = ref<Node[]>([])
  const loaded = ref(false)
  const loading = ref(false)
  /** v0.16: why the last load() failed (null after a successful one): pages show LoadError */
  const error = ref<string | null>(null)
  const relaysStore = useRelaysStore()

  async function load() {
    loading.value = true
    // labels / outbound options resolve relay:N refs from the relays store, so
    // every page that loads nodes also needs the relays (once)
    void relaysStore.ensure()
    try {
      const res = await nodesApi.list()
      nodes.value = res.nodes ?? []
      loaded.value = true
      error.value = null
    }
    catch (e) {
      error.value = e instanceof Error ? e.message : String(e)
      throw e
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

  function applyLatency(results: { id: number, latencyMs: number, relayId?: number }[]) {
    const now = new Date().toISOString()
    for (const r of results) {
      const n = nodes.value.find(x => x.id === r.id)
      if (n) {
        n.latencyMs = r.latencyMs
        n.latencyAt = now
      }
    }
  }

  /** ids being latency-tested right now (shared by the nodes page and the 添加节点 dialog) */
  const testing = ref(new Set<number>())

  /**
   * Test the given nodes (all enabled ones when empty) and apply the results.
   * Returns { ok, bad } counts; throws on API errors.
   */
  async function testLatency(ids: number[] = []): Promise<{ ok: number, bad: number }> {
    const target = ids.length ? ids : nodes.value.filter(n => n.enabled).map(n => n.id)
    testing.value = new Set([...testing.value, ...target])
    try {
      const res = await nodesApi.latency(ids)
      const results = res.results ?? []
      applyLatency(results)
      const ok = results.filter(r => r.latencyMs >= 0).length
      return { ok, bad: results.length - ok }
    }
    finally {
      const left = new Set(testing.value)
      for (const id of target)
        left.delete(id)
      testing.value = left
    }
  }

  // v0.7: relays are valid exits too (group appended after the node groups)
  const outboundOptions = computed(() => buildOutboundOptions(nodes.value, relaysStore.relays))
  const sources = computed(() => [...new Set(nodes.value.map(n => n.source))].sort())
  const protocols = computed(() => [...new Set(nodes.value.map(n => n.protocol).filter(Boolean))].sort())
  const label = (ref: string) => outboundLabel(ref, nodes.value, relaysStore.relays)
  /** fastest enabled node with a successful test (shown as 推荐) */
  const fastest = computed(() => fastestNode(nodes.value))
  const enabledCount = computed(() => nodes.value.filter(n => n.enabled).length)
  /** default node for a "走代理" choice; see preferredNodeRef */
  const preferredRef = (preferred?: string | null) => preferredNodeRef(nodes.value, preferred)

  return { nodes, loaded, loading, error, load, ensure, upsert, remove, applyLatency, testing, testLatency, outboundOptions, sources, protocols, label, fastest, enabledCount, preferredRef }
})
