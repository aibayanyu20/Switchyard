<script setup lang="ts">
import type { NodesLive } from '@/api/types'
import { computed, onMounted } from 'vue'
import { RouterLink } from 'vue-router'
import LiveStale from '@/components/common/LiveStale.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useLiveTopic } from '@/composables/useLive'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { formatBytes, formatRate } from '@/utils/format'
import { refLabel, topLiveNodes } from '@/utils/traffic'

/**
 * v0.16 控制台 节点实时: the busiest exits right now (then by today's bytes), pushed with the
 * gateway total. 「短连接 / 未归属」 is traffic of connections that opened and closed between
 * two samples — kept apart instead of guessed onto a node.
 */
const props = withDefaults(defineProps<{ limit?: number }>(), { limit: 5 })
const { data, stale } = useLiveTopic<NodesLive>('nodes', { fast: true })
const nodesStore = useNodesStore()
const relaysStore = useRelaysStore()
onMounted(() => {
  void nodesStore.ensure()
  void relaysStore.ensure().catch(() => {})
})

const names = {
  node: (id: number) => nodesStore.nodes.find(n => n.id === id)?.name,
  relay: (id: number) => relaysStore.byId(id)?.name,
}
const rows = computed(() => topLiveNodes(data.value?.nodes, props.limit).map(r => ({
  ...r,
  name: refLabel(r.ref, names),
  live: r.connections > 0 || r.upRate > 0 || r.downRate > 0,
})))
const residual = computed(() => {
  const u = data.value?.unattributed
  if (!u)
    return null
  const today = (u.today?.up ?? 0) + (u.today?.down ?? 0)
  return u.upRate + u.downRate > 0 || today > 0 ? { ...u, todayTotal: today } : null
})
const empty = computed(() => !!data.value && !rows.value.length)
</script>

<template>
  <SectionCard title="节点实时">
    <template #extra>
      <LiveStale :show="stale" />
      <RouterLink :to="{ path: '/usage', query: { tab: 'nodes' } }" class="text-body-sm sy-ntt-more">
        查看全部节点流量 ›
      </RouterLink>
    </template>
    <div v-if="!data" class="text-body-sm text-sy-faint">
      —
    </div>
    <div v-else-if="!data.available" class="text-body-sm text-sy-muted">
      暂时拿不到节点流量：代理服务可能还没启动
    </div>
    <div v-else-if="empty" class="text-body-sm text-sy-muted">
      今天还没有流量经过节点
    </div>
    <table v-else class="sy-ntt" :class="{ 'sy-stale': stale }">
      <thead>
        <tr class="text-caption">
          <th scope="col">
            节点
          </th>
          <th scope="col" class="num">
            <span aria-hidden="true">↓</span>/s<span class="sr-only">下载速度</span>
          </th>
          <th scope="col" class="num">
            <span aria-hidden="true">↑</span>/s<span class="sr-only">上传速度</span>
          </th>
          <th scope="col" class="num">
            今日
          </th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="r in rows" :key="r.ref">
          <td>
            <div class="sy-ntt-name">
              <span class="sy-ntt-dot" :class="{ 'sy-ntt-dot--on': r.live }" aria-hidden="true" />
              <span class="truncate">{{ r.name }}</span>
            </div>
          </td>
          <td class="num mono sy-ntt-down">
            {{ formatRate(r.downRate) }}
          </td>
          <td class="num mono sy-ntt-up">
            {{ formatRate(r.upRate) }}
          </td>
          <td class="num mono">
            {{ formatBytes(r.today.up + r.today.down) }}
          </td>
        </tr>
        <tr v-if="residual" class="sy-ntt-residual">
          <td title="两次采样之间就结束的短连接，没法算到具体节点上">
            <div class="sy-ntt-name">
              <span class="sy-ntt-dot" aria-hidden="true" />
              <span class="truncate">短连接 / 未归属</span>
            </div>
          </td>
          <td class="num mono">
            {{ formatRate(residual.downRate) }}
          </td>
          <td class="num mono">
            {{ formatRate(residual.upRate) }}
          </td>
          <td class="num mono">
            {{ formatBytes(residual.todayTotal) }}
          </td>
        </tr>
      </tbody>
    </table>
  </SectionCard>
</template>

<style scoped>
.sy-ntt-more { color: var(--sy-muted); white-space: nowrap; }
.sy-ntt-more:hover { color: var(--sy-accent); }
.sy-ntt {
  width: 100%;
  border-collapse: collapse;
  table-layout: fixed;
}
.sy-ntt th {
  padding: 0 0 6px;
  font-weight: 400;
  color: var(--sy-faint);
  text-align: start;
}
.sy-ntt td {
  padding: 7px 0;
  border-top: 1px solid var(--sy-line);
  font-size: 13px;
  line-height: 20px;
}
.sy-ntt th:first-child, .sy-ntt td:first-child { width: auto; }
.sy-ntt .num {
  width: 84px;
  text-align: end;
  white-space: nowrap;
}
.sy-ntt-name {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.sy-ntt-dot {
  flex: none;
  width: 6px;
  height: 6px;
  border-radius: 999px;
  background: var(--sy-line-strong, var(--sy-faint));
}
.sy-ntt-dot--on { background: var(--sy-ok); }
.sy-ntt-down { color: var(--sy-down, var(--sy-accent)); }
.sy-ntt-up { color: var(--sy-up, var(--sy-signal)); }
.sy-ntt-residual td { color: var(--sy-muted); }
@media (max-width: 479px) {
  .sy-ntt .num { width: 70px; }
}
</style>
