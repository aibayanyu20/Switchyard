<script setup lang="ts">
import type { TableProps } from 'antdv-next'
import type { JobKind, Relay } from '@/api/types'
import type { ServerRowModel, SortKey } from '@/utils/probeDashboard'
import type { AlertActionKind, ServerAlert } from '@/utils/serverAlerts'
import { CalendarOutlined, CheckCircleFilled, CloseCircleFilled, EllipsisOutlined, ExclamationCircleFilled, MinusCircleOutlined, StarFilled, StarOutlined, SyncOutlined } from '@antdv-next/icons'
import { Tooltip } from 'antdv-next'
import { computed, h, onBeforeUnmount, onMounted, ref } from 'vue'
import { RouterLink } from 'vue-router'
import PingStrip from '@/components/servers/PingStrip.vue'
import ServerAlerts from '@/components/servers/ServerAlerts.vue'
import ServerJobLine from '@/components/servers/ServerJobLine.vue'
import { useNow } from '@/composables/useNow'
import { compareRows, expiryBox, loadText, quotaMeter, shortBytes, shortRate, uptimeText } from '@/utils/probeDashboard'
import { relayCardState } from '@/utils/relay'
import { serverDeployLabel, serverDetailLocation } from '@/utils/serverDetail'
import { cardAlerts } from '@/utils/serverAlerts'
import { formatMoney } from '@/utils/serverPrice'
import { canCheckServerSSH, statusSourceHint } from '@/utils/serverStatus'
import { hasRelayRole, isExitServer, serverDisplayAddress, serverRoleChip } from '@/utils/servers'

/**
 * v0.31 我的服务器 as a table: one dense row per server with the card's numbers, sortable (rows
 * without data always last). Same actions as the card; 「查看进度」 sits under the name, the
 * messages (部署失败, 离线, 采集失败…) behind the same flashing icon as on the card.
 * The columns fit a 1440 px window without sideways scrolling; below 1280 px of content width the
 * 实时 column goes (the card and the tiles still show it).
 */
const props = defineProps<{
  rows: ServerRowModel[]
  testing: Set<number>
  sshChecking: Set<number>
  /** v0.33: servers with a 「立即测」 request out */
  pinging?: Set<number>
}>()
const selected = defineModel<number[]>('selected', { required: true })
const emit = defineEmits<{
  test: [r: Relay]
  sshCheck: [r: Relay]
  deploy: [r: Relay]
  protocols: [r: Relay]
  detail: [r: Relay]
  info: [r: Relay]
  share: [r: Relay]
  nodes: [r: Relay]
  edit: [r: Relay]
  uninstall: [r: Relay]
  remove: [r: Relay]
  adopt: [r: Relay]
  job: [r: Relay, jobId: string, kind: JobKind]
  favorite: [r: Relay]
  /** v0.33 「立即测」: one extra latency round now */
  ping: [r: Relay]
}>()

const sorter = (key: SortKey) => (a: ServerRowModel, b: ServerRowModel, order?: 'ascend' | 'descend' | null) => compareRows(a, b, key, order)

// 剩余价值 sorts by currency, then amount: say so on the header (the sorter's own tooltip is off)
// (rendered by the table: inline style, the scoped CSS does not reach it)
const valueTitle = () => h(Tooltip, { title: '按币种分组排序，不换汇' }, {
  default: () => h('span', { style: 'text-decoration: underline dotted var(--sy-faint); text-underline-offset: 3px; cursor: help;' }, '剩余价值'),
})
type Column = NonNullable<TableProps<ServerRowModel>['columns']>[number] & { key: string, width: number }
const ALL_COLUMNS: Column[] = [
  // r14: 210 = an IPv4 address with its port + 「出口+中转」 under the name, uncut (the 20 px come
  // from the meters, 48 px bars in 68, and 本期流量, 「916.9 GB / 1.6 TB」 in 122)
  { title: '服务器', key: 'name', width: 210, fixed: 'left', sorter: sorter('name') },
  { title: '状态', key: 'state', width: 110, sorter: sorter('state') },
  { title: 'CPU', key: 'cpu', width: 68, sorter: sorter('cpu') },
  { title: '内存', key: 'mem', width: 68, sorter: sorter('mem') },
  { title: '硬盘', key: 'disk', width: 68, sorter: sorter('disk') },
  { title: '本期流量', key: 'quota', width: 122, sorter: sorter('quota') },
  { title: '实时', key: 'rate', width: 104, sorter: sorter('rate') },
  // v0.33: the newest 12 slots + the numbers + the 「立即测」 icon
  { title: '从家里延迟', key: 'ping', width: 170, sorter: sorter('ping') },
  { title: '到期', key: 'days', width: 84, sorter: sorter('days') },
  { title: valueTitle, key: 'value', width: 96, sorter: sorter('value'), showSorterTooltip: false },
  // 「继续部署」 + ⋯ on one line (the 24 px come from the three 48 px meters' columns)
  { title: '操作', key: 'actions', width: 124, fixed: 'right', align: 'right' },
]
/** the checkbox column */
const SELECT_WIDTH = 40
/** content width below which 实时 is dropped */
const RATE_MIN = 1280

