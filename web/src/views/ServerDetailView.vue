<script setup lang="ts">
import type { Relay, RelayCredentials, ServerExtras, ServerInfo, ServersLive } from '@/api/types'
import type { QuotaFormValue } from '@/utils/traffic'
import { CloudServerOutlined, EllipsisOutlined } from '@antdv-next/icons'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useTemplateRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ApiError, serverExtrasApi, serversApi } from '@/api'
import RelayDeleteModal from '@/components/relays/RelayDeleteModal.vue'
import RelayEditModal from '@/components/relays/RelayEditModal.vue'
import WizardNodesStep from '@/components/relays/WizardNodesStep.vue'
import AdoptLegacyModal from '@/components/servers/AdoptLegacyModal.vue'
import ExitDnsField from '@/components/servers/ExitDnsField.vue'
import GeneratedNodesList from '@/components/servers/GeneratedNodesList.vue'
import NatMappings from '@/components/servers/NatMappings.vue'
import NatPortsField from '@/components/servers/NatPortsField.vue'
import ProtocolsEditor from '@/components/servers/detail/ProtocolsEditor.vue'
import ServerJobSection from '@/components/servers/detail/ServerJobSection.vue'
import ServerDeleteModal from '@/components/servers/ServerDeleteModal.vue'
import ServerInfoForm from '@/components/servers/ServerInfoForm.vue'
import ShareNodeModal from '@/components/servers/ShareNodeModal.vue'
import TrafficQuotaForm from '@/components/traffic/TrafficQuotaForm.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LatencyBadge from '@/components/ui/LatencyBadge.vue'
import ListSkeleton from '@/components/ui/ListSkeleton.vue'
import LoadError from '@/components/ui/LoadError.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useLeaveGuard } from '@/composables/useLeaveGuard'
import { useLiveTopic } from '@/composables/useLive'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useServerSSHCheck } from '@/composables/useServerSSHCheck'
import { useNow } from '@/composables/useNow'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useStatusStore } from '@/stores/status'
import { exitDnsLabel } from '@/utils/exitDns'
import { feedback } from '@/utils/feedback'
import { formatNatPorts, isNat, natPortsTextProblem, parseNatPorts, serverNatMappings } from '@/utils/natPorts'
import { hasPortRange, normalizePortRange, outsideRangeHint, parsePortRange, portRangeSummary } from '@/utils/portRange'
import { formatTime } from '@/utils/format'
import { formatFingerprint, nodesViaRelay, relayCardState, relayDisplayAddress } from '@/utils/relay'
import { sectionFromQuery, serverDeployLabel, serverTestMessage } from '@/utils/serverDetail'
import { emptyServerInfo, expiryBadge } from '@/utils/serverInfo'
import { canCheckServerSSH, reportTip, statusSourceHint } from '@/utils/serverStatus'
import { addExtraBody, extraRelayChoices, hasRelayRole, isExitServer, keepDirectHint, MAX_VIA_EXTRAS, primaryViaOptions, removeExtraBody, securityGroupAlert, serverDisplayAddress, serverErrorHelp, serverRoleChips, subForwardRows, subPortsRecheckNote, viaExtraHint, viaRelaysLabel } from '@/utils/servers'
import { quotaFormOf, quotaFormProblem } from '@/utils/traffic'

/**
 * v0.18 服务器详情 as a page (was ServerDetailDrawer + EditProtocolsModal / ServerJobModal /
 * RelayNodesDrawer on top of it). 出口协议 (inline edit), 中转 (inline node picker), 设置,
 * 套餐与流量 in the main column; 部署 (current step only, the steps run in a dialog) and 概况 in
 * the side column. Deep links: ?section=protocols|relay|info|deploy, ?edit=protocols, ?pick=nodes.
 */
const props = defineProps<{ id: number }>()

const route = useRoute()
const router = useRouter()
const relaysStore = useRelaysStore()
const nodesStore = useNodesStore()
const statusStore = useStatusStore()
const { checkingSSH, checkSSH } = useServerSSHCheck()

// ---- load + 15 s refresh (same cadence as the list) ----
const loadError = ref<string | null>(null)
const reloading = ref(false)
async function reload() {
  reloading.value = true
  try {
    await relaysStore.load()
    loadError.value = null
  }
  catch (e) {
    loadError.value = e instanceof Error ? e.message : String(e)
  }
  finally {
    reloading.value = false
  }
}
let timer: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  if (!relaysStore.loaded)
    void reload()
  else void relaysStore.refresh(props.id)
  void nodesStore.ensure()
  timer = setInterval(() => void reload(), 15_000)
})
onBeforeUnmount(() => timer && clearInterval(timer))

const s = computed<Relay | undefined>(() => relaysStore.byId(props.id))
const notFound = computed(() => relaysStore.loaded && !s.value)
// deleted here (删除 / 卸载并删除): back to the list
const seenServer = ref(false)
watch(s, (v) => {
  if (v)
    seenServer.value = true
  else if (seenServer.value && relaysStore.loaded)
    void router.replace({ name: 'servers' })
}, { immediate: true })

// This server’s status report from the same live topic as the list.
const serversLive = useLiveTopic<ServersLive>('servers')
const liveClock = useNow(2000)
const liveEntry = computed(() => serversLive.data.value?.servers?.[String(props.id)])
const online = computed(() => !serversLive.stale.value && liveEntry.value?.source === 'agent' && liveEntry.value.online)
const source = computed(() => statusSourceHint(liveEntry.value, liveClock.value))
/** not on yet (redeploy) / cannot get through; nothing while a job runs (the deploy changes it) */
const report = computed(() => (s.value && !s.value.activeJobId ? reportTip(liveEntry.value?.report, s.value, liveEntry.value?.reportWhy) : null))

