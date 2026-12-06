<script setup lang="ts">
import type { DeviceCheckResult, ExplainResult, OutboundRef, Rule, RuleCheckFinding, RuleCheckRef } from '@/api/types'
import { DeleteOutlined } from '@antdv-next/icons'
import { computed, h, nextTick, ref, shallowRef, toRef, useTemplateRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ApiError, devicesApi } from '@/api'
import AccessCard from '@/components/device/AccessCard.vue'
import ConnectGuide from '@/components/device/ConnectGuide.vue'
import DeviceCheck from '@/components/device/DeviceCheck.vue'
import DeviceProfileCard from '@/components/device/DeviceProfileCard.vue'
import DeviceHeader from '@/components/device/DeviceHeader.vue'
import EffectiveRules from '@/components/device/EffectiveRules.vue'
import GatewayAccessCard from '@/components/device/GatewayAccessCard.vue'
import InheritRulesCard from '@/components/device/InheritRulesCard.vue'
import RouteSummary from '@/components/device/RouteSummary.vue'
import RuleTester from '@/components/device/RuleTester.vue'
import DeviceEditModal from '@/components/devices/DeviceEditModal.vue'
import GatewayGuide from '@/components/gateway/GatewayGuide.vue'
import { deviceWorking } from '@/components/onboarding/onboarding'
import RuleCheckPanel from '@/components/rules/RuleCheckPanel.vue'
import RulesWorkbench from '@/components/rules/RulesWorkbench.vue'
import DeviceRouteMap from '@/components/topology/DeviceRouteMap.vue'
import ListSkeleton from '@/components/ui/ListSkeleton.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useAction } from '@/composables/useAsync'
import { useDevice } from '@/composables/useDevice'
import { useDeviceActivity } from '@/composables/useDeviceActivity'
import { useLeaveGuard } from '@/composables/useLeaveGuard'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useSpeedHistory } from '@/composables/useSpeedHistory'
import { useUndoToast } from '@/composables/useUndoToast'
import { useGlobalRulesStore } from '@/stores/globalRules'
import { useAdvanced, useAdvancedForced } from '@/stores/prefs'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { toDeviceCheck } from '@/utils/cards'
import { isPrivate } from '@/utils/deviceProfile'
import { confirm, feedback } from '@/utils/feedback'
import { hasProxyAccess, isGatewayIdentified, parseSourceIp } from '@/utils/gateway'
import { deviceHighlightIndex, inheritedCounts, rulesSnapshot, toggleExcluded } from '@/utils/layers'
import { PACK_NOTES } from '@/utils/presets'

const props = defineProps<{ id: number }>()
const { device, loading, notFound, load, set, update, saveRules, writeRoute, regeneratePassword, remove } = useDevice(toRef(props, 'id'))
// v0.16: 2 s refresh (?fast=1 lease) while this page is open, for the live speed
const activity = useDeviceActivity(2_000, { fast: true })
const act = computed(() => device.value ? activity.of(device.value.username) : undefined)
const speedHistory = useSpeedHistory(
  () => act.value ? { up: act.value.upRate ?? 0, down: act.value.downRate ?? 0, at: activity.data.value?.polledAt ?? null } : null,
  () => props.id,
)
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
    parts.push(`${pre} 条前置（排在这些规则之前）`)
  if (global)
    parts.push(`${global} 条后置（排在这些规则之后）`)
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
const usesAdvanced = () => {
  const d = device.value
  if (!d)
    return false
  return d.inheritNodeRules === false || d.inheritGlobalRules === false || (d.rules ?? []).some(r => !PACK_NOTES.has(r.note))
}
const advanced = useAdvanced(usesAdvanced)
const forced = useAdvancedForced(usesAdvanced)

