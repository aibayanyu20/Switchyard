<script setup lang="ts">
import type { Relay, ServerInboundResult } from '@/api/types'
import { ShareAltOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import RelayBadge from '@/components/nodes/RelayBadge.vue'
import LatencyBadge from '@/components/ui/LatencyBadge.vue'
import { useNodesStore } from '@/stores/nodes'
import { failureLabel, timeoutLike, udpOnlyHint } from '@/utils/servers'

/**
 * The exit protocols of a server and the node each one generated: 名称 / 协议 / 端口 / 延迟 / 分享.
 * v0.31 额外中转: under each protocol, its 「· 经 X」 nodes (latency from the node list; no share
 * button: their link would be the one of the node, direct to the exit).
 */
const props = withDefaults(defineProps<{
  server: Relay
  /** results of the last deploy (fresher delays than the node list) */
  results?: ServerInboundResult[]
  testing?: boolean
}>(), { results: () => [], testing: false })
const emit = defineEmits<{ share: [nodeId: number, name: string] }>()
const nodesStore = useNodesStore()

const baseRows = computed(() => (props.server.inbounds ?? []).map((ib) => {
  const r = props.results.find(x => x.key === ib.key)
  const node = ib.nodeId ? nodesStore.nodes.find(n => n.id === ib.nodeId) : undefined
  const ms = r ? r.delayMs : node?.latencyMs ?? ib.lastDelayMs
  const port = ib.publicPort || ib.port
  return {
    key: ib.key,
    label: ib.label,
    port,
    l4: ib.l4.map(x => x.toUpperCase()).join('+'),
    nodeId: ib.nodeId,
    nodeName: node?.name ?? ib.nodeName,
    ms,
    error: r?.error ?? '',
    l4List: ib.l4,
    vias: nodesStore.nodes
      .filter(n => n.viaTwin && n.serverId === props.server.id && n.serverInbound === ib.key)
      .sort((a, b) => a.id - b.id),
  }
}))

/** The UDP note only next to a protocol that works (with none, the cause is not UDP) and only on a timeout */
const rows = computed(() => {
  const anyOk = baseRows.value.some(x => x.nodeId && x.ms != null && x.ms >= 0)
  return baseRows.value.map(x => ({
    ...x,
    udpHint: udpOnlyHint(x.l4List, x.port, anyOk && !!x.nodeId && x.ms != null && x.ms < 0 && timeoutLike(x.error)),
  }))
})
</script>

<template>
  <ul class="sy-gn" aria-label="生成的节点">
    <li v-for="r in rows" :key="r.key" class="sy-gn-row">
      <div class="min-w-0 flex-1">
        <div class="sy-row min-w-0">
          <span class="text-body font-500 truncate">{{ r.nodeName || '（部署后生成节点）' }}</span>
        </div>
        <div class="text-caption text-sy-muted mono truncate">
          {{ r.label }} · {{ r.l4 }} {{ r.port || '自动' }}
        </div>
        <div v-if="r.error && r.ms !== null && r.ms < 0" class="text-caption text-sy-bad sy-break">
          {{ r.error }}
        </div>
        <div v-if="r.udpHint && !testing" class="text-caption text-sy-warn sy-break">
          {{ r.udpHint }}
        </div>
      </div>
      <LatencyBadge :ms="r.nodeId ? r.ms : null" :testing="testing" :fail-text="r.error ? failureLabel(r.error) : undefined" />
      <a-tooltip title="分享链接 / 二维码">
        <a-button type="text" size="small" :disabled="!r.nodeId" :aria-label="`分享 ${r.nodeName}`" @click="r.nodeId && emit('share', r.nodeId, r.nodeName)">
          <template #icon>
            <ShareAltOutlined />
          </template>
        </a-button>
      </a-tooltip>
      <ul v-if="r.vias.length" class="sy-gn-vias" :aria-label="`${r.label} 经额外中转的节点`">
        <li v-for="v in r.vias" :key="v.id" class="sy-gn-via">
          <div class="min-w-0 flex-1 sy-row gap-2">
            <span class="text-body-sm truncate" :class="{ 'text-sy-faint': !v.enabled }">{{ v.name }}</span>
            <RelayBadge :relay-id="v.relayId" server />
          </div>
          <!-- tested by the deploy (and on the 节点 page), not by this server's 检测; no share button: a share
               link has no room for the relay, it is the link of the node above (direct to the exit) -->
          <LatencyBadge :ms="v.latencyMs" />
        </li>
      </ul>
    </li>
  </ul>
</template>

<style scoped>
.sy-gn {
  margin: 0;
  padding: 0;
  list-style: none;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  overflow: hidden;
}
.sy-gn-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
  min-width: 0;
  padding: 10px 12px;
  border-top: 1px solid var(--sy-line);
}
.sy-gn-row:first-child { border-top: 0; }
.sy-gn-vias {
  flex-basis: 100%;
  margin: 0;
  padding: 0 0 0 14px;
  list-style: none;
  border-left: 2px solid var(--sy-line);
}
.sy-gn-via {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  padding: 4px 0;
}
</style>