// the table's own width (not the window: the sider and the page width decide it)
const wrap = ref<HTMLElement | null>(null)
const width = ref(0)
let observer: ResizeObserver | undefined
onMounted(() => {
  if (!wrap.value)
    return
  width.value = wrap.value.clientWidth
  if (typeof ResizeObserver !== 'undefined') {
    observer = new ResizeObserver(([e]) => { width.value = e?.contentRect.width ?? width.value })
    observer.observe(wrap.value)
  }
})
onBeforeUnmount(() => observer?.disconnect())

const columns = computed(() => ALL_COLUMNS.filter(c => c.key !== 'rate' || !width.value || width.value >= RATE_MIN))
/** the sum of the column widths: sideways scrolling only when even that does not fit */
const scrollX = computed(() => columns.value.reduce((n, c) => n + c.width, SELECT_WIDTH))

const rowSelection = computed<TableProps<ServerRowModel>['rowSelection']>(() => ({
  selectedRowKeys: selected.value,
  onChange: (keys) => { selected.value = keys.map(Number) },
  columnWidth: SELECT_WIDTH,
}))

const STATE = {
  online: { icon: CheckCircleFilled, cls: 'sy-st-s-ok' },
  connecting: { icon: SyncOutlined, cls: 'sy-st-s-wait' },
  offline: { icon: CloseCircleFilled, cls: 'sy-st-s-bad' },
  none: { icon: MinusCircleOutlined, cls: 'sy-st-s-none' },
} as const

function stateOf(r: ServerRowModel) {
  const k = r.badge ?? 'none'
  const text = k === 'online' ? (r.live ? uptimeText(r.live.uptime) : '在线') : k === 'connecting' ? '连接中' : k === 'offline' ? '离线' : '无实时数据'
  return { ...STATE[k], text, title: r.probe.kind === 'none' ? r.probe.text : r.probe.kind === 'waiting' ? (r.probe.error || '尚未收到状态上报') : r.probe.error || '' }
}

/** v0.33 the state cell's second line when the deploy state has nothing to say: 「上报 · 3 秒前」 */
const clock = useNow(2000)
function sourceOf(r: ServerRowModel) {
  return statusSourceHint(r.live, clock.value)
}

function bar(r: ServerRowModel, k: 'cpu' | 'mem' | 'disk') {
  if (r.probe.kind !== 'data')
    return null
  const b = r.probe[k]
  const live = r.live
  const title = !live ? '' : k === 'cpu' ? `负载 ${loadText(live)}` : k === 'mem' ? `${shortBytes(live.memUsed)} / ${shortBytes(live.memTotal)}` : `${shortBytes(live.diskUsed)} / ${shortBytes(live.diskTotal)}`
  return { ...b, title, dim: !r.probe.online }
}

function rateOf(r: ServerRowModel) {
  if (r.probe.kind !== 'data' || !r.probe.online || !r.live)
    return null
  return { up: shortRate(r.live.txRate), down: shortRate(r.live.rxRate) }
}

function moneyOf(r: ServerRowModel): string {
  const v = r.remaining
  return v && !('skip' in v) ? formatMoney(v.currency, v.amount) : '—'
}

/** the card's messages (本期流量 only for exits, as on the card) */
function alertsOf(r: ServerRowModel): ServerAlert[] {
  return cardAlerts({ ...r, usage: isExitServer(r.server) ? r.usage : undefined })
}
function onAlert(r: ServerRowModel, kind: AlertActionKind) {
  ;(emit as (e: AlertActionKind, s: Relay) => void)(kind, r.server)
}

