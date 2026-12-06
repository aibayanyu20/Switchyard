<script setup lang="ts">
import type { ConfigGraphResponse, GraphDnsKind, GraphSubjectKey } from '@/api/types'
import { BranchesOutlined, InfoCircleOutlined, ReloadOutlined } from '@antdv-next/icons'
import { computed, nextTick, onMounted, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { configGraphApi } from '@/api'
import EmptyState from '@/components/ui/EmptyState.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useDevicesStore } from '@/stores/devices'
import { useGatewayStore } from '@/stores/gateway'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { graphStats, parseSubject } from '@/utils/configGraph'
import RuleFlowCanvas from './RuleFlowCanvas.vue'
import RuleFlowDetail from './RuleFlowDetail.vue'
import RuleFlowLegend from './RuleFlowLegend.vue'
import RuleFlowList from './RuleFlowList.vue'

/**
 * v0.19 配置拓扑 · 规则走向: pick a device / 其他设备 / 规则方案 (?subject=) and see every rule in
 * order → its exit → the real line, with where DNS is resolved and what the checks found.
 */
const route = useRoute()
const router = useRouter()
const phone = useMediaQuery('(max-width: 767px)')
/** the detail is a side column from xl on; below that it sits under the canvas */
const wide = useMediaQuery('(min-width: 1280px)')
const devices = useDevicesStore()
const gateway = useGatewayStore()
const subs = useSubscriptionsStore()
onMounted(() => {
  void devices.ensure()
  void gateway.ensure()
  void subs.ensureProfiles()
})

// ---- subject picker (?subject=) ----
// 其他设备 only have a rule list when the gateway lets them through (block: the API answers 404)
const gatewayOn = computed(() => !!gateway.settings?.enabled && gateway.settings?.unknownPolicy !== 'block')
const options = computed(() => {
  const dev = (proxy: boolean) => devices.devices
    .filter(d => (d.access === 'gateway') !== proxy)
    .map(d => ({ value: `device:${d.id}`, label: d.enabled ? d.name : `${d.name}（已停用）` }))
  const groups = [
    { label: '代理设备', options: dev(true) },
    { label: '旁路由设备', options: dev(false) },
    { label: '旁路由', options: gatewayOn.value ? [{ value: 'unknown', label: '其他设备（默认策略）' }] : [] },
    // v0.32: a device's private copy is seen through its device (the graph answers 404 for it)
    { label: '规则方案（订阅里的样子）', options: subs.sharedProfiles.map(p => ({ value: `profile:${p.id}`, label: p.name })) },
  ]
  return groups.filter(g => g.options.length)
})
const fallbackSubject = computed<GraphSubjectKey | null>(() => {
  const d = devices.devices.find(x => x.enabled) ?? devices.devices[0]
  if (d)
    return `device:${d.id}`
  if (gatewayOn.value)
    return 'unknown'
  const p = subs.sharedProfiles[0]
  return p ? `profile:${p.id}` : null
})
const subject = computed<GraphSubjectKey | null>(() => {
  const s = parseSubject(route.query.subject)
  // ?subject=unknown that is no longer available (gateway off / blocks unknown devices)
  if (s === 'unknown' && gateway.settings && !gatewayOn.value)
    return fallbackSubject.value
  // a device / profile that no longer exists (deleted, stale link): show the default subject instead of a raw id
  if (s?.startsWith('device:') && devices.loaded && !devices.devices.some(d => `device:${d.id}` === s))
    return fallbackSubject.value
  if (s?.startsWith('profile:') && subs.loaded.profiles && !subs.sharedProfiles.some(p => `profile:${p.id}` === s))
    return fallbackSubject.value
  return s ?? fallbackSubject.value
})
function setSubject(v: unknown) {
  const s = parseSubject(v)
  if (!s)
    return
  const { rule: _r, ...rest } = route.query
  exitSel.value = null
  void router.replace({ query: { ...rest, subject: s } })
}

// ---- selection: rule in ?rule=<n>, exit local ----
const rule = computed<number | null>(() => {
  const n = Number(route.query.rule)
  return Number.isInteger(n) && n > 0 ? n : null
})
const exitSel = ref<string | null>(null)
const detailRef = ref<{ $el?: Element } | null>(null)
/** 768–1279px: the detail is below the canvas, bring it into view after a selection */
function revealDetail() {
  if (phone.value || wide.value)
    return
  void nextTick(() => {
    const el = detailRef.value?.$el
    if (el && typeof el.scrollIntoView === 'function')
      el.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
  })
}
function selectRule(n: number | null) {
  const query = { ...route.query }
  if (n !== null) {
    query.rule = String(n)
    exitSel.value = null
    revealDetail()
  }
  else {
    delete query.rule
  }
  void router.replace({ query })
}
function selectExit(ref: string | null) {
  exitSel.value = ref
  if (ref && rule.value !== null)
    selectRule(null)
  if (ref)
    revealDetail()
}
const hasSelection = computed(() => rule.value !== null || !!exitSel.value)
const drawerOpen = computed({
  get: () => phone.value && hasSelection.value,
  set: (v: boolean) => {
    if (!v) {
      exitSel.value = null
      selectRule(null)
    }
  },
})
const drawerSize = computed(() => Math.round(window.innerHeight * 0.7))

// ---- data ----
const data = shallowRef<ConfigGraphResponse | null>(null)
const loading = ref(false)
const error = ref('')
let seq = 0
async function load() {
  const s = subject.value
  if (!s)
    return
  const my = ++seq
  loading.value = true
  try {
    const r = await configGraphApi.get(s)
    if (my === seq) {
      data.value = r
      error.value = ''
    }
  }
  catch (e) {
    if (my === seq) {
      data.value = null
      error.value = e instanceof Error && e.message ? e.message : '加载失败'
    }
  }
  finally {
    if (my === seq)
      loading.value = false
  }
}
watch(subject, () => void load(), { immediate: true })

const stats = computed(() => data.value ? graphStats(data.value) : null)
const viaText = computed(() => {
  const s = data.value?.subject
  if (!s)
    return ''
  if (s.kind === 'profile')
    return '订阅用户的客户端按这个方案分流'
  const via = s.via ?? []
  if (!via.length)
    return '暂时没有接入方式'
  return `经${via.map(v => v === 'proxy' ? '代理端口' : '旁路由').join('、')}上网`
})
/** the DNS chip kinds this subject uses (the legend shows only those) */
const dnsKinds = computed<GraphDnsKind[]>(() => [...new Set((data.value?.rules ?? []).flatMap(r => r.dns ? [r.dns.kind] : []))])
const ready = computed(() => devices.loaded && subs.loaded.profiles)
/** phones open on the list; 图 shows the same pan / zoom graph as on desktop */
const phoneView = ref<'graph' | 'list'>('list')
const viewOptions = [{ label: '图', value: 'graph' }, { label: '列表', value: 'list' }]
</script>

<template>
  <div class="grid gap-4 min-w-0">
    <SectionCard variant="inset">
      <div class="flex flex-wrap items-center gap-3">
        <span class="text-body-sm color-ant-text-secondary">看谁的规则</span>
        <a-select
          :value="subject ?? undefined"
          :options="options"
          placeholder="选择设备或规则方案"
          show-search
          option-filter-prop="label"
          class="min-w-[220px] max-w-full flex-1 sm:flex-none"
          aria-label="选择设备或规则方案"
          @change="setSubject"
        />
        <a-segmented v-if="phone" v-model:value="phoneView" size="small" :options="viewOptions" aria-label="显示方式" />
        <a-popover v-if="!phone" trigger="click" placement="bottomRight" title="图例">
          <template #content>
            <div class="max-w-[420px]">
              <RuleFlowLegend :dns-kinds="dnsKinds" :leak="!!stats?.leaks" />
            </div>
          </template>
          <a-button size="small">
            <template #icon>
              <InfoCircleOutlined />
            </template>
            图例
          </a-button>
        </a-popover>
        <a-button size="small" :loading="loading" :disabled="!subject" @click="load">
          <template #icon>
            <ReloadOutlined />
          </template>
          刷新
        </a-button>
      </div>
    </SectionCard>

    <SectionCard v-if="!subject && ready">
      <EmptyState :icon="BranchesOutlined" title="还没有可以看的规则" description="添加一台设备或一个规则方案后，这里会按顺序画出每条规则走哪个出口。" />
    </SectionCard>
    <SectionCard v-else-if="loading && !data" :loading="true">
      <a-skeleton active />
    </SectionCard>
    <SectionCard v-else-if="error && !data">
      <EmptyState :icon="BranchesOutlined" tone="warn" title="规则走向加载失败" :description="error">
        <template #action>
          <a-button type="primary" @click="load">
            重试
          </a-button>
        </template>
      </EmptyState>
    </SectionCard>
    <template v-else-if="data">
      <div class="grid gap-4 grid-cols-1 xl:grid-cols-[minmax(0,1fr)_360px] items-start">
        <SectionCard class="min-w-0" :loading="loading">
          <div class="grid gap-3 min-w-0 grid-cols-[minmax(0,1fr)]">
            <div class="text-caption color-ant-text-secondary sy-break">
              <span class="font-500">{{ data.subject.name }}</span> · {{ viaText }}
              <template v-if="stats">
                · 共 {{ stats.rules }} 条（含默认出口）<span v-if="stats.dead">，{{ stats.dead }} 条不会生效</span><span v-if="stats.leaks" class="color-[var(--sy-warn)]">，{{ stats.leaks }} 条有 DNS 泄露风险</span>
              </template>
            </div>
            <div v-if="data.subject.note" class="text-caption color-ant-text-tertiary sy-break">
              {{ data.subject.note }}
            </div>
            <div v-if="!(data.rules ?? []).length" class="text-body-sm color-ant-text-tertiary">
              没有规则。
            </div>
            <template v-else>
              <RuleFlowLegend v-if="phone" :dns-kinds="dnsKinds" :leak="!!stats?.leaks" />
              <RuleFlowList v-if="phone && phoneView === 'list'" :data="data" :rule="rule" @select-rule="selectRule" />
              <RuleFlowCanvas v-else :data="data" :rule="rule" :exit="exitSel" @select-rule="selectRule" @select-exit="selectExit" />
            </template>
          </div>
        </SectionCard>
        <SectionCard v-if="!phone" ref="detailRef" class="min-w-0 xl:sticky xl:top-4">
          <RuleFlowDetail :data="data" :rule="rule" :exit="exitSel" @select-rule="selectRule" @refresh="load" />
        </SectionCard>
        <a-drawer v-else v-model:open="drawerOpen" placement="bottom" :size="drawerSize" title="详情">
          <RuleFlowDetail v-if="hasSelection" :data="data" :rule="rule" :exit="exitSel" in-drawer @select-rule="selectRule" @refresh="load" />
        </a-drawer>
      </div>
    </template>
  </div>
</template>
