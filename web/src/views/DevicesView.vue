<script setup lang="ts">
import type { Device, DiscoveredClient } from '@/api/types'
import { LaptopOutlined, PlusOutlined, SearchOutlined, ThunderboltOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { devicesApi } from '@/api'
import DeviceEditModal from '@/components/devices/DeviceEditModal.vue'
import DeviceList from '@/components/devices/DeviceList.vue'
import DiscoveredClients from '@/components/gateway/DiscoveredClients.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import ListSkeleton from '@/components/ui/ListSkeleton.vue'
import LoadError from '@/components/ui/LoadError.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import { useDeviceActivity } from '@/composables/useDeviceActivity'
import { useNow } from '@/composables/useNow'
import { useDevicesStore } from '@/stores/devices'
import { useNodesStore } from '@/stores/nodes'
import { useStatusStore } from '@/stores/status'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { useUiStore } from '@/stores/ui'
import { notifyBatchCheck } from '@/utils/batch'
import { toDeviceCheck } from '@/utils/cards'
import { deviceInput } from '@/utils/device'
import { isPrivate } from '@/utils/deviceProfile'
import { confirm, feedback } from '@/utils/feedback'
import { deviceTone } from '@/utils/status'

type Filter = 'all' | 'live' | 'idle' | 'off'

const ui = useUiStore()
const statusStore = useStatusStore()
const devicesStore = useDevicesStore()
const nodesStore = useNodesStore()
const { devices, loading, loaded, error } = storeToRefs(devicesStore)
const activity = useDeviceActivity(10_000)
const now = useNow()

const filter = ref<Filter>('all')
const keyword = ref('')
const editOpen = ref(false)
const editing = ref<Device | null>(null)
const busyId = ref<number | null>(null)
const checkingAll = ref(false)

const route = useRoute()
const router = useRouter()
onMounted(() => {
  void devicesStore.load()
  void nodesStore.ensure()
  // /devices?add=1 opens the wizard directly (links from other pages)
  if (route.query.add) {
    ui.openAddDevice()
    void router.replace({ query: { ...route.query, add: undefined } })
  }
})

const FILTERS: { label: string, value: Filter }[] = [
  { label: '全部', value: 'all' },
  { label: '使用中', value: 'live' },
  { label: '暂无连接', value: 'idle' },
  { label: '已停用', value: 'off' },
]
function matches(d: Device, f: Filter): boolean {
  if (f === 'all')
    return true
  if (f === 'off')
    return !d.enabled
  const live = deviceTone(d, activity.of(d.username)).tone === 'ok'
  return d.enabled && (f === 'live' ? live : !live)
}
const filtered = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  return devices.value.filter(d =>
    matches(d, filter.value)
    && (!kw || d.name.toLowerCase().includes(kw) || d.username.toLowerCase().includes(kw) || d.note.toLowerCase().includes(kw)
      || [...(d.sourceIps ?? []), ...(d.sourceMacs ?? [])].some(x => x.toLowerCase().includes(kw))),
  )
})
// v0.16: a failed load is not an empty list (LoadError instead of 「还没有设备」)
const loadFailed = computed(() => !!error.value && !loaded.value)
const isEmpty = computed(() => loaded.value && !error.value && !loading.value && devices.value.length === 0)
const gatewayOn = computed(() => !!statusStore.status?.gateway?.enabled)

async function toggle(d: Device, enabled: boolean) {
  busyId.value = d.id
  try {
    // from the device as saved now: this list may be older (another tab renamed it, or made it a
    // private copy of its 规则方案 — resending the old profile would be refused)
    const fresh = (await devicesApi.get(d.id)).device
    const res = await devicesApi.update(d.id, deviceInput(fresh, { enabled }))
    devicesStore.upsert(res.device)
    void statusStore.load()
    feedback.message.success(enabled ? `已启用「${d.name}」` : `已停用「${d.name}」`)
  }
  catch {}
  finally {
    busyId.value = null
  }
}

