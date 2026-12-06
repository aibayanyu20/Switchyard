<script setup lang="ts">
import type { Component } from 'vue'
import type { Finding } from '@/api/types'
import { InfoCircleOutlined, NodeIndexOutlined, PlusOutlined, ReloadOutlined } from '@antdv-next/icons'
import { computed, defineAsyncComponent, h, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import TopologyCanvas from '@/components/topology/TopologyCanvas.vue'
import TopologyDetail from '@/components/topology/TopologyDetail.vue'
import TopologyLegend from '@/components/topology/TopologyLegend.vue'
import RouteSimulator from '@/components/topology/RouteSimulator.vue'
import RuleFlowView from '@/components/topology/RuleFlowView.vue'
import TopologyList from '@/components/topology/TopologyList.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useTopology } from '@/composables/useTopology'
import { useConfigCheckStore } from '@/stores/configCheck'
import { useNodesStore } from '@/stores/nodes'
import { useUiStore } from '@/stores/ui'
import { graphRule, graphSubject } from '@/utils/configCheck'
import { topoLayers } from '@/utils/topology'

const { data, loading, error, refresh } = useTopology()
const phone = useMediaQuery('(max-width: 767px)')
const route = useRoute()
const router = useRouter()
onMounted(() => void useNodesStore().ensure())

// ---- v0.19 tabs (?tab=): 线路 (default) | 规则走向 (flow) | 风险检查 (risk) ----
type TopoTab = 'lines' | 'flow' | 'risk'
const tab = computed<TopoTab>({
  get: () => (route.query.tab === 'flow' || route.query.tab === 'risk' ? route.query.tab : 'lines'),
  set: (v) => { void router.replace({ query: { ...route.query, tab: v === 'lines' ? undefined : v } }) },
})
const check = useConfigCheckStore()
onMounted(() => void check.ensure())
const tabItems = computed(() => [
  { key: 'lines', label: '线路' },
  { key: 'flow', label: '规则走向' },
  {
    key: 'risk',
    label: check.attention
      ? h('span', { class: 'sy-row gap-1.5' }, ['风险检查', h('span', { 'class': 'topo-tab-count text-caption', 'aria-label': `${check.attention} 个需要注意` }, String(check.attention))])
      : '风险检查',
  },
])
// 风险检查 is FRONTEND B's component; resolved at build time so this page builds without it
const riskModules = import.meta.glob('../components/configcheck/RiskCheckView.vue')
const riskLoader = riskModules['../components/configcheck/RiskCheckView.vue'] as (() => Promise<{ default: Component }>) | undefined
const RiskCheckView = riskLoader ? defineAsyncComponent(riskLoader) : null
/** 在规则走向里看 (RiskCheckView emits {subject, rule}; a bare Finding works too): switch tab, highlight the rule */
function showInGraph(t: { subject: string, rule: number | null } | Finding) {
  const subject = 'scope' in t ? graphSubject(t.scope) : t.subject
  if (!subject)
    return
  const n = 'scope' in t ? graphRule(t) : t.rule
  void router.replace({ query: { tab: 'flow', subject, ...(n ? { rule: String(n) } : {}) } })
}

// ---- 图 / 列表 (remembered on desktop; phones default to the list) ----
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
/** phones open on the list (one column reads best there); the graph pans and zooms if wanted */
const phoneView = ref<'graph' | 'list'>('list')
const shownView = computed<'graph' | 'list'>({
  get: () => phone.value ? phoneView.value : view.value,
  set: (v) => {
    if (phone.value)
      phoneView.value = v
    else view.value = v
  },
})
const showList = computed(() => shownView.value === 'list')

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
  <PageHeader title="配置拓扑" sub="每台设备、每条规则的流量怎么走，有没有风险">
    <template v-if="tab === 'lines'" #extra>
      <span v-if="liveText" class="text-caption sy-row" :class="data?.live.available ? 'lat-good' : 'color-ant-text-tertiary'">● {{ liveText }}</span>
      <a-segmented v-if="!phone" v-model:value="shownView" size="small" :options="viewOptions" aria-label="显示方式" />
      <a-popover v-if="data && !showList" trigger="click" placement="bottomRight" title="图例">
        <template #content>
          <div class="max-w-[420px]">
            <TopologyLegend :unused-nodes="data.summary.unusedNodes" :relays="data.relays?.length ?? 0" :layers="topoLayers(data)" />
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

  <a-tabs v-model:active-key="tab" :items="tabItems" class="topo-tabs" />

  <RuleFlowView v-if="tab === 'flow'" />
  <template v-else-if="tab === 'risk'">
    <component :is="RiskCheckView" v-if="RiskCheckView" @graph="showInGraph" />
    <SectionCard v-else>
      <a-skeleton active />
    </SectionCard>
  </template>
  <SectionCard v-else-if="loading && !data" :loading="true">
    <a-skeleton active />
  </SectionCard>
  <SectionCard v-else-if="!data">
    <EmptyState :icon="NodeIndexOutlined" tone="warn" title="线路加载失败" :description="error ?? ''">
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
          <!-- phones: the header extras fold into a menu, so the switch sits on the card -->
          <a-segmented v-if="phone" v-model:value="shownView" size="small" :options="viewOptions" aria-label="显示方式" class="justify-self-start" />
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

<style scoped>
.topo-tabs :deep(.ant-tabs-nav) { margin-bottom: 16px; }
.topo-tabs :deep(.topo-tab-count) {
  min-width: 18px;
  padding: 0 6px;
  border-radius: 9px;
  line-height: 18px;
  text-align: center;
  background: var(--sy-warn-soft);
  color: var(--sy-warn);
}
</style>
