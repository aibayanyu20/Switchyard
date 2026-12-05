<script setup lang="ts">
import type { Relay, ServerLiveStatus, UsageServerRow } from '@/api/types'
import { CloudServerOutlined, EllipsisOutlined } from '@antdv-next/icons'
import { computed, toRef } from 'vue'
import { RouterLink } from 'vue-router'
import ResourceCard from '@/components/common/ResourceCard.vue'
import DeployProgress from '@/components/relays/DeployProgress.vue'
import ServerStatusBlock from '@/components/servers/ServerStatusBlock.vue'
import LatencyBadge from '@/components/ui/LatencyBadge.vue'
import { useNow } from '@/composables/useNow'
import { useRelayJob } from '@/composables/useRelayJob'
import { useNodesStore } from '@/stores/nodes'
import { relativeTime } from '@/utils/cards'
import { formatBytes, formatTime } from '@/utils/format'
import { relayCardState } from '@/utils/relay'
import { serverDeployLabel } from '@/utils/serverDetail'
import { probeBadge, probeState } from '@/utils/serverStatus'
import { expiryBadge } from '@/utils/serverInfo'
import { hasRelayRole, isExitServer, serverDisplayAddress, serverRoleChips } from '@/utils/servers'
import { levelTone, modeSuffix, quotaLevelFor, warnPercentsOf } from '@/utils/traffic'

/** One of 我的服务器: role chips (出口 · N 个协议 / 中转), status, per-protocol delay, 有改动未部署. */
const props = defineProps<{
  server: Relay
  testing: boolean
  now: number
  /** v0.10 用量: this server's row of GET /api/usage/servers (absent = not loaded) */
  usage?: UsageServerRow
  /** 实时状态: this server's entry of GET /api/servers/status (absent = no live data can exist) */
  live?: ServerLiveStatus
  /** Date.now() when `live` arrived (the uptime ticks on from there) */
  liveAt?: number
}>()
const selected = defineModel<boolean>('selected', { default: false })
const emit = defineEmits<{
  test: []
  deploy: []
  protocols: []
  detail: []
  /** v0.11: open the 购买与到期 tab */
  info: []
  share: []
  nodes: []
  edit: []
  uninstall: []
  remove: []
  adopt: []
}>()

const nodesStore = useNodesStore()
const state = computed(() => relayCardState(props.server))
const exit = computed(() => isExitServer(props.server))
const relayRole = computed(() => hasRelayRole(props.server))
const chips = computed(() => serverRoleChips(props.server))
/** v0.11: 「N 天后到期」 from the server's own notes */
const expiry = computed(() => expiryBadge(props.server.info))
const deployed = computed(() => !!props.server.deployedAt)
const checked = computed(() => (deployed.value ? relativeTime(props.server.lastCheckAt, props.now) : ''))
const { job, cancel } = useRelayJob(toRef(() => props.server.activeJobId))
const busy = computed(() => !!props.server.activeJobId)
const pending = computed(() => !!props.server.pendingDeploy && deployed.value)

/** 实时状态 block + the 在线 / 离线 badge (none = no saved login or host key, or disabled) */
// the answer's age decides whether it is still trusted (polls failing = no fresh answer)
const clock = useNow(2000)
const probe = computed(() => probeState(props.live, props.server, props.liveAt ? Math.max(0, clock.value - props.liveAt) : 0))
const badge = computed(() => probeBadge(probe.value))
const BADGE = { online: { text: '在线', cls: 'sy-chip-ok' }, offline: { text: '离线', cls: '' }, connecting: { text: '连接中', cls: 'sy-chip-signal' } } as const

const deployLabel = computed(() => serverDeployLabel(props.server))

const protocols = computed(() => (props.server.inbounds ?? []).map((ib) => {
  const n = ib.nodeId ? nodesStore.nodes.find(x => x.id === ib.nodeId) : undefined
  return { key: ib.key, label: ib.label, ms: deployed.value && ib.nodeId ? (n?.latencyMs ?? ib.lastDelayMs) : null }
}))