const exit = computed(() => (s.value ? isExitServer(s.value) : false))
const relayRole = computed(() => (s.value ? hasRelayRole(s.value) && s.value.roleRelay !== false : false))
// v0.29 转发端口 of the last deploy
const forwards = computed(() => (s.value ? subForwardRows(s.value, id => relaysStore.byId(id)) : []))
const busyJob = computed(() => !!s.value?.activeJobId)
const state = computed(() => (s.value ? relayCardState(s.value) : null))
const chips = computed(() => (s.value ? serverRoleChips(s.value) : []))
const expiry = computed(() => expiryBadge(s.value?.info))
const chained = computed(() => (s.value ? nodesViaRelay(nodesStore.nodes, s.value.id).filter(n => n.serverId !== s.value!.id) : []))
// 经过哪台中转: the primary (a current 额外中转 can be picked: the two swap) and the extras (v0.31)
const viaOptions = computed(() => (s.value ? primaryViaOptions(s.value, relaysStore.relays, r => relayCardState(r).pill) : []))
const extraRows = computed(() => (s.value?.viaExtras ?? []).map((x) => {
  const r = relaysStore.byId(x.id)
  return { id: x.id, name: r?.name ?? x.name, state: r ? relayCardState(r) : null, nat: !!r && isNat(r) }
}))
const extraChoices = computed(() => (s.value ? extraRelayChoices(s.value, relaysStore.relays) : [])
  .map(r => ({ value: r.id, label: `${r.name}（${relayCardState(r).pill}）` })))
/** remounts the 「再加一条中转」 select so it shows its placeholder again */
const extraPickKey = ref(0)
function addExtra(v: unknown) {
  extraPickKey.value++
  if (s.value && v)
    void patch('extra', addExtraBody(s.value, Number(v)))
}
function removeExtra(id: number) {
  if (s.value)
    void patch('extra', removeExtraBody(s.value, id))
}

// ---- small patches (switches, 经过哪台中转, 出口 DNS) ----
const busy = ref('')
const error = ref<{ code: string, error: string } | null>(null)
function errorOf(e: unknown) {
  return { code: e instanceof ApiError ? e.code : '', error: e instanceof ApiError && e.problems.length ? e.problems.join('；') : e instanceof Error ? e.message : String(e) }
}
async function patch(what: string, body: Parameters<typeof serversApi.update>[1]) {
  if (!s.value)
    return
  busy.value = what
  error.value = null
  try {
    const res = await serversApi.update(s.value.id, body)
    relaysStore.upsert(res.server)
    // these create or delete generated nodes (「· 经 X」 / 「· 直连」) on the server side
    if ('viaRelayId' in body || 'viaExtraIds' in body || 'keepDirect' in body || 'roleRelay' in body)
      void nodesStore.load()
  }
  catch (e) {
    error.value = errorOf(e)
  }
  finally {
    busy.value = ''
  }
}

// drafts reset on another server only: the store re-polls with fresh objects every 15 s
const dnsDraft = ref('')
const dnsField = ref<InstanceType<typeof ExitDnsField> | null>(null)
const dnsDirty = computed(() => !!s.value && dnsDraft.value.trim() !== (s.value.exitDns ?? ''))
async function saveDns() {
  if (dnsField.value?.problem)
    return
  const v = dnsDraft.value.trim()
  await patch('dns', { exitDns: v })
  if (!error.value)
    dnsDraft.value = v
}

// ---- NAT 端口 (v0.21) ----
const natOn = ref(false)
const natText = ref('')
const natValue = computed(() => (natOn.value ? parseNatPorts(natText.value).ports : []))
const natProblem = computed(() => (natOn.value && s.value ? natPortsTextProblem(natText.value, s.value.sshPort) : ''))
const natDirty = computed(() => !!s.value && (natOn.value !== isNat(s.value) || (natOn.value && (!!natProblem.value || formatNatPorts(natValue.value) !== formatNatPorts(s.value.natPorts)))))
function resetNat() {
  natOn.value = isNat(s.value)
  natText.value = formatNatPorts(s.value?.natPorts)
}
async function saveNat() {
  if (natProblem.value)
    return
  await patch('nat', { natPorts: natValue.value })
  if (!error.value) {
    resetNat()
    void nodesStore.load()
  }
}

// ---- 放行的端口区间 (v0.29) ----
const rangeDraft = ref('')
const rangeProblem = computed(() => parsePortRange(rangeDraft.value).problem)
const rangeDirty = computed(() => !!s.value && (!!rangeProblem.value || normalizePortRange(rangeDraft.value) !== (s.value.portRange ?? '')))
const rangeHint = computed(() => (s.value ? outsideRangeHint(s.value) : ''))
async function saveRange() {
  if (rangeProblem.value)
    return
  const v = normalizePortRange(rangeDraft.value)
  await patch('range', { portRange: v })
  if (!error.value)
    rangeDraft.value = v
}

// ---- 套餐与流量: 购买与到期 (v0.11) ----
const infoDraft = ref<ServerInfo>(emptyServerInfo())
const infoSaved = ref(false)
const savedInfoJson = computed(() => JSON.stringify({ ...emptyServerInfo(), ...(s.value?.info ?? {}) }))
function resetInfo() {
  infoDraft.value = { ...emptyServerInfo(), ...(s.value?.info ?? {}) }
}
const infoDirty = computed(() => !!s.value && JSON.stringify(infoDraft.value) !== savedInfoJson.value)
async function saveInfo() {
  if (!s.value)
    return
  busy.value = 'info'
  error.value = null
  try {
    const res = await serversApi.saveInfo(s.value.id, infoDraft.value)
    relaysStore.upsert(res.server)
    infoDraft.value = { ...emptyServerInfo(), ...(res.server.info ?? {}) }
    infoSaved.value = true
  }
  catch (e) {
    error.value = errorOf(e)
  }
  finally {
    busy.value = ''
  }
}