function menuFor(r: ServerRowModel) {
  const s = r.server
  const busy = !!s.activeJobId
  const deployed = !!s.deployedAt
  const exit = isExitServer(s)
  return [
    { key: 'detail', label: '详情' },
    { key: 'protocols', label: exit ? '修改协议' : '添加出口协议', disabled: busy },
    { key: 'test', label: '检测', disabled: props.testing.has(s.id) || !deployed || busy },
    { key: 'sshCheck', label: props.sshChecking.has(s.id) ? 'SSH 检测中…' : 'SSH 检测', disabled: props.sshChecking.has(s.id) || !canCheckServerSSH(s) },
    ...(exit ? [{ key: 'share', label: '分享', disabled: !deployed }] : []),
    { type: 'divider' as const },
    { key: 'adopt', label: '接管旧安装', disabled: busy },
    { key: 'edit', label: '编辑登录信息', disabled: busy },
    ...(hasRelayRole(s) ? [{ key: 'nodes', label: '选择经由它的节点' }] : []),
    { key: 'uninstall', label: '卸载服务', disabled: busy || !deployed },
    { type: 'divider' as const },
    { key: 'remove', label: '删除', danger: true, disabled: busy },
  ]
}

type MenuKey = 'detail' | 'protocols' | 'test' | 'sshCheck' | 'share' | 'adopt' | 'edit' | 'nodes' | 'uninstall' | 'remove'
function onMenu(r: ServerRowModel, key: string | number) {
  const k = String(key) as MenuKey
  // each key is an emit of the same name with the server
  ;(emit as (e: MenuKey, s: Relay) => void)(k, r.server)
}
</script>

