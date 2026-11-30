<script setup lang="ts">
import type { DeviceCheckResult, ExplainResult, OutboundRef, Rule, RuleCheckFinding, RuleCheckRef } from '@/api/types'
import { DeleteOutlined } from '@antdv-next/icons'
import { computed, nextTick, ref, shallowRef, toRef, useTemplateRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { devicesApi } from '@/api'
import AccessCard from '@/components/device/AccessCard.vue'
import ConnectGuide from '@/components/device/ConnectGuide.vue'
import DeviceCheck from '@/components/device/DeviceCheck.vue'
import DeviceHeader from '@/components/device/DeviceHeader.vue'
import EffectiveRules from '@/components/device/EffectiveRules.vue'
import GatewayAccessCard from '@/components/device/GatewayAccessCard.vue'
import InheritRulesCard from '@/components/device/InheritRulesCard.vue'
import RouteSummary from '@/components/device/RouteSummary.vue'
import RuleEditor from '@/components/device/RuleEditor.vue'
import RuleTester from '@/components/device/RuleTester.vue'
import DeviceEditModal from '@/components/devices/DeviceEditModal.vue'
import GatewayGuide from '@/components/gateway/GatewayGuide.vue'
import { deviceWorking } from '@/components/onboarding/onboarding'
import RuleCheckPanel from '@/components/rules/RuleCheckPanel.vue'
import DeviceRouteMap from '@/components/topology/DeviceRouteMap.vue'
import ListSkeleton from '@/components/ui/ListSkeleton.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useAction } from '@/composables/useAsync'
import { useDevice } from '@/composables/useDevice'
import { useDeviceActivity } from '@/composables/useDeviceActivity'
import { useLeaveGuard } from '@/composables/useLeaveGuard'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useUndoToast } from '@/composables/useUndoToast'
import { useGlobalRulesStore } from '@/stores/globalRules'
import { useAdvanced, useAdvancedForced } from '@/stores/prefs'
import { toDeviceCheck } from '@/utils/cards'
import { confirm, feedback } from '@/utils/feedback'
import { hasProxyAccess, isGatewayIdentified, parseSourceIp } from '@/utils/gateway'
import { deviceHighlightIndex, inheritedCounts, toggleExcluded } from '@/utils/layers'
import { RULE_PACKS } from '@/utils/presets'

const props = defineProps<{ id: number }>()
const { device, loading, notFound, set, update, saveRules, writeRoute, regeneratePassword, remove } = useDevice(toRef(props, 'id'))
const activity = useDeviceActivity(10_000)
const act = computed(() => device.value ? activity.of(device.value.username) : undefined)
const route = useRoute()
const router = useRouter()
const mobile = useMediaQuery('(max-width: 767px)')
const { apply } = useUndoToast()

const editOpen = ref(false)
// global rules that also route this device (shown under its own 例外, so 0 例外 isn't misleading)
const globalRules = useGlobalRulesStore()
void globalRules.ensure()
/** v0.11: 前置 (before the 例外) / 后置 (after), minus this device's exclusions */
const inheritedSplit = computed(() => device.value
  ? inheritedCounts(device.value, [], globalRules.rules)
  : { pre: 0, global: 0, node: 0, excluded: 0 })
const inheritedGlobal = computed(() => inheritedSplit.value.pre + inheritedSplit.value.global)
const inheritedText = computed(() => {
  const { pre, global } = inheritedSplit.value
  const parts: string[] = []
  if (pre)
    parts.push(`${pre} 条前置（排在例外之前）`)
  if (global)
    parts.push(`${global} 条后置（排在例外之后）`)
  return `另外还有 ${parts.join('、')}全局规则对这台设备生效 →`
})
const proxy = computed(() => !!device.value && hasProxyAccess(device.value))
const viaGateway = computed(() => !!device.value && (device.value.access === 'gateway' || isGatewayIdentified(device.value)))
/** first plain IPv4 identifier, for the per-OS commands */
const clientIp = computed(() => {
  for (const s of device.value?.sourceIps ?? []) {
    const p = parseSourceIp(s)
    if (!('error' in p) && !p.prefix && p.family === 'ipv4')
      return p.value
  }
  return undefined
})

// ---- advanced: forced on when the device already uses advanced rule features ----
const PACK_NOTES = new Set(RULE_PACKS.flatMap(p => p.rules.map(r => r.note)))
const usesAdvanced = () => {
  const d = device.value
  if (!d)
    return false
  return d.inheritNodeRules === false || d.inheritGlobalRules === false || (d.rules ?? []).some(r => !PACK_NOTES.has(r.note))
}
const advanced = useAdvanced(usesAdvanced)
const forced = useAdvancedForced(usesAdvanced)