async function remove(d: Device) {
  // v0.32: the device's private copy of a 规则方案 is deleted with it
  const subs = useSubscriptionsStore()
  if (d.ruleProfileId)
    await subs.ensureProfiles()
  const own = subs.profiles.find(p => p.id === d.ruleProfileId && isPrivate(p))
  const ok = await confirm({
    title: `删除设备「${d.name}」？`,
    content: `它将无法再连接代理，旁路由流量会按陌生设备处理。${own ? `这台设备专用的规则方案「${own.name}」也会一起删除。` : ''}这一步不能撤销。`,
    okText: '删除设备',
    danger: true,
  })
  if (!ok)
    return
  busyId.value = d.id
  try {
    await devicesApi.remove(d.id)
    devicesStore.remove(d.id)
    for (const p of subs.profiles.filter(x => x.ownerDeviceId === d.id))
      subs.dropProfile(p.id)
    void statusStore.load()
    feedback.message.success('已删除')
  }
  catch {}
  finally {
    busyId.value = null
  }
}

async function checkAll() {
  const ids = devices.value.filter(d => d.enabled).map(d => d.id)
  if (!ids.length)
    return
  checkingAll.value = true
  try {
    const res = await devicesApi.batch(ids, 'check')
    for (const r of res.results ?? [])
      devicesStore.setCheck(r.id, toDeviceCheck(r.check))
    notifyBatchCheck(res, id => devices.value.find(d => d.id === id)?.name)
  }
  catch {}
  finally {
    checkingAll.value = false
  }
}

function openEdit(d: Device) {
  editing.value = d
  editOpen.value = true
}
function customize(c: DiscoveredClient) {
  ui.openAddDevice({ client: c })
}
</script>

<template>
  <div class="sy-stack">
    <PageHeader title="设备" sub="谁要通过 Switchyard 上网">
      <template v-if="devices.length" #extra>
        <a-button :loading="checkingAll" @click="checkAll">
          <template #icon>
            <ThunderboltOutlined />
          </template>
          全部检测
        </a-button>
      </template>
      <template v-if="!isEmpty && !loadFailed" #primary>
        <a-button type="primary" @click="ui.openAddDevice()">
          <template #icon>
            <PlusOutlined />
          </template>
          添加设备
        </a-button>
      </template>
    </PageHeader>

    <DiscoveredClients v-if="gatewayOn" :devices="devices" hide-when-empty :limit="6" @added="d => devicesStore.upsert(d)" @customize="customize" />

    <LoadError v-if="loadFailed" title="设备列表加载失败" :message="error" :loading="loading" @retry="devicesStore.load()" />
    <EmptyState v-else-if="isEmpty" framed :icon="LaptopOutlined" title="还没有设备" description="添加手机、电脑或电视，让它们通过 Switchyard 上网">
      <template #action>
        <a-button type="primary" size="large" @click="ui.openAddDevice()">
          添加设备
        </a-button>
      </template>
    </EmptyState>
    <template v-else>
      <div class="sy-dv-bar">
        <a-segmented v-model:value="filter" :options="FILTERS" class="sy-dv-filter" />
        <a-input v-model:value="keyword" allow-clear placeholder="搜索名称、IP 或备注" class="sy-dv-search" aria-label="搜索设备">
          <template #prefix>
            <SearchOutlined class="sy-dv-search-icon" />
          </template>
        </a-input>
      </div>
      <ListSkeleton v-if="loading && !loaded" :rows="3" variant="card" />
      <p v-else-if="!filtered.length" class="text-body sy-dv-none">
        没有符合条件的设备
      </p>
      <DeviceList
        v-else
        :devices="filtered"
        :activity-of="activity.of"
        :busy-id="busyId"
        :now="now"
        @edit="openEdit"
        @remove="remove"
        @toggle="toggle"
      />
    </template>
    <DeviceEditModal v-model:open="editOpen" :device="editing" @saved="d => devicesStore.upsert(d)" />
  </div>
</template>

<style scoped>
.sy-dv-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 12px;
}
.sy-dv-filter {
  max-width: 100%;
  overflow-x: auto;
}
.sy-dv-search {
  flex: 1 1 200px;
  max-width: 320px;
}
.sy-dv-search-icon {
  color: var(--sy-faint);
}
.sy-dv-none {
  margin: 0;
  padding: 32px 0;
  text-align: center;
  color: var(--sy-muted);
}
@media (max-width: 767px) {
  .sy-dv-search { max-width: none; }
}
</style>
