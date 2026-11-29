<script setup lang="ts">
import type { Device } from '@/api/types'
import { PlusOutlined, ReloadOutlined } from '@antdv-next/icons'
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AddDeviceWizard from '@/components/devices/AddDeviceWizard.vue'
import TopologyCanvas from '@/components/topology/TopologyCanvas.vue'
import TopologyDetail from '@/components/topology/TopologyDetail.vue'
import TopologyLegend from '@/components/topology/TopologyLegend.vue'
import TopologyList from '@/components/topology/TopologyList.vue'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useTopology } from '@/composables/useTopology'
import { useNodesStore } from '@/stores/nodes'

const { data, loading, error, refresh } = useTopology()
const phone = useMediaQuery('(max-width: 767px)')
const route = useRoute()
const router = useRouter()
onMounted(() => void useNodesStore().ensure())

// ---- 图 / 列表 (desktop only, remembered) ----
const VIEW_KEY = 'sy-topo-view'
function readView(): 'graph' | 'list' {
  try {
    return localStorage.getItem(VIEW_KEY) === 'list' ? 'list' : 'graph'
  }
  catch {
    return 'graph'
  }
}
const view = ref<'graph' | 'list'>(readView())
watch(view, (v) => {
  try {
    localStorage.setItem(VIEW_KEY, v)
  }
  catch {}
})
const viewOptions = [{ label: '图', value: 'graph' }, { label: '列表', value: 'list' }]
const showList = computed(() => phone.value || view.value === 'list')

// ---- selection ↔ ?focus= ----
const selected = computed<string | null>(() => typeof route.query.focus === 'string' && route.query.focus ? route.query.focus : null)
function select(id: string | null) {
  const query = { ...route.query }
  if (id)
    query.focus = id
  else delete query.focus
  void router.replace({ query })
}
const drawerOpen = computed({
  get: () => phone.value && !!selected.value,
  set: (v: boolean) => {
    if (!v)
      select(null)
  },
})
const drawerSize = computed(() => Math.round(window.innerHeight * 0.7))

const refreshing = ref(false)
async function doRefresh() {
  refreshing.value = true
  try {
    await refresh()
  }
  finally {
    refreshing.value = false
  }
}

const liveText = computed(() => {
  const d = data.value
  if (!d)
    return ''
  return d.live.available ? `实时 · 每 ${d.live.intervalSec || 10} 秒更新` : '实时数据不可用（sing-box 未运行？）'
})
const gatewayOn = computed(() => !!data.value?.inbounds.some(i => i.id === 'gateway'))
const empty = computed(() => !!data.value && data.value.clients.length === 0)

const wizardOpen = ref(false)
function onCreated(_d: Device) {
  void refresh()
}
</script>

<template>
  <div class="page-head">
    <h2 class="page-title">
      路由拓扑
    </h2>
    <span class="page-sub">设备的流量怎么走：从哪进来、经过哪层规则、从哪个出口出去</span>
    <span class="flex-1" />
    <span v-if="liveText" class="text-[12px]" :class="data?.live.available ? 'lat-good' : 'color-ant-text-tertiary'">● {{ liveText }}</span>
    <a-segmented v-if="!phone" v-model:value="view" size="small" :options="viewOptions" />
    <a-button size="small" :loading="refreshing" @click="doRefresh">
      <template #icon>
        <ReloadOutlined />
      </template>
      刷新
    </a-button>
  </div>

  <a-skeleton v-if="loading && !data" active />
  <a-result v-else-if="!data" status="warning" title="拓扑加载失败" :sub-title="error ?? ''">
    <template #extra>
      <a-button type="primary" @click="doRefresh">
        重试
      </a-button>
    </template>
  </a-result>
  <a-card v-else-if="empty" variant="borderless">
    <a-empty description="还没有设备。添加一台设备后，这里会画出它的流量走向。">
      <div v-if="gatewayOn" class="text-[12.5px] color-ant-text-tertiary mb-3">
        开启旁路由后，局域网里发现的设备也会出现在这里。
      </div>
      <a-button type="primary" @click="wizardOpen = true">
        <template #icon>
          <PlusOutlined />
        </template>
        添加设备
      </a-button>
    </a-empty>
  </a-card>
  <div v-else class="grid gap-4 grid-cols-1 xl:grid-cols-[minmax(0,1fr)_360px]">
    <a-card variant="borderless" class="min-w-0">
      <div class="grid gap-3 min-w-0 grid-cols-[minmax(0,1fr)]">
        <TopologyLegend v-if="!showList" :unused-nodes="data.summary.unusedNodes" />
        <div v-if="data.live.unmapped" class="text-[12px] color-ant-text-tertiary">
          有 {{ data.live.unmapped }} 个连接认不出出口，没有画进来。
        </div>
        <TopologyList v-if="showList" :data="data" :selected="selected" @select="select" />
        <TopologyCanvas v-else :data="data" :selected="selected" @select="select" />
      </div>
    </a-card>
    <template v-if="!phone">
      <a-card v-if="selected" variant="borderless" class="min-w-0 xl:self-start">
        <TopologyDetail :data="data" :selected="selected" @select="select" @refresh="refresh" />
      </a-card>
      <a-card v-else variant="borderless" class="xl:self-start">
        <div class="text-[13px] color-ant-text-tertiary">
          点击任意设备或出口查看详情。
        </div>
      </a-card>
    </template>
    <a-drawer v-else v-model:open="drawerOpen" placement="bottom" :size="drawerSize" title="详情">
      <TopologyDetail v-if="selected" :data="data" :selected="selected" @select="select" @refresh="refresh" />
    </a-drawer>
  </div>
  <AddDeviceWizard v-model:open="wizardOpen" @created="onCreated" />
</template>