<template>
  <div ref="wrap" class="sy-st-wrap">
    <a-table
      :columns="columns"
      :data-source="rows"
      :row-key="(r: ServerRowModel) => r.server.id"
      :row-selection="rowSelection"
      :row-class-name="(r: ServerRowModel) => (r.server.enabled ? '' : 'sy-st-muted')"
      :pagination="false"
      :scroll="{ x: scrollX }"
      size="small"
      class="sy-st"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'name'">
          <div class="sy-st-name">
            <span class="sy-st-dot" :class="`sy-st-dot-${record.badge ?? 'none'}`" aria-hidden="true" />
            <RouterLink :to="serverDetailLocation(record.server.id)" class="sy-st-link truncate" :title="record.server.name">
              {{ record.server.name }}
            </RouterLink>
            <ServerAlerts :server-id="record.server.id" :alerts="alertsOf(record)" :busy="!!record.server.activeJobId" :testing="testing.has(record.server.id)" @action="(k: AlertActionKind) => onAlert(record, k)" />
            <a-button
              type="text"
              size="small"
              class="sy-st-star"
              :class="{ 'sy-st-star-on': record.fav }"
              :aria-pressed="record.fav"
              :aria-label="`收藏 ${record.server.name}`"
              :title="record.fav ? '取消收藏' : '收藏（只存在这个浏览器里）'"
              @click="emit('favorite', record.server)"
            >
              <template #icon>
                <StarFilled v-if="record.fav" />
                <StarOutlined v-else />
              </template>
            </a-button>
          </div>
          <!-- one 20px line under the name: the job line while there is one, else address + role
               (every row is the same two lines, whatever the state) -->
          <div class="sy-st-sub">
            <ServerJobLine :server="record.server" plain compact @open="(id, k) => emit('job', record.server, id, k)" />
            <div class="sy-st-addr">
              <span class="text-caption text-sy-faint mono truncate" :title="serverDisplayAddress(record.server)">{{ serverDisplayAddress(record.server) }}</span>
              <!-- the role only (「出口」, 「出口+中转」; the protocol count in the title): the role keeps its width, the address gives way -->
              <span class="sy-chip sy-chip-accent sy-st-role" :title="serverRoleChip(record.server)">{{ serverRoleChip(record.server).split(' · ')[0] }}</span>
            </div>
          </div>
        </template>
        <template v-else-if="column.key === 'state'">
          <span class="sy-st-state" :class="stateOf(record).cls" :title="stateOf(record).title">
            <component :is="stateOf(record).icon" aria-hidden="true" />
            {{ stateOf(record).text }}
          </span>
          <div v-if="relayCardState(record.server).status !== 'ok'" class="text-caption text-sy-muted">
            {{ relayCardState(record.server).pill }}
          </div>
          <div v-else-if="sourceOf(record)" class="sy-st-src text-caption text-sy-faint sy-num" :title="sourceOf(record)!.title">
            <span class="sr-only">状态来源：{{ sourceOf(record)!.text }}</span><span aria-hidden="true">{{ sourceOf(record)!.short }}</span>
          </div>
        </template>
        <template v-else-if="column.key === 'cpu' || column.key === 'mem' || column.key === 'disk'">
          <div v-if="bar(record, column.key)" class="sy-st-meter" :class="{ 'sy-st-dim': bar(record, column.key)!.dim }" :title="bar(record, column.key)!.title">
            <span class="sy-num sy-st-pct">
              <ExclamationCircleFilled v-if="bar(record, column.key)!.level === 'warn'" class="sy-st-i-warn" aria-label="偏高" />
              <CloseCircleFilled v-else-if="bar(record, column.key)!.level === 'bad'" class="sy-st-i-bad" aria-label="过高" />
              {{ bar(record, column.key)!.text }}
            </span>
            <span class="sy-st-bar"><span :class="`sy-st-fill sy-st-${bar(record, column.key)!.level}`" :style="{ width: `${bar(record, column.key)!.pct}%` }" /></span>
          </div>
          <span v-else class="text-sy-faint">—</span>
        </template>
        <template v-else-if="column.key === 'quota'">
          <template v-if="quotaMeter(record.usage)">
            <div class="sy-num sy-st-small sy-st-quota" :class="quotaMeter(record.usage)!.kind === 'off' ? 'text-sy-faint' : ''" :title="quotaMeter(record.usage)!.caption">
              {{ quotaMeter(record.usage)!.caption }}
            </div>
            <span v-if="quotaMeter(record.usage)!.kind === 'quota'" class="sy-st-bar sy-st-bar-wide"><span :class="`sy-st-fill sy-st-${quotaMeter(record.usage)!.level}`" :style="{ width: `${quotaMeter(record.usage)!.pct}%` }" /></span>
          </template>
          <span v-else class="text-sy-faint">—</span>
        </template>
        <template v-else-if="column.key === 'rate'">
          <div v-if="rateOf(record)" class="sy-num sy-st-small">
            <div><span class="sy-st-up" aria-hidden="true">↑</span><span class="sr-only">上传</span> {{ rateOf(record)!.up }}</div>
            <div><span class="sy-st-down" aria-hidden="true">↓</span><span class="sr-only">下载</span> {{ rateOf(record)!.down }}</div>
          </div>
          <span v-else class="text-sy-faint">—</span>
        </template>
        <template v-else-if="column.key === 'ping'">
          <PingStrip v-if="record.ping" :ping="record.ping" compact :slots="12" :runnable="record.server.enabled" :probing="!!pinging?.has(record.server.id)" @probe="emit('ping', record.server)" />
          <span v-else class="text-sy-faint">—</span>
        </template>
        <template v-else-if="column.key === 'days'">
          <span
            v-if="record.daysLeft !== null"
            class="sy-num sy-st-small sy-st-days"
            :class="[`sy-st-t-${expiryBox(record.daysLeft, !!record.server.info?.autoRenew).tone}`, { 'sy-st-t-soon': expiryBox(record.daysLeft, !!record.server.info?.autoRenew).tone === 'plain' && record.daysLeft <= 30 }]"
            :title="[expiryBox(record.daysLeft, !!record.server.info?.autoRenew).long, record.server.info?.expiresAt ? `到期 ${record.server.info.expiresAt}` : ''].filter(Boolean).join(' · ')"
          >
            <CloseCircleFilled v-if="expiryBox(record.daysLeft, !!record.server.info?.autoRenew).tone === 'bad'" aria-hidden="true" />
            <ExclamationCircleFilled v-else-if="expiryBox(record.daysLeft, !!record.server.info?.autoRenew).tone === 'warn'" aria-hidden="true" />
            <CalendarOutlined v-else-if="record.daysLeft <= 30" aria-hidden="true" />
            {{ expiryBox(record.daysLeft, !!record.server.info?.autoRenew).text }}
          </span>
          <span v-else class="text-sy-faint">—</span>
        </template>
        <template v-else-if="column.key === 'value'">
          <span class="sy-num sy-st-small" :class="moneyOf(record) === '—' ? 'text-sy-faint' : ''">{{ moneyOf(record) }}</span>
        </template>
        <template v-else-if="column.key === 'actions'">
          <div class="sy-st-acts">
            <a-button type="link" size="small" class="px-0!" :disabled="!!record.server.activeJobId" @click="emit('deploy', record.server)">
              {{ serverDeployLabel(record.server) }}
            </a-button>
            <a-dropdown :menu="{ items: menuFor(record), onClick: ({ key }: { key: string | number }) => onMenu(record, key) }" :trigger="['click']" placement="bottomRight">
              <a-button type="text" size="small" aria-label="更多操作">
                <template #icon>
                  <EllipsisOutlined />
                </template>
              </a-button>
            </a-dropdown>
          </div>
        </template>
      </template>
    </a-table>
  </div>