// ---- tabs (?tab=) ----
type Tab = 'connect' | 'route' | 'rules' | 'diagnose' | 'advanced'
const ruleCount = computed(() => device.value?.rules?.length ?? 0)
const tabs = computed(() => [
  { key: 'connect' as const, label: '接入' },
  { key: 'route' as const, label: '上网方式' },
  { key: 'rules' as const, label: '分流规则', count: ruleCount.value },
  { key: 'diagnose' as const, label: '诊断' },
  ...(advanced.value ? [{ key: 'advanced' as const, label: '高级' }] : []),
])
/** v0.16: 「分流规则 5」 count badge on the tab */
const tabLabel = (t: { label: string, count?: number }) => t.count
  ? h('span', { class: 'sy-dd-tab' }, [t.label, h('span', { 'class': 'sy-dd-count text-caption', 'aria-label': `${t.count} 条` }, String(t.count))])
  : t.label
const tabItems = computed(() => tabs.value.map(t => ({ key: t.key, label: tabLabel(t) })))
const segOptions = computed(() => tabs.value.map(t => ({ label: t.count ? `${t.label} ${t.count}` : t.label, value: t.key })))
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
// old links: /devices/:id#connect / #rules (e.g. 配置拓扑)
watch(() => route.hash, (hash) => {
  if (hash === '#connect' || hash === '#rules')
    void router.replace({ query: { ...route.query, tab: hash === '#rules' ? 'rules' : 'connect' }, hash: '' })
}, { immediate: true })