// ---- 流量额度 (v0.16 server extras) ----
const extras = ref<ServerExtras | null>(null)
const quotaDraft = ref<QuotaFormValue>(quotaFormOf(null))
const quotaSavedJson = ref(JSON.stringify(quotaDraft.value))
const quotaSaved = ref(false)
const quotaLoadFailed = ref(false)
const quotaDirty = computed(() => JSON.stringify(quotaDraft.value) !== quotaSavedJson.value)
const quotaProblem = computed(() => quotaFormProblem(quotaDraft.value))
async function loadQuota(id: number) {
  extras.value = null
  quotaSaved.value = false
  quotaLoadFailed.value = false
  quotaDraft.value = quotaFormOf(null)
  quotaSavedJson.value = JSON.stringify(quotaDraft.value)
  try {
    const all = await serverExtrasApi.list()
    if (props.id !== id)
      return
    extras.value = all?.[String(id)] ?? null
    quotaDraft.value = quotaFormOf(extras.value)
    quotaSavedJson.value = JSON.stringify(quotaDraft.value)
  }
  catch {
    quotaLoadFailed.value = true
  }
}
async function saveQuota() {
  if (!s.value || quotaProblem.value)
    return
  busy.value = 'quota'
  error.value = null
  try {
    const saved = await serverExtrasApi.save(s.value.id, {
      trafficQuotaGb: quotaDraft.value.quotaGb,
      trafficResetDay: quotaDraft.value.resetDay,
      trafficMode: quotaDraft.value.trafficMode,
      warnPercents: quotaDraft.value.warnPercents,
    })
    extras.value = saved ?? extras.value
    quotaDraft.value = quotaFormOf(saved ?? quotaDraft.value)
    quotaSavedJson.value = JSON.stringify(quotaDraft.value)
    quotaSaved.value = true
  }
  catch (e) {
    error.value = errorOf(e)
  }
  finally {
    busy.value = ''
  }
}

// first time the record is known for this id (and on another id): fill the drafts
watch([() => props.id, () => !!s.value], ([id, has], old) => {
  if (!has || (old && old[0] === id && old[1]))
    return
  dnsDraft.value = s.value?.exitDns ?? ''
  rangeDraft.value = s.value?.portRange ?? ''
  resetNat()
  resetInfo()
  infoSaved.value = false
  void loadQuota(id)
}, { immediate: true })

// ---- 出口协议: inline edit ----
const editingProtocols = ref(false)
const protocolsEditor = useTemplateRef<InstanceType<typeof ProtocolsEditor>>('protocolsEditor')
const jobSection = useTemplateRef<InstanceType<typeof ServerJobSection>>('jobSection')
function onProtocolsSaved(saved: Relay, deploy: boolean) {
  editingProtocols.value = false
  if (deploy) {
    startJob('deploy', { confirmed: true })
  }
  else {
    if (saved.pendingDeploy)
      feedback.message.info('已保存。点「立即部署」后生效')
    else feedback.message.success('已保存')
    scrollTo('protocols')
  }
}

// ---- 中转: 选择经由它的节点 inline ----
const pickingNodes = ref(false)
function onNodesDone(count: number) {
  pickingNodes.value = false
  feedback.message.success(count ? `已设置 ${count} 个节点经由它` : '已保存')
}

// ---- 部署 / 卸载: the progress dialog of the 部署 card (v0.31; the card keeps one line) ----
function startJob(kind: 'deploy' | 'uninstall', opts: { adoptLegacy?: boolean, confirmed?: boolean, credentials?: RelayCredentials | null } = {}) {
  jobSection.value?.start(kind, opts)
}

// ---- 检测 ----
const testing = ref(false)
async function test() {
  if (!s.value)
    return
  testing.value = true
  try {
    const res = await serversApi.test(s.value.id)
    relaysStore.upsert(res.server ?? res.relay)
    const m = serverTestMessage(res, s.value.inbounds ?? [])
    feedback.message[m.type](m.text)
  }
  catch {}
  finally {
    testing.value = false
  }
  void nodesStore.load()
  void statusStore.load()
}

// ---- single dialogs from the page ----
const editOpen = ref(false)
/** RelayEditModal fills its form with an immediate watch: mount it on first use only */
const editSeen = ref(false)
watch(editOpen, (v) => {
  if (v)
    editSeen.value = true
})
const adoptOpen = ref(false)
const deleteOpen = ref(false)
const shareOpen = ref(false)
const shareNode = ref<{ id: number, name: string } | null>(null)
function openShare(id: number, name: string) {
  shareNode.value = { id, name }
  shareOpen.value = true
}
/** phones: PageHeader already folds #extra into its own ⋯ popover, so the menu is a flat button list there */
const mobile = useMediaQuery('(max-width: 767px)')
const menuItems = computed(() => [
  { key: 'edit', label: '编辑登录信息', disabled: busyJob.value },
  { key: 'adopt', label: '接管旧安装', disabled: busyJob.value },
  { key: 'uninstall', label: '卸载服务', disabled: busyJob.value || !s.value?.deployedAt },
  { type: 'divider' as const },
  { key: 'remove', label: '删除', danger: true, disabled: busyJob.value },
])
function onMenu({ key }: { key: string | number }) {
  switch (key) {
    case 'edit':
      editOpen.value = true
      break
    case 'adopt':
      adoptOpen.value = true
      break
    case 'uninstall':
      startJob('uninstall')
      break
    case 'remove':
      deleteOpen.value = true
  }
}

