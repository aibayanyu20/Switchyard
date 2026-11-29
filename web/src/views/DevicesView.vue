<script setup lang="ts">
import type { Device, DeviceBatchAction, DiscoveredClient } from '@/api/types'
import type { ListView } from '@/components/common/ListToolbar.vue'
import type { DeviceFilter } from '@/utils/cards'
import { PlusOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { devicesApi } from '@/api'
import ListToolbar from '@/components/common/ListToolbar.vue'
import AddDeviceWizard from '@/components/devices/AddDeviceWizard.vue'
import DeviceCardGrid from '@/components/devices/DeviceCardGrid.vue'
import DeviceFormModal from '@/components/devices/DeviceFormModal.vue'
import DevicesEmpty from '@/components/devices/DevicesEmpty.vue'
import DeviceTable from '@/components/devices/DeviceTable.vue'
import DiscoveredClients from '@/components/gateway/DiscoveredClients.vue'
import { useDeviceActivity } from '@/composables/useDeviceActivity'
import { useNow } from '@/composables/useNow'
import { useDevicesStore } from '@/stores/devices'
import { useGlobalRulesStore } from '@/stores/globalRules'
import { useNodesStore } from '@/stores/nodes'
import { useStatusStore } from '@/stores/status'
import { notifyBatch, notifyBatchCheck } from '@/utils/batch'
import { matchDeviceFilter, toDeviceCheck } from '@/utils/cards'
import { deviceInput } from '@/utils/device'
import { feedback } from '@/utils/feedback'

const statusStore = useStatusStore()
const devicesStore = useDevicesStore()
const nodesStore = useNodesStore()
const { devices, loading, loaded } = storeToRefs(devicesStore)
const activity = useDeviceActivity(10_000)
const now = useNow()

const view = ref<ListView>('card')
const filter = ref<DeviceFilter>('all')
const keyword = ref('')
const selected = ref<number[]>([])
const createOpen = ref(false)
const wizardClient = ref<DiscoveredClient | null>(null)
function openWizard(c: DiscoveredClient | null = null) {
  wizardClient.value = c
  createOpen.value = true
}
const editOpen = ref(false)
const editing = ref<Device | null>(null)
const busyId = ref<number | null>(null)
const batchBusy = ref<DeviceBatchAction | null>(null)
const checking = ref(new Set<number>())

const route = useRoute()
const router = useRouter()
onMounted(() => {
  void devicesStore.load()
  void nodesStore.ensure()
  // for the "+ 继承 N 条" hint on cards / rows
  void useGlobalRulesStore().load()
  // /devices?add=1 opens the wizard directly (used by links from other pages)
  if (route.query.add) {
    createOpen.value = true
    void router.replace({ query: { ...route.query, add: undefined } })
  }
})

const filterOptions = computed(() => [
  { label: '全部', value: 'all' },
  ...(activity.available.value
    ? [{ label: '在线', value: 'online' }, { label: '离线', value: 'offline' }]
    : []),
  { label: '已停用', value: 'disabled' },
])
// online/offline vanish when activity becomes unavailable
watch(activity.available, (v) => {
  if (!v && (filter.value === 'online' || filter.value === 'offline'))
    filter.value = 'all'
})

const filtered = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  return devices.value.filter(d =>
    matchDeviceFilter(d, activity.of(d.username), filter.value)
    && (!kw || d.name.toLowerCase().includes(kw) || d.username.toLowerCase().includes(kw) || d.note.toLowerCase().includes(kw)
      || [...(d.sourceIps ?? []), ...(d.sourceMacs ?? [])].some(x => x.includes(kw))),
  )
})
const visibleIds = computed(() => filtered.value.map(d => d.id))
watch(visibleIds, (ids) => {
  const vis = new Set(ids)
  if (selected.value.some(id => !vis.has(id)))
    selected.value = selected.value.filter(id => vis.has(id))
})

const nameOf = (id: number) => devices.value.find(d => d.id === id)?.name
const isEmpty = computed(() => loaded.value && !loading.value && devices.value.length === 0)

async function toggle(d: Device, enabled: boolean) {
  busyId.value = d.id
  try {
    const res = await devicesApi.update(d.id, deviceInput(d, { enabled }))
    devicesStore.upsert(res.device)
    void statusStore.load()
  }
  catch {}
  finally {
    busyId.value = null
  }
}

async function remove(d: Device) {
  try {
    await devicesApi.remove(d.id)
    devicesStore.remove(d.id)
    void statusStore.load()
  }
  catch {}
}

function markChecking(ids: number[], on: boolean) {
  const s = new Set(checking.value)
  for (const id of ids) {
    if (on)
      s.add(id)
    else s.delete(id)
  }
  checking.value = s
}