const traffic = computed(() => {
  const u = props.usage
  if (!u || !exit.value)
    return null
  if (!u.statsEnabled)
    return { text: '用量统计已关闭', tone: 'text-sy-faint' }
  // v0.16: periodUsed is counted by 计费方式 (only outbound for e.g. Google Cloud)
  const usedBytes = u.periodUsed ?? u.periodTraffic
  const used = formatBytes(usedBytes)
  const quotaBytes = u.trafficQuotaGb * 1024 ** 3
  const quota = u.trafficQuotaGb ? ` / ${u.trafficQuotaGb} GB${modeSuffix(u.trafficMode)}` : ''
  const over = u.trafficQuotaGb > 0 && u.projected > quotaBytes
  const level = u.level ?? (quotaBytes ? quotaLevelFor((usedBytes / quotaBytes) * 100, warnPercentsOf(u.warnPercents), over) : 'ok')
  const tone = levelTone(level)
  const cls = u.lastError || tone === 'warn' ? 'text-sy-warn' : tone === 'bad' ? 'text-sy-bad' : 'text-sy-muted'
  const pct = quotaBytes ? ` · ${Math.min(999, Math.round((usedBytes / quotaBytes) * 100))}%` : ''
  return { text: `本期流量 ${used}${quota}${pct}${u.lastError ? ' · 采集失败' : ''}`, tone: cls }
})

const menuItems = computed(() => [
  { key: 'detail', label: '详情' },
  { key: 'adopt', label: '接管旧安装', disabled: busy.value },
  { key: 'edit', label: '编辑登录信息', disabled: busy.value },
  ...(relayRole.value ? [{ key: 'nodes', label: '选择经由它的节点' }] : []),
  { key: 'uninstall', label: '卸载服务', disabled: busy.value || !deployed.value },
  { type: 'divider' as const },
  { key: 'remove', label: '删除', danger: true, disabled: busy.value },
])
function onMenu({ key }: { key: string | number }) {
  switch (key) {
    case 'detail':
      return emit('detail')
    case 'edit':
      return emit('edit')
    case 'nodes':
      return emit('nodes')
    case 'uninstall':
      return emit('uninstall')
    case 'remove':
      return emit('remove')
    case 'adopt':
      return emit('adopt')
  }
}
</script>