// ---- tabs (?tab=) ----
type Tab = 'connect' | 'route' | 'diagnose' | 'advanced'
const tabs = computed(() => [
  { key: 'connect' as const, label: '接入' },
  { key: 'route' as const, label: '上网方式' },
  { key: 'diagnose' as const, label: '诊断' },
  ...(advanced.value ? [{ key: 'advanced' as const, label: '高级' }] : []),
])
/** 接入 until the device worked once, then 上网方式 */
const defaultTab = computed<Tab>(() => device.value && deviceWorking(device.value, act.value) ? 'route' : 'connect')
const tab = computed<Tab>({
  get() {
    const q = route.query.tab
    return tabs.value.some(t => t.key === q) ? q as Tab : defaultTab.value
  },
  set(v) {
    void router.replace({ query: { ...route.query, tab: v } })
  },
})
// old links: /devices/:id#connect / #rules
watch(() => route.hash, (h) => {
  if (h === '#connect' || h === '#rules')
    void router.replace({ query: { ...route.query, tab: h === '#rules' ? 'route' : 'connect' }, hash: '' })
}, { immediate: true })

// ---- 检测连接 ----
const checkRef = useTemplateRef<InstanceType<typeof DeviceCheck>>('checkRef')
const checking = ref(false)
async function runCheck() {
  tab.value = 'connect'
  await nextTick()
  // the tab content mounts on the next render
  setTimeout(async () => {
    checking.value = true
    // show the live checklist right away (the check can take ~15s)
    document.getElementById('sy-device-check')?.scrollIntoView({ behavior: 'smooth', block: 'center' })
    try {
      await checkRef.value?.run()
    }
    finally {
      checking.value = false
    }
    document.getElementById('sy-device-check')?.scrollIntoView({ behavior: 'smooth', block: 'center' })
  }, 0)
}
/** keep the page's lastCheck in step (DeviceCheck already updated the shared list) */
function onChecked(r: DeviceCheckResult) {
  if (device.value)
    device.value = { ...device.value, lastCheck: toDeviceCheck(r) }
}

// ---- header actions ----
const toggleAction = useAction((enabled: boolean) => update({ enabled }))
async function rename(name: string) {
  try {
    await update({ name })
    feedback.message.success('已改名')
  }
  catch {}
}
async function removeDevice() {
  const d = device.value
  if (!d)
    return
  const ok = await confirm({
    title: `删除设备「${d.name}」？`,
    content: '它将无法再连接代理，旁路由流量会按陌生设备处理。这一步不能撤销。',
    okText: '删除设备',
    danger: true,
  })
  if (!ok)
    return
  try {
    await remove()
    rulesDirty.value = false
    feedback.message.success('已删除')
    void router.push({ name: 'devices' })
  }
  catch {}
}

// ---- 上网方式 ----
const rulesDirty = ref(false)
const { confirmDiscard } = useLeaveGuard(rulesDirty)
const routeSaving = ref(false)
async function applyRoute(next: { rules: Rule[], defaultOutbound: OutboundRef }, label: string) {
  const d = device.value
  if (!d || routeSaving.value)
    return
  if (rulesDirty.value && !(await confirmDiscard()))
    return
  const prev = { rules: [...(d.rules ?? [])], defaultOutbound: d.defaultOutbound }
  routeSaving.value = true
  try {
    await apply(label, () => writeRoute(next), () => writeRoute(prev))
    explain.value = null
  }
  catch {}
  finally {
    routeSaving.value = false
  }
}

const rulesAction = useAction(async (rules: Rule[]) => {
  await saveRules(rules)
  explain.value = null
})
const pwAction = useAction(regeneratePassword)
const inheritSaving = ref<'node' | 'global' | null>(null)
const inheritAction = useAction(async (patch: { inheritNodeRules?: boolean, inheritGlobalRules?: boolean }) => {
  inheritSaving.value = patch.inheritNodeRules !== undefined ? 'node' : 'global'
  try {
    await update(patch)
    explain.value = null
  }
  finally {
    inheritSaving.value = null
  }
})

// ---- v0.11 这台设备不用某条全局规则 ----
const excluding = ref<number | null>(null)
async function setExcluded(ruleId: number, exclude: boolean) {
  const d = device.value
  if (!d || excluding.value !== null)
    return
  excluding.value = ruleId
  try {
    await update({ excludedGlobalRules: toggleExcluded(d.excludedGlobalRules, ruleId, exclude) })
    explain.value = null
    feedback.message.success(exclude ? '这台设备不再用这条全局规则' : '已恢复这条全局规则')
  }
  catch {}
  finally {
    excluding.value = null
  }
}

