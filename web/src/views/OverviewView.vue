<script setup lang="ts">
import type { DiscoveredClient } from '@/api/types'
import type { GettingStartedState } from '@/components/onboarding/onboarding'
import { RightOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import DiscoveredClients from '@/components/gateway/DiscoveredClients.vue'
import GettingStarted from '@/components/onboarding/GettingStarted.vue'
import ActionTiles from '@/components/overview/ActionTiles.vue'
import AlertsCard from '@/components/overview/AlertsCard.vue'
import ConfigCheckCard from '@/components/overview/ConfigCheckCard.vue'
import DeviceRow from '@/components/overview/DeviceRow.vue'
import HealthHero from '@/components/overview/HealthHero.vue'
import NodeTrafficTable from '@/components/overview/NodeTrafficTable.vue'
import QuotaOverview from '@/components/overview/QuotaOverview.vue'
import ServerPromoCard from '@/components/overview/ServerPromoCard.vue'
import TrafficPanel from '@/components/overview/TrafficPanel.vue'
import TopologyCard from '@/components/topology/TopologyCard.vue'
import ListSkeleton from '@/components/ui/ListSkeleton.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useDeviceActivity } from '@/composables/useDeviceActivity'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useAuthStore } from '@/stores/auth'
import { useDevicesStore } from '@/stores/devices'
import { useGatewayStore } from '@/stores/gateway'
import { useNodesStore } from '@/stores/nodes'
import { useStatusStore } from '@/stores/status'
import { useUiStore } from '@/stores/ui'
import { deviceTone } from '@/utils/status'

const route = useRoute()
const router = useRouter()
const ui = useUiStore()
const auth = useAuthStore()
const statusStore = useStatusStore()
const { status } = storeToRefs(statusStore)
const devicesStore = useDevicesStore()
const { devices, loaded: devicesLoaded } = storeToRefs(devicesStore)
const nodesStore = useNodesStore()
const gateway = useGatewayStore()
// v0.16: pushed; the 10 s is only the HTTP fallback interval
const activity = useDeviceActivity(10_000)
const wide = useMediaQuery('(min-width: 1200px)')

// 欢迎，{username}！ — only right after creating the account (?welcome=1), then dropped from the URL
const welcome = ref(!!route.query.welcome)
onMounted(() => {
  void statusStore.load()
  void devicesStore.load()
  void nodesStore.ensure()
  void gateway.ensure()
  if (route.query.welcome)
    void router.replace({ query: { ...route.query, welcome: undefined } })
})

const gsState = ref<GettingStartedState>('full')
const inUse = computed(() => devices.value.filter(d => deviceTone(d, activity.of(d.username)).tone === 'ok').length)
const nodesEnabled = computed(() => nodesStore.nodes.filter(n => n.enabled))
const nodesOk = computed(() => nodesEnabled.value.filter(n => n.latencyMs !== null && n.latencyMs >= 0).length)
const nodesUntested = computed(() => nodesEnabled.value.filter(n => n.latencyMs === null || n.latencyMs === undefined).length)
const topDevices = computed(() => {
  const rank = (d: typeof devices.value[number]) => deviceTone(d, activity.of(d.username)).tone === 'ok' ? 0 : d.enabled ? 1 : 2
  return [...devices.value].sort((a, b) => rank(a) - rank(b) || b.id - a.id).slice(0, 5)
})
const gatewayMode = computed(() => !!status.value?.gateway?.enabled)
/** v0.16 live traffic: only once set up and with at least one device (no wall of 0 B/s for a new user) */
// as soon as a device exists: traffic may already flow before the 检测 step is ticked
const showTraffic = computed(() => devices.value.length > 0)

function customize(c: DiscoveredClient) {
  ui.openAddDevice({ client: c })
}
</script>

<template>
  <div class="sy-stack">
    <!-- live state (实时 / 轮询) is shown once, in the sidebar and the phone top bar -->
    <PageHeader title="控制台" />
    <div v-if="welcome" class="sy-welcome text-title" role="status">
      欢迎，{{ auth.username }}！跟着下面几步，几分钟就能用上
    </div>

    <ListSkeleton v-if="!status" :rows="3" />
    <template v-else>
      <HealthHero :in-use="inUse" :nodes-ok="nodesOk" :nodes-total="nodesEnabled.length" :nodes-untested="nodesUntested" />
      <AlertsCard />
      <ConfigCheckCard />

      <GettingStarted
        :status="status"
        :devices="devices"
        :activity-of="activity.of"
        @state="s => (gsState = s)"
      />
      <template v-if="showTraffic">
        <TrafficPanel />
        <div class="sy-ov-pair">
          <NodeTrafficTable />
          <QuotaOverview />
        </div>
      </template>
      <ActionTiles v-if="gsState === 'hidden' || gsState === 'strip'" />
      <ServerPromoCard v-if="gsState === 'hidden' || gsState === 'strip'" />

      <SectionCard v-if="devices.length" title="我的设备">
        <template #extra>
          <RouterLink :to="{ name: 'devices' }" class="text-body-sm sy-ov-all">
            查看全部 <RightOutlined />
          </RouterLink>
        </template>
        <ul class="sy-ov-list">
          <DeviceRow v-for="d in topDevices" :key="d.id" :device="d" :activity="activity.of(d.username)" />
        </ul>
      </SectionCard>
      <ListSkeleton v-else-if="!devicesLoaded" :rows="2" variant="row" />

      <DiscoveredClients v-if="gatewayMode" :devices="devices" hide-when-empty :limit="3" @added="d => devicesStore.upsert(d)" @customize="customize" />

      <TopologyCard v-if="wide && devices.length" />
    </template>
  </div>
</template>

<style scoped>
.sy-welcome {
  padding: 14px 20px;
  border-radius: var(--sy-radius-lg);
  background: var(--sy-accent-soft);
  color: var(--sy-accent);
}
.sy-ov-pair {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 16px;
}
@media (min-width: 768px) {
  .sy-ov-pair { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
.sy-ov-list {
  margin: 0;
  padding: 0;
  list-style: none;
}
.sy-ov-all {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: var(--sy-muted);
}
.sy-ov-all:hover {
  color: var(--sy-accent);
}
</style>
