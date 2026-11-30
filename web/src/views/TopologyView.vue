<script setup lang="ts">
import { InfoCircleOutlined, NodeIndexOutlined, PlusOutlined, ReloadOutlined } from '@antdv-next/icons'
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import TopologyCanvas from '@/components/topology/TopologyCanvas.vue'
import TopologyDetail from '@/components/topology/TopologyDetail.vue'
import TopologyLegend from '@/components/topology/TopologyLegend.vue'
import RouteSimulator from '@/components/topology/RouteSimulator.vue'
import TopologyList from '@/components/topology/TopologyList.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useTopology } from '@/composables/useTopology'
import { useNodesStore } from '@/stores/nodes'
import { useUiStore } from '@/stores/ui'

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

/** 模拟请求 preselects the focused device */
const focusDeviceId = computed(() => {
  const m = /^device:(\d+)$/.exec(selected.value ?? '')
  return m ? Number(m[1]) : null
})

const ui = useUiStore()
// a device added from here (or the detail panel) → redraw
watch(() => ui.lastCreatedDevice, () => void refresh())
</script>

<template>
  <PageHeader title="线路图" sub="每台设备的流量怎么走">
    <template #extra>
      <span v-if="liveText" class="text-caption sy-row" :class="data?.live.available ? 'lat-good' : 'color-ant-text-tertiary'">● {{ liveText }}</span>
      <a-segmented v-if="!phone" v-model:value="view" size="small" :options="viewOptions" aria-label="显示方式" />
      <a-popover v-if="data && !showList" trigger="click" placement="bottomRight" title="图例">
        <template #content>
          <div class="max-w-[420px]">
            <TopologyLegend :unused-nodes="data.summary.unusedNodes" :relays="data.relays?.length ?? 0" />
          </div>
        </template>
        <a-button size="small">
          <template #icon>
            <InfoCircleOutlined />
          </template>
          图例
        </a-button>
      </a-popover>
      <a-button size="small" :loading="refreshing" @click="doRefresh">
        <template #icon>
          <ReloadOutlined />
        </template>
        刷新
      </a-button>
    </template>
  </PageHeader>

  <SectionCard v-if="loading && !data" :loading="true">
    <a-skeleton active />
  </SectionCard>
  <SectionCard v-else-if="!data">
    <EmptyState :icon="NodeIndexOutlined" tone="warn" title="线路图加载失败" :description="error ?? ''">
      <template #action>
        <a-button type="primary" @click="doRefresh">
          重试
        </a-button>
      </template>
    </EmptyState>
  </SectionCard>
  <SectionCard v-else-if="empty">
    <EmptyState :icon="NodeIndexOutlined" title="还没有设备" :description="gatewayOn ? '添加一台设备后，这里会画出它的流量走向。局域网里发现的设备也会出现在这里。' : '添加一台设备后，这里会画出它的流量走向。'">
      <template #action>
        <a-button type="primary" @click="ui.openAddDevice()">
          <template #icon>
            <PlusOutlined />
          </template>
          添加设备
        </a-button>
      </template>
    </EmptyState>
  </SectionCard>
  <template v-else>
    <RouteSimulator :clients="data.clients" :focus-device-id="focusDeviceId" class="mb-4" />
    <div class="grid gap-4 grid-cols-1 xl:grid-cols-[minmax(0,1fr)_360px] items-start">
      <SectionCard class="min-w-0">
        <div class="grid gap-3 min-w-0 grid-cols-[minmax(0,1fr)]">
          <div v-if="data.live.unmapped" class="text-caption color-ant-text-tertiary">
            有 {{ data.live.unmapped }} 个连接认不出出口，没有画进来。
          </div>
          <TopologyList v-if="showList" :data="data" :selected="selected" @select="select" />
          <TopologyCanvas v-else :data="data" :selected="selected" @select="select" />
        </div>
      </SectionCard>
      <template v-if="!phone">
        <SectionCard v-if="selected" class="min-w-0">
          <TopologyDetail :data="data" :selected="selected" @select="select" @refresh="refresh" />
        </SectionCard>
        <SectionCard v-else variant="inset">
          <div class="text-body-sm color-ant-text-tertiary">
            点任意设备或出口，查看它的详情。
          </div>
        </SectionCard>
      </template>
      <a-drawer v-else v-model:open="drawerOpen" placement="bottom" :size="drawerSize" title="详情">
        <TopologyDetail v-if="selected" :data="data" :selected="selected" @select="select" @refresh="refresh" />
      </a-drawer>
    </div>
  </template>
</template>