// ---- 规则体检 ----
const checkFindings = shallowRef<RuleCheckFinding[] | null>(null)
const checkLoading = ref(false)
const checkError = ref('')
let checkSeq = 0
async function loadRuleCheck() {
  const id = props.id
  const seq = ++checkSeq
  checkLoading.value = true
  checkError.value = ''
  try {
    const res = await devicesApi.ruleCheck(id)
    if (seq === checkSeq)
      checkFindings.value = res.findings ?? []
  }
  catch {
    if (seq === checkSeq)
      checkError.value = '体检失败，请稍后重试'
  }
  finally {
    if (seq === checkSeq)
      checkLoading.value = false
  }
}
const effectiveCard = useTemplateRef<InstanceType<typeof SectionCard>>('effectiveCard')
const effectiveRef = useTemplateRef<InstanceType<typeof EffectiveRules>>('effectiveRef')
/** device-layer refs: highlight that row in the 例外 editor for a few seconds */
const jumpDevice = ref<number | null>(null)
let jumpTimer: ReturnType<typeof setTimeout> | undefined
async function jumpTo(r: RuleCheckRef) {
  if (r.layer === 'device') {
    if (tab.value !== 'route')
      tab.value = 'route'
    jumpDevice.value = r.index
    clearTimeout(jumpTimer)
    jumpTimer = setTimeout(() => (jumpDevice.value = null), 4000)
    // the tab content mounts on the next render
    await nextTick()
    setTimeout(() => {
      document.querySelectorAll('#rules .sy-rule')[r.index]?.scrollIntoView({ behavior: 'smooth', block: 'center' })
    }, 0)
    return
  }
  effectiveCard.value?.open()
  await nextTick()
  void effectiveRef.value?.focusRow(r.effective)
}

// ---- 诊断 ----
const explain = ref<ExplainResult | null>(null)
/** device rule editor: only the device layer (or the default outbound) is highlighted */
const highlight = computed(() => {
  if (jumpDevice.value !== null)
    return { matched: jumpDevice.value, uncertain: [] }
  const r = explain.value
  return r ? { matched: deviceHighlightIndex(r), uncertain: r.uncertain ?? [] } : null
})
/** merged preview: effective indices (older servers without them: device layer only) */
const effectiveHighlight = computed(() => {
  const r = explain.value
  if (!r)
    return null
  if (r.effectiveIndex === undefined)
    return { matched: r.ruleIndex, uncertain: r.uncertain ?? [] }
  const matched = r.layer === 'default' ? -1 : r.effectiveIndex >= 0 ? r.effectiveIndex : null
  return { matched, uncertain: r.uncertainEffective ?? [] }
})
/** reload the merged preview when anything feeding it on this page was saved */
const effectiveVersion = computed(() => device.value ? `${device.value.updatedAt}|${device.value.defaultOutbound}|${device.value.inheritNodeRules}|${device.value.inheritGlobalRules}|${(device.value.excludedGlobalRules ?? []).join(',')}|${JSON.stringify(device.value.rules)}` : '')
// 规则体检 follows every save that changes the merged list (loaded once the 诊断 tab is opened)
let checkedVersion = ''
watch(() => [effectiveVersion.value, tab.value === 'diagnose'] as const, ([v, onTab]) => {
  if (!v || !onTab || v === checkedVersion)
    return
  checkedVersion = v
  void loadRuleCheck()
}, { immediate: true })
const ruleCount = computed(() => device.value?.rules?.length ?? 0)
</script>