async function check(d: Device) {
  markChecking([d.id], true)
  try {
    const res = await devicesApi.check(d.id)
    devicesStore.setCheck(d.id, toDeviceCheck(res))
    if (res.ok)
      feedback.message.success(`${d.name}：检测通过`)
    else feedback.message.warning(`${d.name}：${res.error || '检测失败'}`)
  }
  catch {}
  finally {
    markChecking([d.id], false)
  }
}

const VERB: Record<DeviceBatchAction, string> = { enable: '启用', disable: '停用', delete: '删除', check: '检测' }

async function batch(action: DeviceBatchAction) {
  const ids = [...selected.value]
  if (!ids.length)
    return
  batchBusy.value = action
  if (action === 'check')
    markChecking(ids, true)
  try {
    const res = await devicesApi.batch(ids, action)
    if (action === 'check') {
      for (const r of res.results ?? [])
        devicesStore.setCheck(r.id, toDeviceCheck(r.check))
      notifyBatchCheck(res, nameOf)
    }
    else {
      notifyBatch(res, VERB[action], nameOf)
      if (action === 'delete')
        devicesStore.remove(res.done ?? [])
      else devicesStore.setEnabled(res.done ?? [], action === 'enable')
      void statusStore.load()
    }
    selected.value = selected.value.filter(id => (res.failed ?? []).some(f => f.id === id))
  }
  catch {}
  finally {
    if (action === 'check')
      markChecking(ids, false)
    batchBusy.value = null
  }
}

function openEdit(d: Device) {
  editing.value = d
  editOpen.value = true
}

/** the wizard stays open on its last step (connection guide); just refresh the list behind it */
function onCreated(d: Device) {
  devicesStore.upsert(d)
  void statusStore.load()
}
</script>

<template>
  <div class="page-head">
    <h2 class="page-title">
      设备
    </h2>
    <span class="page-sub">每台设备拥有独立的出口和分流规则：用旁路由（改网关）或代理账号接入</span>
    <span class="flex-1" />
    <a-button type="primary" @click="openWizard()">
      <template #icon>
        <PlusOutlined />
      </template>
      添加设备
    </a-button>
  </div>
  <DiscoveredClients class="mb-4" :devices="devices" hide-when-empty :limit="6" @added="onCreated" @customize="openWizard" />
  <a-card v-if="isEmpty" variant="borderless">
    <DevicesEmpty @add="openWizard()" />
  </a-card>
  <template v-else>
    <ListToolbar
      v-model:view="view"
      v-model:filter="filter"
      v-model:selected="selected"
      title="设备列表"
      :count="devices.length"
      :filter-options="filterOptions"
      :visible-ids="visibleIds"
      storage-key="devices"
    >
      <template #extra>
        <a-input-search v-model:value="keyword" placeholder="搜索名称、用户名、IP 或备注" allow-clear class="w-[220px]!" />
      </template>
      <template #batch>
        <a-button size="small" :loading="batchBusy === 'check'" @click="batch('check')">
          检测
        </a-button>
        <a-button size="small" :loading="batchBusy === 'enable'" @click="batch('enable')">
          启用
        </a-button>
        <a-button size="small" :loading="batchBusy === 'disable'" @click="batch('disable')">
          停用
        </a-button>
        <a-popconfirm :title="`删除所选 ${selected.length} 台设备？`" description="这些设备将无法再连接代理，旁路由流量会按陌生设备处理。" ok-text="删除" :ok-button-props="{ danger: true }" @confirm="batch('delete')">
          <a-button size="small" danger :loading="batchBusy === 'delete'">
            删除
          </a-button>
        </a-popconfirm>
      </template>
    </ListToolbar>
    <template v-if="view === 'card'">
      <a-skeleton v-if="loading && !loaded" active />
      <a-empty v-else-if="!filtered.length" description="没有符合条件的设备" class="py-10" />
      <DeviceCardGrid
        v-else
        v-model:selected="selected"
        :devices="filtered"
        :activity-of="activity.of"
        :activity-available="activity.available.value"
        :checking="checking"
        :busy-id="busyId"
        :now="now"
        @edit="openEdit"
        @remove="remove"
        @toggle="toggle"
        @check="check"
      />
    </template>
    <a-card v-else variant="borderless" :styles="{ body: { padding: 0 } }">
      <DeviceTable
        v-model:selected="selected"
        :devices="filtered"
        :loading="loading"
        :busy-id="busyId"
        :activity-of="activity.of"
        :activity-available="activity.available.value"
        @toggle="toggle"
        @remove="remove"
        @edit="openEdit"
      />
    </a-card>
  </template>
  <AddDeviceWizard v-model:open="createOpen" :client="wizardClient" @created="onCreated" />
  <DeviceFormModal v-model:open="editOpen" :device="editing" @saved="d => devicesStore.upsert(d)" />
</template>
