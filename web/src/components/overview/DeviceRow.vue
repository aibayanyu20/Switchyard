<script setup lang="ts">
import type { Device, DeviceActivity } from '@/api/types'
import { ApartmentOutlined, LaptopOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import FailoverTags from '@/components/common/FailoverTags.vue'
import { detectMode, routeBackups, routeExit, routeSentence, withProfileSentence } from '@/components/onboarding/onboarding'
import { useNodesStore } from '@/stores/nodes'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { speedActive, speedPair } from '@/utils/speed'
import { deviceTone } from '@/utils/status'

/** One line in 首页 「我的设备」: name · status · how it goes out · 检测. */
const props = defineProps<{ device: Device, activity?: DeviceActivity }>()
const nodesStore = useNodesStore()
const subs = useSubscriptionsStore()
if (props.device.ruleProfileId)
  void subs.ensureProfiles()

const tone = computed(() => deviceTone(props.device, props.activity))
const route = computed(() => {
  const d = props.device
  const exit = routeExit(d.rules, d.defaultOutbound)
  const own = routeSentence(detectMode(d.rules, d.defaultOutbound), exit ? nodesStore.label(exit) : '')
  return withProfileSentence(own, d.ruleProfileId ? subs.profileName(d.ruleProfileId) : undefined)
})
const gateway = computed(() => props.device.access === 'gateway')
/** v0.16: current speed while the device has traffic */
const speed = computed(() => speedActive(props.activity) ? speedPair(props.activity) : null)
/** v0.16: 「当前使用：备用1 · B」 when the exit has failed over */
const exitRef = computed(() => routeExit(props.device.rules, props.device.defaultOutbound))
const exitBackups = computed(() => routeBackups(props.device.rules, props.device.defaultOutbound, props.device.backupOutbounds))
</script>

<template>
  <li class="sy-dr">
    <span class="sy-dr-icon" aria-hidden="true">
      <ApartmentOutlined v-if="gateway" />
      <LaptopOutlined v-else />
    </span>
    <RouterLink :to="{ name: 'device', params: { id: device.id } }" class="sy-dr-main">
      <span class="sy-dr-name">{{ device.name }}</span>
      <span class="text-caption sy-dr-route">{{ route }}</span>
      <FailoverTags v-if="exitBackups.length" :primary="exitRef" :backups="exitBackups" active-only class="sy-dr-fo" />
    </RouterLink>
    <span v-if="speed" class="text-caption sy-dr-speed" aria-label="当前网速">
      <span class="sy-dr-down">↓ {{ speed.down }}</span>
      <span>↑ {{ speed.up }}</span>
    </span>
    <StatusBadge :tone="tone.tone" :label="tone.label" variant="dot" :pulse="tone.tone === 'ok'" class="sy-dr-status" />
    <RouterLink :to="{ name: 'device', params: { id: device.id }, query: { tab: 'connect' } }" class="text-body-sm sy-dr-check">
      检测
    </RouterLink>
  </li>
</template>

<style scoped>
.sy-dr {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
  padding: 10px 4px;
  border-top: 1px solid var(--sy-line);
}
.sy-dr:first-child {
  border-top: 0;
}
.sy-dr-icon {
  flex: none;
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
  color: var(--sy-muted);
}
.sy-dr-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  color: var(--sy-fg);
  text-decoration: none;
}
.sy-dr-main:hover .sy-dr-name {
  color: var(--sy-accent);
}
.sy-dr-name {
  font-weight: 500;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  transition: color .15s ease-out;
}
.sy-dr-route {
  color: var(--sy-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sy-dr-status {
  flex: none;
}
.sy-dr-fo {
  align-self: flex-start;
  margin-top: 2px;
}
.sy-dr-check {
  flex: none;
}
.sy-dr-speed {
  flex: none;
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  color: var(--sy-muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.sy-dr-down {
  color: var(--sy-fg);
}
@media (max-width: 479px) {
  .sy-dr-status { display: none; }
  .sy-dr-speed { display: none; }
}
</style>
