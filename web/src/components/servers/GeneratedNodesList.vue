<script setup lang="ts">
import type { Relay, ServerInboundResult } from '@/api/types'
import { ShareAltOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import LatencyBadge from '@/components/ui/LatencyBadge.vue'
import { useNodesStore } from '@/stores/nodes'
import { failureLabel } from '@/utils/servers'

/** The exit protocols of a server and the node each one generated: 名称 / 协议 / 端口 / 延迟 / 分享. */
const props = withDefaults(defineProps<{
  server: Relay
  /** results of the last deploy (fresher delays than the node list) */
  results?: ServerInboundResult[]
  testing?: boolean
}>(), { results: () => [], testing: false })
const emit = defineEmits<{ share: [nodeId: number, name: string] }>()
const nodesStore = useNodesStore()

const rows = computed(() => (props.server.inbounds ?? []).map((ib) => {
  const r = props.results.find(x => x.key === ib.key)
  const node = ib.nodeId ? nodesStore.nodes.find(n => n.id === ib.nodeId) : undefined
  const ms = r ? r.delayMs : node?.latencyMs ?? ib.lastDelayMs
  return {
    key: ib.key,
    label: ib.label,
    port: ib.publicPort || ib.port,
    l4: ib.l4.map(x => x.toUpperCase()).join('+'),
    nodeId: ib.nodeId,
    nodeName: node?.name ?? ib.nodeName,
    ms,
    error: r?.error ?? '',
  }
}))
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
      </div>
      <LatencyBadge :ms="r.nodeId ? r.ms : null" :testing="testing" :fail-text="r.error ? failureLabel(r.error) : undefined" />
      <a-tooltip title="分享链接 / 二维码">
        <a-button type="text" size="small" :disabled="!r.nodeId" :aria-label="`分享 ${r.nodeName}`" @click="r.nodeId && emit('share', r.nodeId, r.nodeName)">
          <template #icon>
            <ShareAltOutlined />
          </template>
        </a-button>
      </a-tooltip>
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
  align-items: center;
  gap: 10px;
  min-width: 0;
  padding: 10px 12px;
  border-top: 1px solid var(--sy-line);
}
.sy-gn-row:first-child { border-top: 0; }
</style>