<template>
  <ResourceCard
    v-model:selected="selected"
    :title="server.name"
    :status="state.status"
    :pill="state.pill"
    :subtitle="serverDisplayAddress(server)"
    :meta-right="checked ? `检测于 ${checked}` : ''"
    :meta-title="server.lastCheckAt ? formatTime(server.lastCheckAt) : undefined"
    :muted="!server.enabled"
  >
    <template #title>
      <span class="sy-sc-head">
        <button type="button" class="sy-sc-title" @click="emit('detail')">
          <CloudServerOutlined class="text-sy-signal" />
          <span class="truncate">{{ server.name }}</span>
        </button>
        <span v-if="badge" class="sy-chip sy-sc-online" :class="BADGE[badge].cls">
          <span class="sy-sc-dot" />{{ BADGE[badge].text }}
        </span>
      </span>
    </template>
    <template #tags>
      <span v-for="c in chips" :key="c" class="sy-chip sy-chip-accent">{{ c }}</span>
      <span v-if="server.viaRelayName" class="sy-chip sy-chip-signal">经由 {{ server.viaRelayName }}</span>
      <button v-if="pending" type="button" class="sy-chip sy-chip-warn sy-sc-chipbtn" :disabled="busy" @click="emit('deploy')">
        有改动未部署 · 立即部署
      </button>
      <span v-if="probe.kind !== 'data' && (server.os || server.arch)" class="sy-chip">{{ [server.os, server.arch].filter(Boolean).join(' · ') }}</span>
      <span v-if="server.upgradeAvailable" class="sy-chip sy-chip-signal">有新版本</span>
      <button v-if="expiry" type="button" class="sy-chip sy-sc-chipbtn" :class="expiry.tone === 'bad' ? 'sy-chip-bad' : expiry.tone === 'warn' ? 'sy-chip-warn' : ''" :title="server.info?.provider ? `${server.info.provider} · 到期 ${server.info.expiresAt}` : `到期 ${server.info?.expiresAt}`" @click="emit('info')">
        {{ expiry.text }}
      </button>
      <span v-if="relayRole && server.nodeCount" class="sy-chip">{{ server.nodeCount }} 个节点经由</span>
    </template>
    <template #panel>
      <ServerStatusBlock :state="probe" :status="live" :fetched-at="liveAt ?? 0" :os="server.os" :arch="server.arch" />
      <div v-if="server.activeJobId">
        <div class="text-body-sm color-ant-text-secondary mb-1.5">
          {{ job?.kind === 'uninstall' ? '正在卸载' : job?.kind === 'suggest' ? '正在检测节点' : '正在部署' }}
        </div>
        <DeployProgress :job="job" compact @cancel="cancel" />
      </div>
      <div v-if="exit" class="grid gap-1">
        <div v-for="p in protocols" :key="p.key" class="sy-row min-w-0 text-body-sm">
          <span class="truncate flex-1 text-sy-muted">{{ p.label }}</span>
          <a-spin v-if="testing" size="small" />
          <LatencyBadge v-else :ms="p.ms" />
        </div>
      </div>
      <div v-else class="sy-row min-w-0">
        <a-spin v-if="testing" size="small" />
        <span v-else class="sy-row text-body-sm text-sy-muted">经中转延迟 <LatencyBadge :ms="deployed ? server.lastDelayMs : null" /></span>
      </div>
      <div v-if="traffic" class="sy-row text-body-sm" :class="traffic.tone">
        <span class="truncate">{{ traffic.text }}</span>
        <RouterLink :to="{ name: 'usage', query: { tab: 'servers' } }" class="text-caption ml-auto flex-none">
          流量与用量
        </RouterLink>
      </div>
      <div v-if="!deployed && !busy" class="text-body-sm text-sy-muted">
        未部署：点「{{ deployLabel }}」把服务装到服务器上
      </div>
      <div v-if="server.statusMessage" class="text-body-sm text-sy-warn sy-break">
        {{ server.statusMessage }}
      </div>
    </template>
    <template #footer>
      <a-button type="link" size="small" class="px-0!" :disabled="busy" @click="emit('deploy')">
        {{ deployLabel }}
      </a-button>
      <a-button type="link" size="small" class="px-0!" :disabled="busy" @click="emit('protocols')">
        {{ exit ? '修改协议' : '添加出口协议' }}
      </a-button>
      <a-button type="link" size="small" class="px-0!" :disabled="testing || !deployed || busy" @click="emit('test')">
        检测
      </a-button>
      <a-button v-if="exit" type="link" size="small" class="px-0!" :disabled="!deployed" @click="emit('share')">
        分享
      </a-button>
      <span class="flex-1" />
      <a-dropdown :menu="{ items: menuItems, onClick: onMenu }" :trigger="['click']" placement="bottomRight">
        <a-tooltip title="更多操作">
          <a-button type="text" size="small" aria-label="更多操作">
            <template #icon>
              <EllipsisOutlined />
            </template>
          </a-button>
        </a-tooltip>
      </a-dropdown>
    </template>
  </ResourceCard>
</template>

<style scoped>
.sy-sc-title {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  max-width: 100%;
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  color: inherit;
  cursor: pointer;
}
.sy-sc-title:hover { color: var(--sy-accent); }
.sy-sc-head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.sy-sc-online {
  flex: none;
  font-weight: 500;
}
.sy-sc-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
}
.sy-sc-chipbtn {
  border: none;
  font-family: inherit;
  cursor: pointer;
}
.sy-sc-chipbtn:disabled { cursor: default; opacity: .6; }
</style>
