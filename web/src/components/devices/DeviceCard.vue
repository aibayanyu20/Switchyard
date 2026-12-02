<script setup lang="ts">
import type { Device, DeviceActivity } from '@/api/types'
import { ApartmentOutlined, EllipsisOutlined, LaptopOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { useRouter } from 'vue-router'
import FailoverTags from '@/components/common/FailoverTags.vue'
import { detectMode, routeBackups, routeExit, routeSentence, withProfileSentence } from '@/components/onboarding/onboarding'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import { useNodesStore } from '@/stores/nodes'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { checkText, relativeTime } from '@/utils/cards'
import { formatTime } from '@/utils/format'
import { identifiersText } from '@/utils/gateway'
import { speedActive, speedPair } from '@/utils/speed'
import { deviceTone } from '@/utils/status'

/** One device in the 设备 list: name · mode · status · how it goes out · ⋯. Click opens it. */
const props = defineProps<{
  device: Device
  activity?: DeviceActivity
  busy?: boolean
  now: number
}>()
const emit = defineEmits<{ edit: [], toggle: [enabled: boolean], remove: [] }>()

const router = useRouter()
const nodesStore = useNodesStore()
const subs = useSubscriptionsStore()
if (props.device.ruleProfileId)
  void subs.ensureProfiles()

const gateway = computed(() => props.device.access === 'gateway')
const tone = computed(() => deviceTone(props.device, props.activity, props.now))
const sentence = computed(() => {
  const d = props.device
  const exit = routeExit(d.rules, d.defaultOutbound)
  const own = routeSentence(detectMode(d.rules, d.defaultOutbound), exit ? nodesStore.label(exit) : '')
  return withProfileSentence(own, d.ruleProfileId ? subs.profileName(d.ruleProfileId) : undefined)
})
/** v0.16: 「+N 备用」 and 「当前使用：备用1 · B」 for the exit */
const exitRef = computed(() => routeExit(props.device.rules, props.device.defaultOutbound))
const exitBackups = computed(() => routeBackups(props.device.rules, props.device.defaultOutbound, props.device.backupOutbounds))
const sub = computed(() => gateway.value ? identifiersText(props.device) : props.device.username)
const check = computed(() => props.device.lastCheck)
/** v0.16: 「↓ 1.2 MB/s ↑ 12 KB/s」 while the device has traffic */
const speed = computed(() => speedActive(props.activity) ? speedPair(props.activity) : null)
/** v0.16: per-device 分流规则 live on their own tab */
const ruleCount = computed(() => props.device.rules?.length ?? 0)
const rulesTo = computed(() => ({ name: 'device', params: { id: props.device.id }, query: { tab: 'rules' } }))

function open() {
  void router.push({ name: 'device', params: { id: props.device.id } })
}
function onMenu(e: { key: string | number }) {
  if (e.key === 'rules')
    void router.push(rulesTo.value)
  else if (e.key === 'edit')
    emit('edit')
  else if (e.key === 'toggle')
    emit('toggle', !props.device.enabled)
  else if (e.key === 'remove')
    emit('remove')
}
const menu = computed(() => [
  { key: 'rules', label: '分流规则' },
  { key: 'edit', label: '编辑' },
  { key: 'toggle', label: props.device.enabled ? '停用' : '启用' },
  { type: 'divider' as const },
  { key: 'remove', label: '删除', danger: true },
])
</script>

<template>
  <article class="sy-dvc" :class="{ 'sy-dvc--off': !device.enabled }" @click="open">
    <header class="sy-dvc-head">
      <span class="sy-dvc-icon" aria-hidden="true">
        <ApartmentOutlined v-if="gateway" />
        <LaptopOutlined v-else />
      </span>
      <div class="min-w-0 flex-1">
        <RouterLink :to="{ name: 'device', params: { id: device.id } }" class="sy-dvc-name" @click.stop>
          {{ device.name }}
        </RouterLink>
        <div class="text-caption mono sy-dvc-sub">
          {{ sub }}
        </div>
      </div>
      <span class="sy-dvc-more" @click.stop>
        <a-dropdown :trigger="['click']" placement="bottomRight" :menu="{ items: menu }" @menu-click="onMenu">
          <a-tooltip title="更多操作">
            <a-button type="text" size="small" aria-label="更多操作" :loading="busy">
              <template #icon>
                <EllipsisOutlined />
              </template>
            </a-button>
          </a-tooltip>
        </a-dropdown>
      </span>
    </header>

    <div class="sy-dvc-badges">
      <StatusBadge :tone="tone.tone" :label="tone.label" :pulse="tone.tone === 'ok'" />
      <span class="sy-chip">{{ gateway ? '旁路由' : '代理账号' }}</span>
      <FailoverTags v-if="exitBackups.length" :primary="exitRef" :backups="exitBackups" @click.stop />
    </div>

    <div v-if="speed" class="text-caption sy-dvc-speed" aria-label="当前网速">
      <span class="sy-dvc-down">↓ {{ speed.down }}</span>
      <span>↑ {{ speed.up }}</span>
    </div>

    <p class="text-body-sm sy-dvc-route">
      {{ sentence }}
      <RouterLink :to="rulesTo" class="sy-dvc-rules" @click.stop>
        {{ ruleCount ? `${ruleCount} 条分流规则` : '设置分流' }}
      </RouterLink>
    </p>

    <footer class="text-caption sy-dvc-foot">
      <span v-if="check" :title="`${checkText(check)} · ${formatTime(check.checkedAt)}`" class="sy-dvc-check" :class="{ 'sy-dvc-check--bad': !check.ok }">
        上次检测：{{ check.ok ? '正常' : '失败' }} · {{ relativeTime(check.checkedAt, now) || formatTime(check.checkedAt) }}
      </span>
      <span v-else class="sy-dvc-check">还没检测过</span>
      <span v-if="device.note" class="sy-dvc-note" :title="device.note">{{ device.note }}</span>
    </footer>
  </article>
</template>

<style scoped>
.sy-dvc {
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-width: 0;
  padding: 16px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-surface);
  cursor: pointer;
  transition: box-shadow .15s ease-out, border-color .15s ease-out;
}
.sy-dvc:hover {
  box-shadow: var(--sy-e1);
  border-color: var(--sy-line-strong);
}
.sy-dvc--off {
  border-left: 3px solid var(--sy-faint);
}
.sy-dvc--off .sy-dvc-name,
.sy-dvc--off .sy-dvc-route {
  color: var(--sy-muted);
}
.sy-dvc-head {
  display: flex;
  align-items: flex-start;
  gap: 12px;
}
.sy-dvc-icon {
  flex: none;
  display: grid;
  place-items: center;
  width: 36px;
  height: 36px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-accent-soft);
  color: var(--sy-accent);
  font-size: 18px;
}
.sy-dvc--off .sy-dvc-icon {
  background: var(--sy-sunken);
  color: var(--sy-faint);
}
.sy-dvc-name {
  display: block;
  font-weight: 600;
  color: var(--sy-fg);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sy-dvc-name:hover {
  color: var(--sy-accent);
}
.sy-dvc-sub {
  color: var(--sy-faint);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sy-dvc-badges {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}
.sy-dvc-route {
  margin: 0;
  color: var(--sy-fg);
  overflow-wrap: anywhere;
}
.sy-dvc-speed {
  display: flex;
  gap: 12px;
  margin-top: -4px;
  color: var(--sy-muted);
  font-variant-numeric: tabular-nums;
}
.sy-dvc-down {
  color: var(--sy-fg);
}
.sy-dvc-rules {
  margin-left: 6px;
  white-space: nowrap;
}
.sy-dvc-foot {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 12px;
  margin-top: auto;
  padding-top: 10px;
  border-top: 1px solid var(--sy-line);
  color: var(--sy-faint);
}
.sy-dvc-check--bad {
  color: var(--sy-bad);
}
.sy-dvc-note {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