<template>
  <div class="sy-narrow">
    <a-result v-if="notFound" status="404" title="设备不存在" sub-title="它可能已被删除。">
      <template #extra>
        <RouterLink :to="{ name: 'devices' }">
          <a-button type="primary">
            返回设备列表
          </a-button>
        </RouterLink>
      </template>
    </a-result>
    <ListSkeleton v-else-if="!device && loading" :rows="3" />
    <template v-else-if="device">
      <DeviceHeader
        :device="device"
        :activity="act"
        :toggling="toggleAction.pending.value"
        :checking="checking"
        @rename="rename"
        @check="runCheck"
        @edit="editOpen = true"
        @toggle="toggleAction.exec"
        @remove="removeDevice"
      />

      <a-segmented v-if="mobile" v-model:value="tab" block :options="tabs.map(t => ({ label: t.label, value: t.key }))" class="mb-4" />
      <a-tabs v-else v-model:active-key="tab" :items="tabs" class="sy-dd-tabs" />

      <div v-if="forced && tab === 'advanced'" class="text-caption sy-dd-forced">
        检测到你用了高级规则，已自动显示高级功能
      </div>

      <!-- 接入 -->
      <div v-if="tab === 'connect'" class="sy-stack">
        <a-alert v-if="!device.enabled" type="warning" show-icon>
          <template #title>
            这台设备已停用，启用后才能上网
          </template>
          <template #action>
            <a-button size="small" type="primary" :loading="toggleAction.pending.value" @click="toggleAction.exec(true)">
              启用
            </a-button>
          </template>
        </a-alert>
        <GatewayAccessCard v-if="viaGateway" :device="device" @edit="editOpen = true" />
        <AccessCard v-if="proxy" :device="device" :regenerating="pwAction.pending.value" @regenerate="pwAction.exec" />
        <ConnectGuide v-if="proxy" :device="device" />
        <GatewayGuide v-if="viaGateway" :id="proxy ? 'gateway-guide' : 'connect'" :client-ip="clientIp" title="怎么改网关" />
        <div id="sy-device-check">
          <DeviceCheck ref="checkRef" :device-id="device.id" :gateway="!proxy" :last="device.lastCheck" @checked="onChecked" @enable="toggleAction.exec(true)" />
        </div>
      </div>

      <!-- 上网方式 -->
      <div v-else-if="tab === 'route'" class="sy-stack">
        <RouteSummary :device="device" :saving="routeSaving" @apply="applyRoute" />
        <RuleEditor
          id="rules"
          :rules="device.rules ?? []"
          :default-outbound="device.defaultOutbound"
          :saving="rulesAction.pending.value"
          :highlight="highlight"
          :gateway="viaGateway"
          :proxy="proxy"
          :simple="!advanced"
          :title="`例外（${ruleCount} 条）`"
          subtitle="特定网站单独指定怎么走，越靠上越优先"
          :inherited-count="inheritedGlobal"
          @save="rulesAction.exec"
          @dirty-change="(v: boolean) => (rulesDirty = v)"
        />
        <RouterLink v-if="inheritedGlobal > 0" :to="{ name: 'rules' }" class="sy-dd-inherited text-body-sm">
          {{ inheritedText }}
        </RouterLink>
      </div>

      <!-- 诊断 -->
      <div v-else-if="tab === 'diagnose'" class="sy-stack">
        <RuleTester :device-id="device.id" :dirty="rulesDirty" @result="(r: ExplainResult | null) => (explain = r)" />
        <DeviceRouteMap :device-id="device.id" :version="effectiveVersion" />
        <RuleCheckPanel
          :findings="checkFindings"
          :loading="checkLoading"
          :error="checkError"
          description="找出这台设备里被前面规则挡住、永远不会生效的规则（含继承的规则）。只做提示，怎么改由你决定。"
          @refresh="loadRuleCheck"
          @jump="jumpTo"
        />
        <SectionCard ref="effectiveCard" title="查看完整生效顺序" collapsible :default-open="false" variant="plain">
          <EffectiveRules
            ref="effectiveRef"
            :device-id="device.id"
            :version="effectiveVersion"
            :highlight="effectiveHighlight"
            :dirty="rulesDirty"
            :excluding="excluding"
            @exclude="setExcluded"
          />
        </SectionCard>
      </div>

      <!-- 高级 -->
      <div v-else class="sy-stack">
        <InheritRulesCard :device="device" :saving="inheritSaving" @change="inheritAction.exec" />
        <SectionCard title="删除设备" description="删除后这台设备不能再通过 Switchyard 上网，这一步不能撤销">
          <a-button danger @click="removeDevice">
            <template #icon>
              <DeleteOutlined />
            </template>
            删除设备
          </a-button>
        </SectionCard>
      </div>

      <DeviceEditModal v-model:open="editOpen" :device="device" @saved="set" />
    </template>
  </div>
</template>

<style scoped>
.sy-dd-inherited {
  display: block;
  padding: 10px 12px;
  border: 1px dashed var(--sy-line-strong);
  border-radius: var(--sy-radius-md);
  color: var(--sy-muted);
}
.sy-dd-inherited:hover { color: var(--sy-accent); }
.sy-dd-tabs :deep(.ant-tabs-nav) {
  margin-bottom: 16px;
}
.sy-dd-forced {
  margin-bottom: 12px;
  color: var(--sy-faint);
}
</style>
