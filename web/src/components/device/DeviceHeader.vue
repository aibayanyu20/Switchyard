<script setup lang="ts">
import type { Device, DeviceActivity } from '@/api/types'
import type { SpeedSample } from '@/utils/speed'
import { EditOutlined, EllipsisOutlined, ThunderboltOutlined } from '@antdv-next/icons'
import { computed, nextTick, ref, useTemplateRef } from 'vue'
import FailoverTags from '@/components/common/FailoverTags.vue'
import LiveStale from '@/components/common/LiveStale.vue'
import { detectMode, routeBackups, routeExit, routeSentence, withProfileSentence } from '@/components/onboarding/onboarding'
import SpeedSparkline from '@/components/device/SpeedSparkline.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import { useNodesStore } from '@/stores/nodes'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { speedPair } from '@/utils/speed'
import { deviceTone } from '@/utils/status'

/** 设备详情 header: name (rename in place), status, mode chip, one sentence, 检测连接, ⋯. */
const props = defineProps<{
  device: Device
  activity?: DeviceActivity
  /** v0.16: recent speed samples for the sparkline */
  history?: readonly SpeedSample[]
  /** v0.16: the activity feed is available (Clash API reachable) */
  live?: boolean
  /** v0.16: the speed stopped updating (reconnecting / refreshes failing) */
  stale?: boolean
  /** the page is wider than the usual 880px (分流规则 tab) */
  wide?: boolean
  toggling?: boolean
  checking?: boolean
}>()
const emit = defineEmits<{
  rename: [name: string]
  check: []
  edit: []
  toggle: [enabled: boolean]
  remove: []
}>()

const nodesStore = useNodesStore()
const subs = useSubscriptionsStore()
if (props.device.ruleProfileId)
  void subs.ensureProfiles()
const tone = computed(() => deviceTone(props.device, props.activity))
const gateway = computed(() => props.device.access === 'gateway')
/** v0.16: ↑ / ↓ right now (only when the feed is up and the device online) */
const speed = computed(() => props.live === false ? null : speedPair(props.activity))
const sentence = computed(() => {
  const d = props.device
  const exit = routeExit(d.rules, d.defaultOutbound)
  const own = routeSentence(detectMode(d.rules, d.defaultOutbound), exit ? nodesStore.label(exit) : '')
  return withProfileSentence(own, d.ruleProfileId ? subs.profileName(d.ruleProfileId) : undefined)
})

/** v0.16: the exit's 备用节点 (for the 「当前使用：备用1 · B」 tag) */
const exitRef = computed(() => routeExit(props.device.rules, props.device.defaultOutbound))
const exitBackups = computed(() => routeBackups(props.device.rules, props.device.defaultOutbound, props.device.backupOutbounds))

// rename in place
const renaming = ref(false)
const draft = ref('')
const inputRef = useTemplateRef<{ focus: () => void }>('inputRef')
async function startRename() {
  draft.value = props.device.name
  renaming.value = true
  await nextTick()
  inputRef.value?.focus?.()
}
function commitRename() {
  const v = draft.value.trim()
  renaming.value = false
  if (v && v !== props.device.name && v.length <= 64)
    emit('rename', v)
}

function onMenu(info: { key: string | number }) {
  if (info.key === 'toggle')
    emit('toggle', !props.device.enabled)
  else if (info.key === 'edit')
    emit('edit')
  else if (info.key === 'remove')
    emit('remove')
}
const menu = computed(() => [
  { key: 'toggle', label: props.device.enabled ? '停用设备' : '启用设备' },
  { key: 'edit', label: '编辑' },
  { type: 'divider' as const },
  { key: 'remove', label: '删除设备', danger: true },
])
</script>

<template>
  <div class="sy-dh" :class="{ 'sy-dh--wide': wide }">
    <PageHeader :title="device.name" :back="{ name: 'devices' }" :narrow="!wide">
      <template #primary>
        <a-button type="primary" :loading="checking" @click="emit('check')">
          <template #icon>
            <ThunderboltOutlined />
          </template>
          检测连接
        </a-button>
        <a-dropdown :trigger="['click']" placement="bottomRight" :menu="{ items: menu }" @menu-click="onMenu">
          <a-tooltip title="更多操作">
            <a-button aria-label="更多操作" :loading="toggling">
              <template #icon>
                <EllipsisOutlined />
              </template>
            </a-button>
          </a-tooltip>
        </a-dropdown>
      </template>
    </PageHeader>

    <div class="sy-dh-meta">
      <template v-if="renaming">
        <a-input
          ref="inputRef"
          v-model:value="draft"
          class="sy-dh-rename"
          :maxlength="64"
          aria-label="设备名称"
          @press-enter="commitRename"
          @blur="commitRename"
          @keydown.esc="renaming = false"
        />
      </template>
      <a-tooltip v-else title="改名">
        <a-button type="text" size="small" aria-label="改名" @click="startRename">
          <template #icon>
            <EditOutlined />
          </template>
        </a-button>
      </a-tooltip>
      <StatusBadge :tone="tone.tone" :label="tone.label" :pulse="tone.tone === 'ok'" />
      <a-tooltip v-if="speed" title="每 2 秒刷新；只统计经过本机代理/旁路由的流量">
        <span class="text-body-sm sy-dh-speed" :class="{ 'sy-stale': props.stale }" aria-label="当前网速">
          <template v-if="speed.idle">空闲</template>
          <template v-else>
            <span>↑ {{ speed.up }}</span>
            <span class="sy-dh-down">↓ {{ speed.down }}</span>
          </template>
          <SpeedSparkline v-if="history && history.length >= 2" :samples="history" />
        </span>
      </a-tooltip>
      <LiveStale v-if="speed" :show="!!props.stale" />
      <span class="sy-chip">{{ gateway ? '旁路由' : '代理账号' }}</span>
      <span class="text-body-sm sy-dh-sentence">{{ sentence }}</span>
      <FailoverTags v-if="exitBackups.length" :primary="exitRef" :backups="exitBackups" active-only />
    </div>
  </div>
</template>

<style scoped>
.sy-dh {
  max-width: 880px;
  margin-inline: auto;
  width: 100%;
}
.sy-dh--wide {
  max-width: none;
}
.sy-dh :deep(.sy-ph) {
  margin-bottom: 8px;
}
.sy-dh-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin: 0 0 20px -4px;
}
.sy-dh-speed {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  color: var(--sy-muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.sy-dh-down {
  color: var(--sy-fg);
}
.sy-dh-rename {
  max-width: 280px;
}
.sy-dh-sentence {
  color: var(--sy-muted);
  overflow-wrap: anywhere;
}
</style>
