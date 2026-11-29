<script setup lang="ts">
import type { Relay } from '@/api/types'
import { CloudServerOutlined, EllipsisOutlined } from '@antdv-next/icons'
import { computed, toRef } from 'vue'
import ResourceCard from '@/components/common/ResourceCard.vue'
import LatencyBadge from '@/components/ui/LatencyBadge.vue'
import { useRelayJob } from '@/composables/useRelayJob'
import { relativeTime } from '@/utils/cards'
import { formatTime } from '@/utils/format'
import { relayCardState, relayDisplayAddress } from '@/utils/relay'
import DeployProgress from './DeployProgress.vue'

const props = defineProps<{
  relay: Relay
  testing: boolean
  now: number
}>()
const selected = defineModel<boolean>('selected', { default: false })
const emit = defineEmits<{
  test: []
  deploy: []
  nodes: []
  edit: []
  uninstall: []
  remove: []
}>()

const state = computed(() => relayCardState(props.relay))
// a check from before an uninstall is stale: show nothing until it is deployed again
const checked = computed(() => (props.relay.deployedAt ? relativeTime(props.relay.lastCheckAt, props.now) : ''))
const deployed = computed(() => !!props.relay.deployedAt)
const { job, cancel } = useRelayJob(toRef(() => props.relay.activeJobId))
const deployLabel = computed(() => !deployed.value ? '部署' : props.relay.upgradeAvailable ? '升级' : '重新部署')
const busy = computed(() => !!props.relay.activeJobId)
const menuItems = computed(() => [
  { key: 'edit', label: '编辑', disabled: busy.value },
  { key: 'uninstall', label: '卸载中转服务', disabled: busy.value || !deployed.value },
  { type: 'divider' as const },
  { key: 'remove', label: '删除', danger: true, disabled: busy.value },
])
function onMenu({ key }: { key: string | number }) {
  if (key === 'edit')
    emit('edit')
  else if (key === 'uninstall')
    emit('uninstall')
  else if (key === 'remove')
    emit('remove')
}
</script>

<template>
  <ResourceCard
    :title="relay.name"
    :status="state.status"
    :pill="state.pill"
    :subtitle="relayDisplayAddress(relay)"
    :meta-right="checked ? `检测于 ${checked}` : ''"
    :meta-title="relay.lastCheckAt ? formatTime(relay.lastCheckAt) : undefined"
    v-model:selected="selected"
    :muted="!relay.enabled"
  >
    <template #title>
      <span class="inline-flex items-center gap-2 min-w-0">
        <CloudServerOutlined class="text-sy-signal" />
        <span class="truncate">{{ relay.name }}</span>
      </span>
    </template>
    <template #tags>
      <span v-if="relay.os || relay.arch" class="sy-chip">{{ [relay.os, relay.arch].filter(Boolean).join(' · ') }}</span>
      <span v-if="relay.singBoxVersion" class="sy-chip mono">sing-box {{ relay.singBoxVersion }}</span>
      <span v-if="relay.upgradeAvailable" class="sy-chip sy-chip-signal">有新版本</span>
      <span class="sy-chip" :class="relay.nodeCount ? 'sy-chip-accent' : 'sy-chip-plain'">{{ relay.nodeCount }} 个节点经由</span>
      <span v-if="relay.hasCredentials" class="sy-chip sy-chip-plain" title="SSH 凭据已加密保存，可一键升级/卸载">已保存凭据</span>
    </template>
    <template #panel>
      <div v-if="relay.activeJobId">
        <div class="text-body-sm color-ant-text-secondary mb-1.5">
          {{ job?.kind === 'uninstall' ? '正在卸载' : job?.kind === 'suggest' ? '正在检测节点' : '正在部署' }}
        </div>
        <DeployProgress :job="job" compact @cancel="cancel" />
      </div>
      <div class="flex items-center gap-2 min-w-0">
        <a-spin v-if="testing" size="small" />
        <span v-else class="sy-row text-body-sm text-sy-muted">经中转延迟 <LatencyBadge :ms="deployed ? relay.lastDelayMs : null" /></span>
        <span class="flex-1" />
        <a-button type="link" size="small" class="px-0!" :disabled="testing || !deployed" @click="emit('test')">
          测试
        </a-button>
      </div>
      <div v-if="relay.statusMessage" class="text-body-sm text-sy-warn sy-break">
        {{ relay.statusMessage }}
      </div>
    </template>
    <template #footer>
      <a-button type="link" size="small" class="px-0!" :disabled="busy" @click="emit('deploy')">
        {{ deployLabel }}
      </a-button>
      <a-button type="link" size="small" class="px-0!" @click="emit('nodes')">
        选择节点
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