</template>

<style scoped>
.sy-st-src {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sy-st-wrap { min-width: 0; }
.sy-st :deep(.sy-st-muted) > td { opacity: .6; }
.sy-st-small.sy-st-quota { white-space: normal; }
.sy-st-name {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  height: 24px;
}
.sy-st-link {
  min-width: 0;
  font-weight: 600;
  color: var(--sy-fg);
}
.sy-st-link:hover { color: var(--sy-accent); }
.sy-st-dot {
  flex: none;
  width: 8px;
  height: 8px;
  border-radius: 50%;
}
.sy-st-dot-online { background: var(--sy-ok); }
.sy-st-dot-connecting { background: var(--sy-signal); }
.sy-st-dot-offline { background: var(--sy-bad); }
.sy-st-dot-none { border: 1.5px solid var(--sy-line-strong); }
.sy-st-star { flex: none; color: var(--sy-faint); }
.sy-st-star-on,
.sy-st-star-on:hover { color: var(--sy-warn) !important; }
.sy-st-name > .sy-st-star.ant-btn {
  width: 24px;
  min-width: 24px;
  height: 24px;
}
.sy-st-sub {
  height: 20px;
  min-width: 0;
  overflow: hidden;
}
.sy-st-sub > :deep(.sy-jl) + .sy-st-addr { display: none; }
.sy-st-addr {
  display: flex;
  align-items: center;
  gap: 4px;
  height: 20px;
  min-width: 0;
}
/* the address gives way (「…」, the full one in its title); the role chip never shrinks */
.sy-st-addr > .mono { flex: 0 1 auto; min-width: 0; }
.sy-st-role {
  flex: none;
  line-height: 18px;
}
.sy-st-state {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  white-space: nowrap;
  color: var(--sy-fg);
}
.sy-st-s-ok :deep(.anticon) { color: var(--sy-ok); }
.sy-st-s-wait :deep(.anticon) { color: var(--sy-signal); }
.sy-st-s-bad :deep(.anticon) { color: var(--sy-bad); }
.sy-st-s-none { color: var(--sy-faint); }
.sy-st-meter {
  display: flex;
  flex-direction: column;
  gap: 3px;
}
.sy-st-pct {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-fg);
}
.sy-st-pct :deep(.anticon) { font-size: 11px; }
.sy-st-i-warn { color: var(--sy-warn); }
.sy-st-i-bad { color: var(--sy-bad); }
.sy-st-bar {
  display: block;
  width: 48px;
  height: 4px;
  border-radius: 2px;
  background: var(--sy-line);
  overflow: hidden;
}
.sy-st-bar-wide { width: 100%; margin-top: 3px; }
.sy-st-fill {
  display: block;
  height: 100%;
  border-radius: 2px;
}
.sy-st-fill.sy-st-ok { background: var(--sy-ok); }
.sy-st-fill.sy-st-warn { background: var(--sy-warn); }
.sy-st-fill.sy-st-bad { background: var(--sy-bad); }
.sy-st-dim .sy-st-fill { opacity: .5; }
.sy-st-dim .sy-st-pct { color: var(--sy-muted); }
.sy-st-small {
  font-size: 12px;
  line-height: 18px;
  white-space: nowrap;
}
.sy-st-up { color: var(--sy-up); }
.sy-st-down { color: var(--sy-down); }
.sy-st-days {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}
.sy-st-t-bad { color: var(--sy-bad); }
/* amber text is below AA on the light theme: the icon carries the colour, the text is bold */
.sy-st-t-warn { font-weight: 600; color: var(--sy-fg); }
.sy-st-t-warn :deep(.anticon),
.sy-st-t-soon :deep(.anticon) { color: var(--sy-warn); }
.sy-st-acts {
  display: inline-flex;
  align-items: center;
  justify-content: flex-end;
  gap: 4px;
  white-space: nowrap;
}
</style>