// ---- 分流规则 tab (v0.16) ----
const rulesEditor = useTemplateRef<InstanceType<typeof RulesWorkbench>>('rulesEditor')
/** mounted on the first visit, then kept (v-show) so unsaved edits survive tab switches */
const rulesMounted = ref(false)
watch(tab, (t) => {
  if (t === 'rules')
    rulesMounted.value = true
}, { immediate: true })
/** ?view=code|visual (deep link); the workbench may refuse a switch and puts the old value back */
const viewQuery = computed<'visual' | 'code' | undefined>({
  get: () => (route.query.view === 'code' ? 'code' : route.query.view === 'visual' ? 'visual' : undefined),
  set: (v) => { void router.replace({ query: { ...route.query, view: v } }) },
})
/** ?add=1 (「添加第一条」): focus the quick-add input once, then drop it from the URL */
watch(() => [route.query.add, !!device.value, tab.value] as const, async ([add, ready, t]) => {
  if (add === undefined || !ready || t !== 'rules')
    return
  const { add: _drop, ...rest } = route.query
  void router.replace({ query: rest })
  await nextTick()
  setTimeout(() => rulesEditor.value?.focusInput(), 0)
}, { immediate: true })
/** v0.19 ?rule=<id> (配置拓扑 / 风险检查 「去修改」): flash that device rule once, then drop it from the URL */
watch(() => [route.query.rule, !!device.value, tab.value] as const, async ([q, ready, t]) => {
  const id = Number(q)
  if (!ready || t !== 'rules' || !Number.isInteger(id) || id <= 0)
    return
  const { rule: _drop, ...rest } = route.query
  void router.replace({ query: rest })
  await nextTick()
  const index = (device.value?.rules ?? []).findIndex(r => r.id === id)
  if (index < 0)
    feedback.message.info('这条规则已被删除')
  else setTimeout(() => void editDeviceRule(index), 0)
}, { immediate: true })
async function openRulesTab() {
  if (tab.value !== 'rules')
    tab.value = 'rules'
  await nextTick()
}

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
    // v0.32: an automatically named private copy follows the rename (「家用 · 新名」)
    if (privateProfile.value)
      void subs.loadProfiles().catch(() => {})
  }
  catch {}
}
async function removeDevice() {
  const d = device.value
  if (!d)
    return
  // v0.32: its private copy of a 规则方案 goes with it
  const own = ruleProfile.value && isPrivate(ruleProfile.value) ? ruleProfile.value : undefined
  const ok = await confirm({
    title: `删除设备「${d.name}」？`,
    content: `它将无法再连接代理，旁路由流量会按陌生设备处理。${own ? `这台设备专用的规则方案「${own.name}」也会一起删除。` : ''}这一步不能撤销。`,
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
useLeaveGuard(rulesDirty)
const routeSaving = ref(false)
/**
 * Unsaved edits on the (hidden) 分流规则 tab only matter when this change rewrites the
 * device's rules (mode switch, quick packs): then ask, and really discard them on yes.
 * Exit / 备用节点 changes leave the rules alone, so the draft simply stays.
 */
async function confirmRulesOverwrite(next: readonly Rule[], saved: readonly Rule[]): Promise<boolean> {
  if (!rulesDirty.value || rulesSnapshot(next) === rulesSnapshot(saved))
    return true
  const ok = await confirm({
    title: '「分流规则」里有未保存的修改',
    content: '这次改动会重写设备的分流规则，「分流规则」页里还没保存的修改会被丢弃。想先保留它们，请点「取消」后到「分流规则」页保存。',
    okText: '丢弃那些修改并继续',
    cancelText: '取消',
    danger: true,
  })
  if (ok)
    rulesEditor.value?.undo()
  return ok
}
async function applyRoute(next: { rules: Rule[], defaultOutbound: OutboundRef, backupOutbounds?: OutboundRef[] }, label: string) {
  const d = device.value
  if (!d || routeSaving.value)
    return
  if (!(await confirmRulesOverwrite(next.rules, d.rules ?? [])))
    return
  const prev = { rules: [...(d.rules ?? [])], defaultOutbound: d.defaultOutbound, backupOutbounds: d.backupOutbounds ? [...d.backupOutbounds] : undefined }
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

/** problems of the last failed save (ApiError.problems), shown on the rows / lines */
const rulesProblems = ref<string[]>([])
const rulesAction = useAction(async (rules: Rule[], base: readonly Rule[]) => {
  try {
    if (!await saveRules(rules, base))
      return
    await rulesEditor.value?.adopt()
    rulesProblems.value = []
  }
  catch (e) {
    rulesProblems.value = e instanceof ApiError ? e.problems : []
    throw e
  }
  explain.value = null
})
watch(() => JSON.stringify(device.value?.rules ?? []), () => {
  rulesProblems.value = []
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

// ---- v0.20 规则方案 ----
const subs = useSubscriptionsStore()
void subs.ensureProfiles()
const ruleProfile = computed(() => subs.profiles.find(p => p.id === device.value?.ruleProfileId))
/** v0.32: the device uses its own private copy (设备专用) */
const privateProfile = computed(() => !!ruleProfile.value && isPrivate(ruleProfile.value))
/** the 409 when the page was stale (the device got a private copy elsewhere): take the server's state */
async function onProfileConflict(e: unknown) {
  if (e instanceof ApiError && (e.code === 'private_profile_drop' || e.code === 'already_private' || e.code === 'not_private' || e.code === 'no_rule_profile' || e.code === 'source_deleted'))
    await Promise.all([load(), subs.loadProfiles().catch(() => {})])
}
/** drop = switching away from the private copy, which the server then deletes (confirmed in the card) */
const profileAction = useAction(async (id: number, drop: boolean) => {
  const old = device.value?.ruleProfileId ?? 0
  try {
    await update({ ruleProfileId: id, ...(drop ? { dropPrivateProfile: true } : {}) })
  }
  catch (e) {
    await onProfileConflict(e)
    throw e
  }
  if (drop && old && old !== id) {
    subs.dropProfile(old)
    feedback.message.success('已换掉，专用方案已删除')
  }
  explain.value = null
})
/** v0.32 「复制一份给这台设备单独改」 / 「重新从「X」复制」 / 「改回共享的「X」」 */
const profileBusy = ref<'copy' | 'recopy' | 'revert' | null>(null)
async function privateAction(kind: 'copy' | 'recopy' | 'revert') {
  const d = device.value
  if (!d || profileBusy.value)
    return
  profileBusy.value = kind
  try {
    const call = { copy: devicesApi.copyProfile, recopy: devicesApi.recopyProfile, revert: devicesApi.revertProfile }[kind]
    const res = await call(d.id)
    set(res.device)
    if (res.profile)
      subs.upsertProfile(res.profile)
    if (res.deletedProfileId)
      subs.dropProfile(res.deletedProfileId)
    explain.value = null
    const failed = res.apply && res.apply.ok === false
    if (!failed) {
      if (kind === 'copy')
        feedback.message.success(`已复制为「${res.profile?.name ?? ''}」，上网方式没有变化，现在可以单独改它`)
      else if (kind === 'recopy')
        feedback.message.success(`已重新从「${res.profile?.copiedFromName ?? ''}」复制，立即生效`)
      else feedback.message.success(`已改回「${subs.profileName(res.device.ruleProfileId ?? 0)}」，专用方案已删除`)
    }
  }
  catch (e) {
    await onProfileConflict(e)
  }
  finally {
    profileBusy.value = null
  }
}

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
/** open the 分流规则 tab and flash saved device rule #index (also from 查看完整生效顺序) */
async function editDeviceRule(index: number) {
  await openRulesTab()
  const saved = device.value?.rules?.[index]
  const found = await rulesEditor.value?.flashRule(saved?.id ?? null, index)
  if (!found)
    feedback.message.info('这条规则已被删除（还没保存）')
}
/** device-layer refs: flash that row in the 分流规则 tab; other layers: the merged preview in 诊断 */
async function jumpTo(r: RuleCheckRef) {
  if (r.layer === 'device') {
    await editDeviceRule(r.index)
    return
  }
  if (tab.value !== 'diagnose') {
    tab.value = 'diagnose'
    await nextTick()
  }
  effectiveCard.value?.open()
  await nextTick()
  void effectiveRef.value?.focusRow(r.effective)
}

// ---- 诊断 ----
const explain = ref<ExplainResult | null>(null)
/** device rule editor: only the device layer (or the default outbound) is highlighted */
const highlight = computed(() => {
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
const effectiveVersion = computed(() => device.value ? `${device.value.updatedAt}|${device.value.defaultOutbound}|${device.value.inheritNodeRules}|${device.value.inheritGlobalRules}|${(device.value.excludedGlobalRules ?? []).join(',')}|${device.value.ruleProfileId ?? 0}|${JSON.stringify(device.value.rules)}` : '')
// 规则体检 follows every save that changes the merged list (loaded once 诊断 or 分流规则 is opened)
let checkedVersion = ''
watch(() => [effectiveVersion.value, tab.value === 'diagnose' || tab.value === 'rules'] as const, ([v, onTab]) => {
  if (!v || !onTab || v === checkedVersion)
    return
  checkedVersion = v
  void loadRuleCheck()
}, { immediate: true })
</script>

<template>
  <!-- the 分流规则 tab gets more width for its side column (tester / 规则体检) and the code editor -->
  <div :class="tab === 'rules' && !notFound ? 'sy-dd-wide' : 'sy-narrow'">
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
        :history="speedHistory"
        :live="activity.available.value"
        :stale="activity.stale.value"
        :wide="tab === 'rules'"
        :toggling="toggleAction.pending.value"
        :checking="checking"
        @rename="rename"
        @check="runCheck"
        @edit="editOpen = true"
        @toggle="toggleAction.exec"
        @remove="removeDevice"
      />

      <a-segmented v-if="mobile" v-model:value="tab" block :options="segOptions" class="mb-4" />
      <a-tabs v-else v-model:active-key="tab" :items="tabItems" class="sy-dd-tabs" />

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
        <RouteSummary :device="device" :profile="device.ruleProfileId ? subs.profileName(device.ruleProfileId) : undefined" :profile-private="privateProfile" :saving="routeSaving" @apply="applyRoute" />
        <SectionCard title="分流规则" variant="plain">
          <div class="sy-dd-rules-sum text-body-sm">
            <template v-if="ruleCount">
              <span>{{ ruleCount }} 条分流规则：特定网站单独指定怎么走，越靠上越优先<template v-if="ruleProfile">；之后还有{{ privateProfile ? '这台设备专用的' : '' }}规则方案「{{ ruleProfile.name }}」</template></span>
              <RouterLink :to="{ query: { ...route.query, tab: 'rules' } }">
                去设置 →
              </RouterLink>
            </template>
            <template v-else>
              <span v-if="ruleProfile">用{{ privateProfile ? '这台设备专用的' : '' }}规则方案「{{ ruleProfile.name }}」，没有自己的规则</span>
              <span v-else>还没有分流规则：想让某些网站直连、走别的节点或拦截，就在这里加</span>
              <RouterLink :to="{ query: { ...route.query, tab: 'rules', add: '1' } }">
                添加第一条 →
              </RouterLink>
            </template>
          </div>
        </SectionCard>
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
            @edit-device-rule="editDeviceRule"
          />
        </SectionCard>
      </div>

      <!-- 高级 -->
      <div v-else-if="tab === 'advanced'" class="sy-stack">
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

      <!-- 分流规则 (v0.16): kept mounted once visited so unsaved edits survive tab switches -->
      <div v-if="rulesMounted" v-show="tab === 'rules'" class="sy-stack">
        <DeviceProfileCard
          :device="device"
          :saving="profileAction.pending.value"
          :busy="profileBusy"
          @change="profileAction.exec"
          @copy="privateAction('copy')"
          @recopy="privateAction('recopy')"
          @revert="privateAction('revert')"
        />
        <RulesWorkbench
          id="rules"
          :key="device.id"
          ref="rulesEditor"
          v-model:view="viewQuery"
          scope="device"
          :label="device.name"
          :rules="device.rules ?? []"
          :default-outbound="device.defaultOutbound"
          :default-backups="device.backupOutbounds"
          :saving="rulesAction.pending.value"
          :highlight="highlight"
          :gateway="viaGateway"
          :proxy="proxy"
          :inherited-count="inheritedGlobal"
          :server-problems="rulesProblems"
          subtitle="特定网站单独指定怎么走：从上往下检查，命中第一条就停"
          @save="rulesAction.exec"
          @dirty-change="(v: boolean) => (rulesDirty = v)"
          @edit-default="tab = 'route'"
        >
          <template #side>
            <RuleTester :device-id="device.id" :dirty="rulesDirty" @result="(r: ExplainResult | null) => (explain = r)" />
            <RuleCheckPanel
              :findings="checkFindings"
              :loading="checkLoading"
              :error="checkError"
              description="找出被前面规则挡住、永远不会生效的规则（含继承的规则）。只做提示，怎么改由你决定。"
              @refresh="loadRuleCheck"
              @jump="jumpTo"
            />
          </template>
        </RulesWorkbench>
        <RouterLink v-if="inheritedGlobal > 0" :to="{ name: 'rules' }" class="sy-dd-inherited text-body-sm">
          {{ inheritedText }}
        </RouterLink>
      </div>

      <DeviceEditModal v-model:open="editOpen" :device="device" @saved="set" />
    </template>
  </div>
</template>

<style scoped>
.sy-dd-wide {
  width: 100%;
  max-width: 1280px;
  margin-inline: auto;
}
.sy-dd-inherited {
  display: block;
  padding: 10px 12px;
  border: 1px dashed var(--sy-line-strong);
  border-radius: var(--sy-radius-md);
  color: var(--sy-muted);
}
.sy-dd-inherited:hover { color: var(--sy-accent); }
.sy-dd-rules-sum {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 4px 12px;
  color: var(--sy-muted);
}
.sy-dd-tabs :deep(.sy-dd-tab) {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.sy-dd-tabs :deep(.sy-dd-count) {
  min-width: 18px;
  padding: 0 6px;
  border-radius: 9px;
  background: var(--sy-sunken);
  color: var(--sy-muted);
  line-height: 18px;
  text-align: center;
  font-variant-numeric: tabular-nums;
}
.sy-dd-tabs :deep(.ant-tabs-nav) {
  margin-bottom: 16px;
}
.sy-dd-forced {
  margin-bottom: 12px;
  color: var(--sy-faint);
}
</style>