// ---- deep links / scrolling ----
const flashing = ref('')
function scrollTo(section: string, tries = 10) {
  void nextTick(() => {
    const el = document.getElementById(`sec-${section}`)
    if (!el) {
      // still entering (route transition): try again shortly
      if (tries > 0)
        setTimeout(() => scrollTo(section, tries - 1), 100)
      return
    }
    el.scrollIntoView({ behavior: 'smooth', block: 'start' })
    flashing.value = ''
    requestAnimationFrame(() => (flashing.value = section))
  })
}
let deepLinked = false
watch(s, (v) => {
  if (!v || deepLinked)
    return
  deepLinked = true
  const q = route.query
  if (q.edit === 'protocols')
    editingProtocols.value = true
  if (q.pick === 'nodes' && hasRelayRole(v))
    pickingNodes.value = true
  const sec = sectionFromQuery(q.section)
  // drop the one-shot params first: the replace itself scrolls to the top (router scrollBehavior)
  const cleaned = q.edit || q.pick || q.section
    ? router.replace({ query: { ...q, edit: undefined, pick: undefined, section: undefined } })
    : Promise.resolve()
  // the router applies its scroll after a tick: scroll on the next frame
  void cleaned.then(() => sec && requestAnimationFrame(() => scrollTo(sec)))
}, { immediate: true })

// ---- leave guard ----
const dirty = computed(() => (editingProtocols.value && !!protocolsEditor.value?.dirty) || infoDirty.value || dnsDirty.value || natDirty.value || quotaDirty.value)
const { confirmDiscard } = useLeaveGuard(dirty)
async function cancelProtocols() {
  if (protocolsEditor.value?.dirty && !(await confirmDiscard()))
    return
  editingProtocols.value = false
}
</script>

