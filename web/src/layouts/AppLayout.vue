<script setup lang="ts">
import type { Device } from '@/api/types'
import { computed, onBeforeUnmount } from 'vue'
import { useRoute } from 'vue-router'
import AppSidebar from '@/components/common/AppSidebar.vue'
import ApplyStatus from '@/components/common/ApplyStatus.vue'
import MobileTabBar from '@/components/common/MobileTabBar.vue'
import MobileTopBar from '@/components/common/MobileTopBar.vue'
import AddDeviceWizard from '@/components/devices/AddDeviceWizard.vue'
import AddNodeDialog from '@/components/nodes/AddNodeDialog.vue'
import { useBackupNotice } from '@/composables/useBackupNotice'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useUpgradeNotice } from '@/composables/useUpgradeNotice'
import { useAlertsStore } from '@/stores/alerts'
import { useDevicesStore } from '@/stores/devices'
import { useGatewayStore } from '@/stores/gateway'
import { useNodesStore } from '@/stores/nodes'
import { usePrefsStore } from '@/stores/prefs'
import { useStatusStore } from '@/stores/status'
import { useUiStore } from '@/stores/ui'

const ui = useUiStore()
const route = useRoute()
const prefs = usePrefsStore()
const stopPoll = useStatusStore().poll()
onBeforeUnmount(stopPoll)
// v0.10: open alerts (用量 badge)
const stopAlerts = useAlertsStore().poll()
onBeforeUnmount(stopAlerts)
const nodesStore = useNodesStore()
void nodesStore.ensure()
// nav needs: gateway-mode devices + the host preflight (旁路由 visibility)
const devicesStore = useDevicesStore()
void devicesStore.ensure().catch(() => {})
void useGatewayStore().runPreflight()
// 一键升级 ended the last session: confirm the new version
useUpgradeNotice()
// 从备份恢复 ended the last session: say how it went (once)
useBackupNotice()

function onDeviceCreated(d: Device) {
  devicesStore.upsert(d)
  ui.deviceCreated(d)
}

function onNodesImported(count: number) {
  void nodesStore.load()
  ui.nodesImported(count)
}

const mobile = useMediaQuery('(max-width: 767px)')
const wide = useMediaQuery('(min-width: 1200px)')
// ≥1200: expanded by default; 768–1199: rail by default; an explicit toggle wins
const rail = computed(() => prefs.sider ? prefs.sider === 'rail' : !wide.value)

function toggleSider() {
  prefs.setSider(rail.value ? 'open' : 'rail')
}
</script>

<template>
  <div class="sy-shell" :class="{ 'sy-shell--mobile': mobile, 'sy-shell--rail': !mobile && rail }">
    <aside v-if="!mobile" class="sy-shell-sider">
      <AppSidebar :rail="rail" @toggle="toggleSider" />
    </aside>
    <div class="sy-shell-main">
      <MobileTopBar v-if="mobile" />
      <ApplyStatus />
      <main class="sy-page" :class="{ 'sy-page-wide': route.meta.wide }">
        <router-view />
      </main>
    </div>
    <MobileTabBar v-if="mobile" />

    <AddDeviceWizard v-model:open="ui.addDevice.open" :client="ui.addDevice.client" @created="onDeviceCreated" />
    <AddNodeDialog v-model:open="ui.addNode.open" :tab="ui.addNode.tab" @imported="onNodesImported" />
  </div>
</template>

<style scoped>
.sy-shell {
  display: flex;
  min-height: 100vh;
  min-height: 100dvh;
  background: var(--sy-bg);
}
.sy-shell-sider {
  position: sticky;
  top: 0;
  flex: none;
  width: var(--sy-sider-w);
  height: 100vh;
  height: 100dvh;
  background: var(--sy-surface);
  border-right: 1px solid var(--sy-line);
  transition: width .2s ease-out;
}
.sy-shell--rail .sy-shell-sider {
  width: var(--sy-rail-w);
}
.sy-shell-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.sy-shell--mobile .sy-shell-main {
  padding-bottom: calc(var(--sy-tabbar-h) + env(safe-area-inset-bottom));
}
.sy-shell-main > main {
  flex: 1;
  min-width: 0;
}
</style>
