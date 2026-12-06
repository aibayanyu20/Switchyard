<script setup lang="ts">
import type { TableProps } from 'antdv-next'
import type { Component } from 'vue'
import type { NodeChip, NodeGroup, NodeSourceKind } from './nodeUtils'
import type { Node, NodeLiveStat } from '@/api/types'
import { BranchesOutlined, CloudDownloadOutlined, CloudServerOutlined, DeleteOutlined, EditOutlined, ExclamationCircleFilled, LinkOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import LatencyBadge from '@/components/ui/LatencyBadge.vue'
import { useRelaysStore } from '@/stores/relays'
import { relativeTime, selectAllState, toggleIds } from '@/utils/cards'
import { confirm } from '@/utils/feedback'
import { formatBytes, formatRate, formatTime, hostPort } from '@/utils/format'
import { relayStatusMeta } from '@/utils/relay'
import { nodeRef, todayTotal } from '@/utils/traffic'
import NodeTags from './NodeTags.vue'
import { nodeMetaParts, nodeSourceKind, routeChip, SOURCE_KIND_TIP, sourceLabel, stateChips } from './nodeUtils'

/**
 * The nodes as a table. Rows are one fixed shape: the full name (one line) over one 20px line of
 * the same state / route chips as the tiles plus 「N 台在用」 or 「测于 …」; the same colour rules as
 * the tiles (protocol chips neutral, colour only for the route and problems).
 */
const props = defineProps<{
  nodes: Node[]
  loading: boolean
  busyId: number | null
  testing: Set<number>
  advanced?: boolean
  groups?: NodeGroup<Node>[]
  /** v0.16 live per-node stats (ref → stat), pushed */
  live?: Record<string, NodeLiveStat> | null
  /** who uses each node (devices, rules) */
  usage?: Map<number, string[]>
  /** re-render tick for relative times */
  now?: number
}>()
const liveOf = (n: Node) => props.live?.[nodeRef(n.id)]
const selected = defineModel<number[]>('selected', { required: true })
const emit = defineEmits<{
  edit: [node: Node]
  remove: [node: Node]
  toggle: [node: Node, enabled: boolean]
  rules: [node: Node]
}>()

const relays = useRelaysStore()
function latencyTip(n: Node): string {
  const at = n.latencyAt ? `测于 ${formatTime(n.latencyAt)}` : '未测速'
  return n.relayId && n.latencyAt ? `${at}（经中转机 ${relays.byId(n.relayId)?.name ?? `#${n.relayId}`} 测得）` : at
}

/** the sub line's chips: the tile's state chips (已从订阅移除 / 已停用) and the route */
function rowChips(n: Node): NodeChip[] {
  const r = n.relayId ? relays.byId(n.relayId) : undefined
  return stateChips(n, routeChip(n, r, relays.loaded, r ? relayStatusMeta(r.status).label : ''))
}
const CHIP_CLS: Record<NodeChip['tone'], string> = {
  neutral: '',
  plain: 'sy-chip-plain',
  accent: 'sy-chip-accent',
  warn: 'nt-tb-warn',
  bad: 'nt-tb-bad',
}
function metaText(n: Node): string {
  const who = props.usage?.get(n.id) ?? []
  return nodeMetaParts(who.length, null, n.latencyAt ? relativeTime(n.latencyAt, props.now ?? Date.now()) : '').map(p => p.text).join(' · ')
}
function metaTip(n: Node): string | undefined {
  const who = props.usage?.get(n.id) ?? []
  return who.length ? `谁在用：${who.join('、')}` : undefined
}

const SOURCE_ICON: Record<NodeSourceKind, Component> = {
  server: CloudServerOutlined,
  external: CloudDownloadOutlined,
  manual: EditOutlined,
  import: LinkOutlined,
}
function sourceLink(n: Node) {
  if (n.serverId)
    return { name: 'servers' }
  if (n.extSubId)
    return { name: 'subscriptions', query: { tab: 'external', ext: String(n.extSubId) } }
  return null
}

const columns: TableProps<Node>['columns'] = [
  { title: '名称', key: 'name', sorter: (a, b) => a.name.localeCompare(b.name, 'zh-CN') },
  // 「vmess ws TLS」 with the cell padding: 136 let the last chip touch the 服务器 column
  { title: '协议', key: 'protocol', width: 164 },
  { title: '服务器', key: 'server', width: 170 },
  { title: '来源', key: 'source', width: 120 },
  {
    title: '延迟',
    key: 'latency',
    width: 96,
    sorter: (a, b) => lat(a) - lat(b),
  },
  {
    title: '实时 / 今日',
    key: 'traffic',
    width: 150,
    align: 'right',
    sorter: (a, b) => todayTotal(liveOf(a)) - todayTotal(liveOf(b)),
  },
  { title: '启用', key: 'enabled', width: 64 },
  { title: '', key: 'actions', width: 124, align: 'right' },
]

function lat(n: Node): number {
  if (n.latencyMs === null)
    return Number.MAX_SAFE_INTEGER
  return n.latencyMs < 0 ? Number.MAX_SAFE_INTEGER - 1 : n.latencyMs
}

async function askRemove(n: Node) {
  if (await confirm({ title: `删除节点「${n.name}」？`, content: '删除后不能恢复。', okText: '删除', danger: true }))
    emit('remove', n)
}

const rowSelection = computed<TableProps<Node>['rowSelection']>(() => ({
  selectedRowKeys: selected.value,
  onChange: (keys) => { selected.value = keys.map(Number) },
  // 按分组勾选: the header checkbox menu toggles a whole group (only with 2+ groups)
  selections: (props.groups?.length ?? 0) > 1
    ? props.groups!.map((g) => {
        const ids = g.nodes.map(n => n.id)
        const all = selectAllState(ids, selected.value).checked
        return {
          key: `group:${g.source}`,
          text: `${all ? '取消选择' : '选择'}「${g.label}」（${ids.length} 个）`,
          onSelect: () => { selected.value = toggleIds(selected.value, ids, !all) },
        }
      })
    : undefined,
}))
</script>

<template>
  <a-table
    class="nt-tb"
    :columns="columns"
    :data-source="nodes"
    :loading="loading"
    row-key="id"
    :row-selection="rowSelection"
    :pagination="{ defaultPageSize: 50, showSizeChanger: true, hideOnSinglePage: true }"
    :scroll="{ x: 1100 }"
    size="small"
    sticky
  >
    <template #bodyCell="{ column, record }">
      <template v-if="column.key === 'name'">
        <div class="nt-tb-name">
          <span class="truncate" :class="{ 'nt-tb-off': !record.enabled }" :title="record.name">{{ record.name }}</span>
        </div>
        <div class="nt-tb-sub">
          <span v-for="c in rowChips(record)" :key="c.key" class="sy-chip nt-tb-chip" :class="CHIP_CLS[c.tone]" :title="c.title">
            <ExclamationCircleFilled v-if="c.tone === 'warn' || c.tone === 'bad'" class="nt-tb-i" aria-hidden="true" />{{ c.text }}
          </span>
          <span class="nt-tb-meta sy-num" :title="metaTip(record)">{{ metaText(record) }}</span>
        </div>
      </template>
      <template v-else-if="column.key === 'protocol'">
        <NodeTags :node="record" class="flex-nowrap!" />
      </template>
      <template v-else-if="column.key === 'server'">
        <span class="nt-tb-addr sy-num" :title="hostPort(record.server, record.port)">{{ hostPort(record.server, record.port) }}</span>
      </template>
      <template v-else-if="column.key === 'source'">
        <component
          :is="sourceLink(record) ? RouterLink : 'span'"
          :to="sourceLink(record) ?? undefined"
          class="nt-tb-src"
          :title="`${SOURCE_KIND_TIP[nodeSourceKind(record)]}：${sourceLabel(record.source)}`"
        >
          <component :is="SOURCE_ICON[nodeSourceKind(record)]" class="nt-tb-src-i" aria-hidden="true" />
          <span class="truncate">{{ sourceLabel(record.source) }}</span>
        </component>
      </template>
      <template v-else-if="column.key === 'latency'">
        <span v-if="!record.enabled" class="nt-tb-dash" title="节点已停用">—<span class="sr-only">已停用</span></span>
        <a-tooltip v-else :title="latencyTip(record)">
          <span><LatencyBadge :ms="record.latencyMs" :testing="testing.has(record.id)" /></span>
        </a-tooltip>
      </template>
      <template v-else-if="column.key === 'traffic'">
        <div v-if="liveOf(record) && (todayTotal(liveOf(record)) || liveOf(record)!.downRate || liveOf(record)!.upRate)" class="sy-num nt-tb-traffic">
          <div v-if="liveOf(record)!.downRate || liveOf(record)!.upRate">
            <span v-if="liveOf(record)!.downRate"><span class="nt-tb-down" aria-hidden="true">↓</span><span class="sr-only">下载</span>{{ formatRate(liveOf(record)!.downRate) }}</span>
            <span v-if="liveOf(record)!.upRate"> <span class="nt-tb-up" aria-hidden="true">↑</span><span class="sr-only">上传</span>{{ formatRate(liveOf(record)!.upRate) }}</span>
          </div>
          <div class="text-sy-faint">
            今日 {{ formatBytes(todayTotal(liveOf(record))) }}
          </div>
        </div>
        <span v-else class="nt-tb-dash">—</span>
      </template>
      <template v-else-if="column.key === 'enabled'">
        <a-switch size="small" :checked="record.enabled" :loading="busyId === record.id" :aria-label="`启用 ${record.name}`" @change="(v: unknown) => emit('toggle', record, !!v)" />
      </template>
      <template v-else-if="column.key === 'actions'">
        <span class="nt-tb-acts">
          <a-tooltip v-if="advanced || record.rules?.length" :title="record.rules?.length ? `本节点专属规则（${record.rules.length} 条）` : '本节点专属规则（高级）'">
            <a-button type="text" size="small" aria-label="本节点专属规则" @click="emit('rules', record)">
              <template #icon>
                <BranchesOutlined />
              </template>
              <span v-if="record.rules?.length" class="text-caption">{{ record.rules.length }}</span>
            </a-button>
          </a-tooltip>
          <a-tooltip title="编辑">
            <a-button type="text" size="small" aria-label="编辑" @click="emit('edit', record)">
              <template #icon>
                <EditOutlined />
              </template>
            </a-button>
          </a-tooltip>
          <a-tooltip :title="record.directTwin ? '直连节点：到服务器详情关掉「同时保留直连节点」' : record.viaTwin ? '经额外中转的节点：到服务器详情里去掉这条中转' : record.serverId ? '由「我的服务器」生成：请到服务器里移除对应协议' : record.extSubId ? '由外部订阅管理：订阅里去掉后会自动删除' : '删除'">
            <a-button type="text" danger size="small" aria-label="删除" :disabled="!!record.serverId || !!record.extSubId" @click="askRemove(record)">
              <template #icon>
                <DeleteOutlined />
              </template>
            </a-button>
          </a-tooltip>
        </span>
      </template>
    </template>
  </a-table>
</template>

<style scoped>
/* name 22 + one 20px line: every row the same height whatever the state */
.nt-tb-name {
  display: flex;
  align-items: center;
  min-width: 0;
  height: 22px;
  font-weight: 500;
  color: var(--sy-fg);
}
.nt-tb-off { color: var(--sy-muted); }
.nt-tb-sub {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  height: 20px;
  overflow: hidden;
  white-space: nowrap;
}
.nt-tb-chip { flex: none; max-width: 160px; line-height: 18px; padding: 0 6px; }
.nt-tb-chip.sy-chip-plain { line-height: 16px; }
.nt-tb-warn { background: var(--sy-warn-soft); color: var(--sy-fg); }
.nt-tb-bad { background: var(--sy-bad-soft); color: var(--sy-fg); }
.nt-tb-warn .nt-tb-i { color: var(--sy-warn); }
.nt-tb-bad .nt-tb-i { color: var(--sy-bad); }
.nt-tb-i { font-size: 12px; }
.nt-tb-meta {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  font-size: 12px;
  color: var(--sy-faint);
}
.nt-tb-addr {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 13px;
  color: var(--sy-muted);
}
.nt-tb-src {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  min-width: 0;
  color: var(--sy-muted);
  text-decoration: none;
}
a.nt-tb-src:hover { color: var(--sy-accent); }
.nt-tb-src-i { flex: none; color: var(--sy-faint); }
.nt-tb-dash { color: var(--sy-faint); }
/* light theme: LatencyBadge's amber / green on white is under 4.5:1; a step darker here (same hue) */
:root[data-theme='light'] .nt-tb :deep(.sy-lat.sy-tone-ok),
:root[data-theme='light'] .nt-tb :deep(.sy-lat.sy-tone-warn),
:root[data-theme='light'] .nt-tb :deep(.sy-lat.sy-tone-bad) { color: color-mix(in srgb, var(--tone) 80%, var(--sy-fg)); }
.nt-tb-traffic { font-size: 12px; line-height: 18px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; color: var(--sy-muted); }
.nt-tb-traffic > div { overflow: hidden; text-overflow: ellipsis; }
/* rules · edit · delete stay on one line (the rules count included) */
.nt-tb-acts { display: inline-flex; flex-wrap: nowrap; align-items: center; white-space: nowrap; }
.nt-tb-down { color: var(--sy-down); margin-inline-end: 2px; }
.nt-tb-up { color: var(--sy-up); margin-inline-end: 2px; }
:root[data-theme='light'] .nt-tb-up { color: color-mix(in srgb, var(--sy-up) 80%, var(--sy-fg)); }
</style>