<template>
  <PageHeader :title="s?.name ?? '服务器详情'" :sub="s ? serverDisplayAddress(s) : undefined" :back="{ name: 'servers' }">
    <template v-if="s" #primary>
      <a-button type="primary" :disabled="busyJob || jobSection?.mode === 'run'" @click="startJob('deploy')">
        {{ serverDeployLabel(s) }}
      </a-button>
    </template>
    <template v-if="s" #extra>
      <a-button :loading="testing" :disabled="!s.deployedAt || busyJob" @click="test">
        检测
      </a-button>
      <a-button :loading="checkingSSH.has(s.id)" :disabled="!canCheckServerSSH(s)" @click="checkSSH(s)">
        SSH 检测
      </a-button>
      <a-dropdown v-if="!mobile" :menu="{ items: menuItems, onClick: onMenu }" :trigger="['click']" placement="bottomRight">
        <a-button aria-label="服务器操作">
          <template #icon>
            <EllipsisOutlined />
          </template>
        </a-button>
      </a-dropdown>
      <template v-else>
        <template v-for="it in menuItems" :key="it.key ?? 'divider'">
          <a-button v-if="it.key" block :danger="it.key === 'uninstall' || it.key === 'remove'" :disabled="it.disabled" @click="onMenu({ key: it.key })">
            {{ it.label }}
          </a-button>
        </template>
      </template>
    </template>
  </PageHeader>

  <div class="sy-sv">
    <LoadError v-if="loadError && !relaysStore.loaded" title="服务器加载失败" :message="loadError" :loading="reloading" @retry="reload" />
    <ListSkeleton v-else-if="!relaysStore.loaded" :rows="3" />
    <EmptyState
      v-else-if="notFound"
      framed
      :icon="CloudServerOutlined"
      title="找不到这台服务器"
      description="它可能已经被删除了"
    >
      <template #action>
        <a-button type="primary" @click="router.push({ name: 'servers' })">
          回到我的服务器
        </a-button>
      </template>
    </EmptyState>

    <template v-else-if="s">
      <div class="sy-sv-chips">
        <span v-if="state" class="sy-chip" :class="state.status === 'ok' ? 'sy-chip-ok' : state.status === 'warn' ? 'sy-chip-warn' : state.status === 'bad' ? 'sy-chip-bad' : ''">{{ state.pill }}</span>
        <span v-for="c in chips" :key="c" class="sy-chip sy-chip-accent">{{ c }}</span>
        <span v-if="viaRelaysLabel(s)" class="sy-chip sy-chip-signal">{{ viaRelaysLabel(s) }}</span>
        <span v-if="s.upgradeAvailable" class="sy-chip sy-chip-signal">有新版本</span>
        <span v-if="expiry" class="sy-chip" :class="expiry.tone === 'bad' ? 'sy-chip-bad' : expiry.tone === 'warn' ? 'sy-chip-warn' : ''">{{ expiry.text }}</span>
      </div>
      <div v-if="(s.pendingDeploy && s.deployedAt && !busyJob && jobSection?.mode !== 'run') || error" class="sy-stack">
        <a-alert v-if="s.pendingDeploy && s.deployedAt && !busyJob && jobSection?.mode !== 'run'" type="warning" show-icon title="有改动未部署">
          <template #action>
            <a-button size="small" type="primary" :disabled="busyJob" @click="startJob('deploy', { confirmed: true })">
              立即部署
            </a-button>
          </template>
        </a-alert>
        <a-alert v-if="error" type="error" show-icon :title="error.error" :description="serverErrorHelp(error.code) || undefined" closable @close="error = null" />
      </div>

      <!--
        v0.31 layout: desktop = a wide main column (出口协议, 中转, 设置, 套餐与流量) and a narrow
        side column that stays in view (部署, 概况: short, glanceable). Phones: one column in the
        order 部署, 出口协议, 中转, 概况, 设置, 套餐与流量 (the column wrappers dissolve, `order` sorts).
      -->
      <div class="sy-sv-grid">
        <div class="sy-sv-side">
          <!-- 部署: the steps run in a dialog; the card shows the current step / result only -->
          <SectionCard id="sec-deploy" title="部署" class="sy-sv-o1" :class="{ 'sy-focus-flash': flashing === 'deploy' }">
            <ServerJobSection ref="jobSection" :server="s" />
          </SectionCard>

          <!-- 概况 -->
          <SectionCard id="sec-overview" title="概况" class="sy-sv-o4" :class="{ 'sy-focus-flash': flashing === 'overview' }">
            <dl class="sy-sv-facts text-body-sm">
              <dt>地址</dt>
              <dd class="mono sy-break">
                {{ serverDisplayAddress(s) }}
              </dd>
              <dt>SSH</dt>
              <dd>
                <span class="mono sy-break">{{ s.sshUser }}@{{ s.host }}:{{ s.sshPort }}</span>
                <div class="text-caption text-sy-faint">
                  {{ s.hasCredentials ? '已保存凭据' : '未保存凭据' }}{{ s.sshViaName ? `，经由 ${s.sshViaName} 连接` : '' }}
                </div>
              </dd>
              <dt>系统</dt>
              <dd>
                {{ [s.os, s.arch].filter(Boolean).join(' · ') || '—' }}
                <div v-if="s.singBoxVersion" class="mono text-caption text-sy-faint">
                  sing-box {{ s.singBoxVersion }}
                </div>
              </dd>
              <dt>部署时间</dt>
              <dd>{{ s.deployedAt ? formatTime(s.deployedAt) : '未部署' }}</dd>
              <dt>上报状态</dt>
              <dd>{{ s.enabled ? (online ? '在线' : '离线') : '已停用' }}</dd>
              <template v-if="source">
                <dt>状态来源</dt>
                <dd>
                  <span class="sy-num">{{ source.text }}</span>
                  <div class="text-caption text-sy-faint">
                    {{ source.title }}
                  </div>
                </dd>
              </template>
              <dt>指纹</dt>
              <dd class="mono sy-break text-caption text-sy-muted">
                {{ formatFingerprint(s.hostKeyFingerprint) }}
              </dd>
            </dl>
            <a-alert v-if="report" :type="report.level" show-icon class="mt-4" :title="report.title" :description="report.text">
              <template v-if="report.key === 'report-none'" #action>
                <a-button size="small" :disabled="busyJob || jobSection?.mode === 'run'" @click="startJob('deploy')">
                  {{ serverDeployLabel(s) }}
                </a-button>
              </template>
              <template v-else-if="report.key === 'report-off'" #action>
                <RouterLink :to="{ name: 'system', query: { focus: 'subscriptionBaseUrl' } }">
                  去填订阅地址
                </RouterLink>
              </template>
            </a-alert>
            <div v-if="isNat(s)" class="grid gap-2 mt-4">
              <div class="text-body-sm font-500">
                服务商后台要有这些端口映射
              </div>
              <NatMappings :rows="serverNatMappings(s)" />
            </div>
            <a-alert v-else-if="s.securityGroupPorts" type="info" show-icon class="mt-4" :title="securityGroupAlert(s.securityGroupPorts)" />
          </SectionCard>
        </div>

        <div class="sy-sv-main">
          <!-- 出口协议 -->
          <SectionCard
            id="sec-protocols"
            title="出口协议"
            class="sy-sv-o2"
            :description="editingProtocols ? '改完点「保存并部署」，或先只保存' : exit ? '每个协议生成一个节点，可以分享给别人' : '还没有出口协议，现在只做中转'"
            :class="{ 'sy-focus-flash': flashing === 'protocols' }"
          >
            <template v-if="!editingProtocols" #extra>
              <a-button size="small" :disabled="busyJob" @click="editingProtocols = true">
                {{ exit ? '修改协议' : '添加出口协议' }}
              </a-button>
            </template>
            <ProtocolsEditor v-if="editingProtocols" ref="protocolsEditor" :server="s" @cancel="cancelProtocols" @saved="onProtocolsSaved" />
            <div v-else-if="exit" class="grid gap-4">
              <GeneratedNodesList :server="s" @share="openShare" />
              <div class="grid gap-1.5 sy-sv-sub">
                <div class="text-body font-500">
                  经过哪台中转
                </div>
                <div class="text-caption text-sy-muted">
                  选了中转机后，生成的节点会先连到中转机，再由它连到这台服务器。经过 Switchyard 上网的设备立即生效。订阅用户要等中转机重新部署一次（保存了 SSH 凭据会自动进行，否则请到它的页面点「立即部署」），然后更新订阅。
                </div>
                <a-select
                  :value="s.viaRelayId ?? 0"
                  class="w-full"
                  :loading="busy === 'via'"
                  :options="viaOptions"
                  aria-label="经过哪台中转"
                  @update:value="(v: any) => patch('via', { viaRelayId: v ? Number(v) : null })"
                />
                <div v-if="s.viaRelayId" class="grid gap-1.5 mt-2">
                  <div class="text-body font-500">
                    也经过这些中转
                  </div>
                  <div class="text-caption text-sy-muted">
                    {{ viaExtraHint() }}
                  </div>
                  <ul v-if="extraRows.length" class="sy-sv-extras" aria-label="额外中转">
                    <li v-for="x in extraRows" :key="x.id" class="sy-sv-extra">
                      <div class="min-w-0 flex-1">
                        <div class="sy-row min-w-0 gap-2">
                          <RouterLink :to="{ name: 'server', params: { id: String(x.id) } }" class="text-body font-500 truncate">
                            {{ x.name }}
                          </RouterLink>
                          <span v-if="x.state" class="sy-chip" :class="x.state.status === 'ok' ? 'sy-chip-ok' : x.state.status === 'warn' ? 'sy-chip-warn' : x.state.status === 'bad' ? 'sy-chip-bad' : ''">{{ x.state.pill }}</span>
                        </div>
                        <div v-if="x.nat" class="text-caption text-sy-faint">
                          NAT 机器：每个协议要占用它一个转发端口
                        </div>
                      </div>
                      <a-popconfirm
                        :title="`「节点」页和订阅里「· 经 ${x.name}」的节点会被删除`"
                        ok-text="去掉"
                        cancel-text="取消"
                        @confirm="removeExtra(x.id)"
                      >
                        <a-button size="small" type="text" danger :loading="busy === 'extra'" :aria-label="`去掉额外中转 ${x.name}`">
                          去掉
                        </a-button>
                      </a-popconfirm>
                    </li>
                  </ul>
                  <a-select
                    v-if="extraChoices.length"
                    :key="extraPickKey"
                    class="w-full"
                    placeholder="再加一条中转"
                    :loading="busy === 'extra'"
                    :disabled="busy === 'extra'"
                    :options="extraChoices"
                    aria-label="再加一条中转"
                    @update:value="addExtra"
                  />
                  <div v-else-if="extraRows.length >= MAX_VIA_EXTRAS" class="text-caption text-sy-faint">
                    已经加满 {{ MAX_VIA_EXTRAS }} 台额外中转，不能再加了
                  </div>
                  <div v-else-if="!extraRows.length" class="text-caption text-sy-faint">
                    没有别的开启了中转功能的服务器可以加
                  </div>
                </div>
                <div v-if="s.viaRelayId" class="sy-row justify-between gap-3 mt-2">
                  <div class="min-w-0">
                    <div class="text-body font-500">
                      同时保留直连节点
                    </div>
                    <div class="text-caption text-sy-muted">
                      {{ keepDirectHint(s) }}
                    </div>
                  </div>
                  <a-switch :checked="s.keepDirect ?? true" :loading="busy === 'direct'" aria-label="同时保留直连节点" @change="(v: any) => patch('direct', { keepDirect: !!v })" />
                </div>
              </div>
            </div>
            <div v-else class="text-body-sm text-sy-muted">
              添加协议后，这台服务器就能直接当出口用。
            </div>
          </SectionCard>

          <!-- 中转 -->
          <SectionCard id="sec-relay" title="中转" class="sy-sv-o3" :class="{ 'sy-focus-flash': flashing === 'relay' }">
            <div class="grid gap-4">
              <div class="sy-row justify-between gap-3">
                <div class="min-w-0">
                  <div class="text-body font-500">
                    中转功能
                  </div>
                  <div class="text-caption text-sy-muted">
                    开启后可以让你的其它节点经由这台服务器连接（SS2022，占用一个端口）。改动后需要重新部署。
                  </div>
                </div>
                <a-switch
                  :checked="relayRole"
                  :disabled="!exit"
                  :loading="busy === 'role'"
                  aria-label="中转功能"
                  @change="(v: any) => patch('role', { roleRelay: !!v })"
                />
              </div>
              <template v-if="relayRole">
                <div class="text-body-sm">
                  中转地址：<span class="mono">{{ s.listenPort ? relayDisplayAddress(s) : '部署后分配端口' }}</span>
                </div>
                <div v-if="forwards.length" class="grid gap-1 text-body-sm">
                  <div>转发端口（给 Quantumult X、Shadowrocket 和分享链接用，TCP+UDP）：</div>
                  <div v-for="f in forwards" :key="f.tag" class="text-sy-muted">
                    <template v-if="f.port">
                      <span class="mono">{{ f.publicPort }}</span> → {{ f.label }}
                    </template>
                    <span v-else class="text-sy-warn">{{ f.label }}：没有空闲端口，{{ hasPortRange(s) ? '请把「放行的端口区间」放大' : '请在「NAT 端口」里多填一个' }}后重新部署</span>
                  </div>
                  <div v-if="subPortsRecheckNote(s, forwards)" class="text-sy-faint">
                    {{ subPortsRecheckNote(s, forwards) }}
                  </div>
                </div>
                <div v-if="portRangeSummary(s)" class="text-body-sm text-sy-muted">
                  {{ portRangeSummary(s) }}，转发端口和订阅中转的端口都从这里面选
                </div>
                <div class="sy-row text-body-sm text-sy-muted">
                  经中转延迟 <LatencyBadge :ms="s.deployedAt ? s.lastDelayMs : null" />
                </div>
                <template v-if="!pickingNodes">
                  <div class="text-body-sm">
                    {{ chained.length ? `${chained.length} 个节点经由它：${chained.slice(0, 5).map(n => n.name).join('、')}${chained.length > 5 ? '…' : ''}` : '还没有节点经由它' }}
                  </div>
                  <div>
                    <a-button @click="pickingNodes = true">
                      选择经由它的节点
                    </a-button>
                  </div>
                </template>
                <div v-else class="sy-sv-picker">
                  <div class="text-body font-500 mb-2">
                    选择经由「{{ s.name }}」的节点
                  </div>
                  <WizardNodesStep :relay="s" skip-text="取消" @skip="pickingNodes = false" @done="onNodesDone" />
                </div>
              </template>
            </div>
          </SectionCard>

          <!-- 设置: one row per setting, the control on the right when there is room -->
          <SectionCard id="sec-settings" title="设置" description="下次部署时生效" class="sy-sv-o5" :class="{ 'sy-focus-flash': flashing === 'settings' }">
            <div class="sy-sv-rows">
              <div class="sy-sv-row">
                <div class="min-w-0">
                  <div class="text-body font-500">
                    自动放行服务器防火墙端口
                  </div>
                  <div class="text-caption text-sy-muted">
                    ufw / firewalld
                  </div>
                </div>
                <a-switch :checked="s.firewallAuto ?? true" :loading="busy === 'fw'" aria-label="自动放行服务器防火墙端口" @change="(v: any) => patch('fw', { firewallAuto: !!v })" />
              </div>
              <div v-if="exit" class="sy-sv-row">
                <div class="min-w-0">
                  <div class="text-body font-500">
                    允许访问服务器所在的内网
                  </div>
                  <div class="text-caption text-sy-muted">
                    一般不需要；关闭更安全
                  </div>
                </div>
                <a-switch :checked="!!s.exitAllowPrivate" :loading="busy === 'priv'" aria-label="允许访问服务器所在的内网" @change="(v: any) => patch('priv', { exitAllowPrivate: !!v })" />
              </div>
              <div class="grid gap-2 min-w-0">
                <NatPortsField v-model:nat="natOn" v-model:text="natText" :ssh-port="s.sshPort" :disabled="busy === 'nat' || editingProtocols || busyJob" touched />
                <div v-if="editingProtocols" class="text-caption text-sy-muted">
                  正在修改协议，先保存或取消后再改端口
                </div>
                <template v-else-if="natDirty">
                  <div class="text-caption text-sy-muted">
                    保存后，不在可用端口里的协议会自动换到可用端口，然后需要重新部署。
                  </div>
                  <div class="sy-row gap-2">
                    <a-button type="primary" size="small" :loading="busy === 'nat'" :disabled="!!natProblem || busyJob" @click="saveNat">
                      保存
                    </a-button>
                    <a-button size="small" :disabled="busy === 'nat'" @click="resetNat">
                      撤销修改
                    </a-button>
                  </div>
                </template>
              </div>
              <div v-if="!natOn" class="sy-sv-field">
                <div class="min-w-0">
                  <div class="text-body font-500">
                    放行的端口区间
                  </div>
                  <div class="text-caption text-sy-muted">
                    云服务器安全组里已经放行的端口区间，比如 30000-30100。填了以后，面板自动选的端口（转发端口、订阅中转端口、新协议的端口）都会从这里面选。不填就随机选。
                  </div>
                </div>
                <div class="grid gap-2 min-w-0">
                  <a-input
                    v-model:value="rangeDraft"
                    class="mono"
                    placeholder="例如：30000-30100"
                    aria-label="放行的端口区间"
                    :status="rangeProblem ? 'error' : undefined"
                    :disabled="busy === 'range' || busyJob"
                    @press-enter="saveRange"
                  />
                  <div v-if="rangeProblem" class="text-caption text-sy-bad">
                    {{ rangeProblem }}
                  </div>
                  <template v-else-if="rangeDirty">
                    <div class="text-caption text-sy-muted">
                      保存后，转发端口和订阅中转如果不在区间里，下次部署时会自动换到区间里（订阅用户更新订阅即可）；已经在用的协议端口不会自动改。安全组规则请同时放行 TCP 和 UDP。
                    </div>
                    <div class="sy-row gap-2">
                      <a-button type="primary" size="small" :loading="busy === 'range'" :disabled="busyJob" @click="saveRange">
                        保存
                      </a-button>
                      <a-button size="small" :disabled="busy === 'range'" @click="rangeDraft = s.portRange ?? ''">
                        撤销修改
                      </a-button>
                    </div>
                  </template>
                  <a-alert v-if="rangeHint && !rangeDirty" type="info" show-icon :title="rangeHint" />
                </div>
              </div>
              <div v-if="exit" class="sy-sv-field">
                <div class="min-w-0">
                  <div class="text-body font-500">
                    出口 DNS
                  </div>
                  <div class="text-caption text-sy-muted">
                    这台服务器访问网站时用哪个 DNS 解析域名。现在：{{ exitDnsLabel(s.exitDns) }}
                  </div>
                </div>
                <div class="grid gap-2 min-w-0">
                  <ExitDnsField ref="dnsField" v-model="dnsDraft" :disabled="busy === 'dns'" />
                  <div v-if="dnsDirty" class="sy-row gap-2">
                    <a-button type="primary" size="small" :loading="busy === 'dns'" :disabled="!!dnsField?.problem" @click="saveDns">
                      保存
                    </a-button>
                    <a-button size="small" :disabled="busy === 'dns'" @click="dnsDraft = s.exitDns ?? ''">
                      撤销修改
                    </a-button>
                  </div>
                </div>
              </div>
            </div>
          </SectionCard>

          <!-- 套餐与流量: 购买与到期 and 流量额度 side by side when there is room -->
          <SectionCard id="sec-info" title="套餐与流量" description="只给你自己看的记录，改了不需要重新部署" class="sy-sv-o6" :class="{ 'sy-focus-flash': flashing === 'info' }">
            <div class="sy-sv-cq">
              <div class="sy-sv-split">
                <section class="sy-sv-part" aria-label="购买与到期">
                  <div class="text-body font-500">
                    购买与到期
                  </div>
                  <ServerInfoForm v-model:info="infoDraft" compact />
                  <div class="sy-row flex-wrap gap-2">
                    <a-button type="primary" :loading="busy === 'info'" :disabled="!infoDirty" @click="saveInfo">
                      保存
                    </a-button>
                    <a-button v-if="infoDirty" @click="resetInfo">
                      撤销修改
                    </a-button>
                    <span v-if="infoSaved && !infoDirty" class="text-caption text-sy-ok">已保存</span>
                    <a v-if="s.info?.renewUrl" :href="s.info.renewUrl" target="_blank" rel="noopener noreferrer" class="text-body-sm ml-auto">去续费 ↗</a>
                  </div>
                </section>
                <section class="sy-sv-part" aria-label="流量额度">
                  <div>
                    <div class="text-body font-500">
                      流量额度
                    </div>
                    <div class="text-caption text-sy-muted">
                      VPS 每月限流量时填上，快用完会提醒你。改了立即生效。
                    </div>
                  </div>
                  <a-alert v-if="quotaLoadFailed" type="warning" show-icon title="读取流量额度失败" />
                  <a-alert v-else-if="extras && !extras.statsEnabled" type="info" show-icon title="这台服务器没开「用量统计」" description="开启后（在 流量与用量 › 服务器 里）才统计它的流量；额度可以先填好。" />
                  <TrafficQuotaForm v-model="quotaDraft" compact />
                  <div class="sy-row flex-wrap gap-2">
                    <a-button type="primary" :loading="busy === 'quota'" :disabled="!quotaDirty || !!quotaProblem || quotaLoadFailed" @click="saveQuota">
                      保存流量额度
                    </a-button>
                    <span v-if="quotaSaved && !quotaDirty" class="text-caption text-sy-ok">已保存</span>
                    <RouterLink :to="{ name: 'usage', query: { tab: 'servers' } }" class="text-body-sm ml-auto">
                      查看本期流量 ›
                    </RouterLink>
                  </div>
                </section>
              </div>
            </div>
          </SectionCard>
        </div>
      </div>
      <!-- single small dialogs from the page (always mounted: they reset on open) -->
      <RelayEditModal v-if="editSeen" v-model:open="editOpen" :relay="s" />
      <AdoptLegacyModal v-model:open="adoptOpen" :server="s" @deploy="(_s, credentials) => startJob('deploy', { adoptLegacy: true, confirmed: true, credentials })" />
      <ServerDeleteModal v-if="exit" v-model:open="deleteOpen" :server="s" />
      <RelayDeleteModal v-else v-model:open="deleteOpen" :relay="s" />
      <ShareNodeModal v-model:open="shareOpen" :node-id="shareNode?.id ?? null" :node-name="shareNode?.name" />
    </template>
  </div>
</template>

<style scoped>
.sy-sv {
  width: 100%;
  max-width: 1280px;
  margin-inline: auto;
  display: grid;
  gap: 16px;
  min-width: 0;
}
.sy-sv-grid {
  display: grid;
  gap: 16px;
  align-items: start;
  min-width: 0;
}
.sy-sv-main,
.sy-sv-side {
  display: grid;
  gap: 16px;
  align-content: start;
  min-width: 0;
}
/* one column: the wrappers dissolve and the cards sort by reading order */
@media (max-width: 1099px) {
  .sy-sv-main,
  .sy-sv-side { display: contents; }
  .sy-sv-o1 { order: 1; }
  .sy-sv-o2 { order: 2; }
  .sy-sv-o3 { order: 3; }
  .sy-sv-o4 { order: 4; }
  .sy-sv-o5 { order: 5; }
  .sy-sv-o6 { order: 6; }
}
/* two columns: the short side column stays in view while the main one scrolls */
@media (min-width: 1100px) {
  .sy-sv-grid { grid-template-columns: minmax(0, 1fr) 340px; }
  .sy-sv-main { grid-column: 1; grid-row: 1; }
  .sy-sv-side {
    grid-column: 2;
    grid-row: 1;
    position: sticky;
    top: 16px;
    max-height: calc(100vh - 32px);
    overflow-y: auto;
    scrollbar-width: thin;
    /* room for the focus flash ring */
    padding: 4px;
    margin: -4px;
  }
}
/* deep links land below the sticky phone header */
.sy-sv :deep([id^='sec-']) { scroll-margin-top: 72px; }
.sy-sv-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  min-width: 0;
}
.sy-sv-chips:empty { display: none; }
/* 概况: aligned label / value rows */
.sy-sv-facts {
  display: grid;
  grid-template-columns: 56px minmax(0, 1fr);
  gap: 10px 12px;
  margin: 0;
}
.sy-sv-facts dt { color: var(--sy-muted); }
.sy-sv-facts dd { margin: 0; min-width: 0; color: var(--sy-fg); }
/* a sub-section inside a card */
.sy-sv-sub {
  padding-top: 16px;
  border-top: 1px solid var(--sy-line);
}
/* 设置: one setting per row, separated by lines */
.sy-sv-rows {
  container-type: inline-size;
  display: grid;
  gap: 16px;
  min-width: 0;
}
.sy-sv-rows > * + * {
  padding-top: 16px;
  border-top: 1px solid var(--sy-line);
}
.sy-sv-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-width: 0;
}
.sy-sv-field {
  display: grid;
  align-items: start;
  gap: 8px 24px;
  min-width: 0;
}
/* the control cell: rows keep their own height when the text beside it is taller */
.sy-sv-field > * { align-content: start; }
@container (min-width: 600px) {
  .sy-sv-field { grid-template-columns: minmax(0, 1fr) minmax(0, 320px); }
}
/* 套餐与流量: two parts side by side when the card is wide */
.sy-sv-cq {
  container-type: inline-size;
  min-width: 0;
}
.sy-sv-split {
  display: grid;
  gap: 20px;
  min-width: 0;
}
.sy-sv-part {
  display: grid;
  align-content: start;
  gap: 12px;
  min-width: 0;
}
.sy-sv-part + .sy-sv-part {
  padding-top: 20px;
  border-top: 1px solid var(--sy-line);
}
@container (min-width: 720px) {
  .sy-sv-split {
    grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
    gap: 24px;
  }
  .sy-sv-part + .sy-sv-part {
    padding-top: 0;
    border-top: 0;
    padding-left: 24px;
    border-left: 1px solid var(--sy-line);
  }
}
.sy-sv-extras {
  margin: 0;
  padding: 0;
  list-style: none;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  overflow: hidden;
}
.sy-sv-extra {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  padding: 8px 12px;
  border-top: 1px solid var(--sy-line);
}
.sy-sv-extra:first-child { border-top: 0; }
.sy-sv-picker {
  padding: 12px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  min-width: 0;
}
</style>
