<script setup lang="ts">
import type { InboundInput, LegacyInstall, Relay, RelayCredentials, RelayJob, RelayProbeFail, RelayProbeOk, DeployResult, ServerInfo } from '@/api/types'
import type { ServerMode } from '@/utils/servers'
import type { SshForm } from '@/utils/relay'
import type { ProbeFailure } from '@/utils/sshVia'
import type { RealityCheckFn } from './types'
import { CheckCircleFilled } from '@antdv-next/icons'
import { computed, nextTick, ref, shallowRef, useTemplateRef, watch } from 'vue'
import { useRouter } from 'vue-router'
import { ApiError, relaysApi, serversApi } from '@/api'
import RelayErrorAlert from '@/components/relays/RelayErrorAlert.vue'
import RelayJobPanel from '@/components/relays/RelayJobPanel.vue'
import WizardCheckStep from '@/components/relays/WizardCheckStep.vue'
import WizardSshStep from '@/components/relays/WizardSshStep.vue'
import AdvancedSection from '@/components/ui/AdvancedSection.vue'
import ChoiceCard from '@/components/ui/ChoiceCard.vue'
import ChoiceCardGroup from '@/components/ui/ChoiceCardGroup.vue'
import WizardShell from '@/components/ui/WizardShell.vue'
import { useServerCatalog } from '@/composables/useServerCatalog'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useStatusStore } from '@/stores/status'
import { assignNatPorts, natOpenPortsAlert, natPortProblems, natPublic, natRelayProblem, serverNatMappings } from '@/utils/natPorts'
import { credentialsOf, emptySshForm, natPortsOf, relayStatusMeta, sshFormProblem } from '@/utils/relay'
import { emptyServerInfo, hasServerInfo } from '@/utils/serverInfo'
import {
  defaultSelection,
  failureLabel,
  hasRelayRole,
  isEmail,
  isExitServer,
  legacyKindText,
  portProblems,
  portStateLines,
  securityGroupAlert,
  serverErrorHelp,
  serverPortSet,
  specFromEntry,
  specProblems,
  viaRelaysLabel,
} from '@/utils/servers'
import { sameMachine, SSH_VIA_RELAY_NOTE, sshViaOffer, sshViaUnreachable } from '@/utils/sshVia'
import GeneratedNodesList from './GeneratedNodesList.vue'
import NatMappings from './NatMappings.vue'
import PortFirewallStep from './PortFirewallStep.vue'
import ProtocolPicker from './ProtocolPicker.vue'
import ServerInfoForm from './ServerInfoForm.vue'
import DefaultExitPanel from './DefaultExitPanel.vue'
import ShareNodePanel from './ShareNodePanel.vue'
import ViaTrafficField from './ViaTrafficField.vue'

/**
 * 添加我的服务器 (v0.9): 用途 → 登录服务器 → 检查服务器 → 选择协议 → 端口与防火墙
 * → (中转+出口: 选择中转入口) → 部署 → 完成. 「只当中转机」 hands over to the old relay wizard.
 * SSH credentials live only in this component's state and are cleared when it opens / closes.
 */
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ relayOnly: [], created: [server: Relay], manage: [server: Relay], adopt: [server: Relay, credentials: RelayCredentials] }>()

const router = useRouter()
const relaysStore = useRelaysStore()
const nodesStore = useNodesStore()
const statusStore = useStatusStore()
const cat = useServerCatalog()

type StepKey = 'purpose' | 'ssh' | 'check' | 'protocols' | 'ports' | 'entry' | 'deploy' | 'done'
const STEP_TITLES: Record<StepKey, string> = {
  purpose: '用途',
  ssh: '登录服务器',
  check: '检查服务器',
  protocols: '选择协议',
  ports: '端口与防火墙',
  entry: '中转入口',
  deploy: '部署',
  done: '完成',
}

const mode = ref<ServerMode>('exit')
const alsoRelay = ref(false)
const stepKey = ref<StepKey>('purpose')
const stepKeys = computed<StepKey[]>(() => mode.value === 'chain'
  ? ['purpose', 'ssh', 'check', 'protocols', 'ports', 'entry', 'deploy', 'done']
  : ['purpose', 'ssh', 'check', 'protocols', 'ports', 'deploy', 'done'])
const steps = computed(() => stepKeys.value.map(k => ({ key: k, title: STEP_TITLES[k] })))
const current = computed(() => Math.max(0, stepKeys.value.indexOf(stepKey.value)))

// ---- exit server ----
const form = ref<SshForm>(emptySshForm())
/** v0.11 optional 购买与到期 notes, saved with the server */
const infoForm = ref<ServerInfo>(emptyServerInfo())
const formProblem = ref('')
const probe = shallowRef<RelayProbeOk | null>(null)
const probeError = shallowRef<ProbeFailure | null>(null)
const probing = ref(false)
const specs = ref<Record<string, InboundInput>>({})
const firewallAuto = ref(true)
const exitAllowPrivate = ref(false)
/** v0.28: an old Trojan install the probe step found (接管旧安装 can take it over) */
const legacy = shallowRef<LegacyInstall | null>(null)
const acmeEmail = ref('')
const lastProbedPorts = ref('')
/** mode exit with a server in 连接方式: the nodes go through it too */
const trafficVia = ref(true)

// ---- 中转入口 (mode chain) ----
const entryKind = ref<'existing' | 'new'>('existing')
const viaRelayId = ref<number | undefined>()
/** the entry preselected from 连接方式 (a different viaRelayId = picked by the user) */
const autoEntry = ref<number | undefined>()
const relayForm = ref<SshForm>(emptySshForm())
const relayFormProblem = ref('')
const relayProbe = shallowRef<RelayProbeOk | null>(null)
const relayProbeError = shallowRef<ProbeFailure | null>(null)
const relayProbing = ref(false)

// ---- records / deploy ----
const exitServer = shallowRef<Relay | null>(null)
const newRelay = shallowRef<Relay | null>(null)
const creds = shallowRef<RelayCredentials | null>(null)
const relayCreds = shallowRef<RelayCredentials | null>(null)
/** the relay created here that THIS attempt chains through (null = existing relay / none) — drives the deploy step */
const chainRelay = shallowRef<Relay | null>(null)
const saving = ref(false)
const saveError = ref<{ code: string, error: string, problems: string[] } | null>(null)
const relayReady = ref(false)
/** the entry relay was already deployed when 开始部署 was pressed (no relay job shown) */
const relaySkip = ref(false)
const exitJob = shallowRef<RelayJob | null>(null)
const exitReady = ref(false)
/** the exit service is installed and its nodes exist (even if not reachable from here yet) */
const exitDeployed = ref(false)
const deployKey = ref(0)
/** 「仍要覆盖」 on a host that another local record already deploys to */
const overrideExisting = ref(false)
/** 完成 step 「重新检测」 */
const retesting = ref(false)
const retestError = ref('')

function reset() {
  mode.value = 'exit'
  alsoRelay.value = false
  stepKey.value = 'purpose'
  form.value = emptySshForm()
  infoForm.value = emptyServerInfo()
  formProblem.value = ''
  probe.value = null
  probeError.value = null
  legacy.value = null
  acmeEmail.value = ''
  specs.value = {}
  firewallAuto.value = true
  exitAllowPrivate.value = false
  lastProbedPorts.value = ''
  trafficVia.value = true
  entryKind.value = 'existing'
  viaRelayId.value = undefined
  autoEntry.value = undefined
  relayForm.value = { ...emptySshForm(), saveCredentials: true }
  relayFormProblem.value = ''
  relayProbe.value = null
  relayProbeError.value = null
  exitServer.value = null
  newRelay.value = null
  chainRelay.value = null
  creds.value = null
  relayCreds.value = null
  saveError.value = null
  relayReady.value = false
  exitJob.value = null
  exitReady.value = false
  exitDeployed.value = false
  overrideExisting.value = false
  retesting.value = false
  retestError.value = ''
}
watch(open, (o) => {
  reset()
  if (o) {
    void relaysStore.ensure()
    void nodesStore.ensure()
    void cat.load().then(initSpecs)
  }
}, { immediate: true })

function initSpecs() {
  if (Object.keys(specs.value).length)
    return
  const next: Record<string, InboundInput> = {}
  for (const id of defaultSelection(cat.entries.value)) {
    const e = cat.byId(id)
    if (e)
      next[id] = specFromEntry(e)
  }
  specs.value = next
}

const specList = computed(() => Object.values(specs.value))
const roleRelay = computed(() => mode.value === 'exit' && alsoRelay.value)

/** the saved exit record (a deploy may have moved its ports) */
const liveExit = computed(() => (exitServer.value ? relaysStore.byId(exitServer.value.id) ?? exitServer.value : null))

// ---- v0.21 NAT machine: every port comes from the list typed at 登录服务器 ----
const natPorts = computed(() => natPortsOf(form.value))
const natCtx = computed(() => ({ ports: natPorts.value, sshPort: form.value.sshPort, roleRelay: roleRelay.value, relayPort: form.value.listenPort }))
const specNames = computed(() => specList.value.map(s => cat.byId(s.catalogId)?.short))
function fillNatPorts() {
  if (!natPorts.value.length)
    return
  // a saved relay port only changes with 重新部署; one kept from before the role was on gives way to a protocol
  const saved = liveExit.value
  const gives = saved?.roleRelay === false && specList.value.some(s => s.port === saved.listenPort)
  const a = assignNatPorts(specList.value, { ...natCtx.value, relayPort: saved ? (gives ? 0 : saved.listenPort) : form.value.listenPort })
  specList.value.forEach((s, i) => {
    s.port = a.ports[i]!
    s.portAuto = !s.port
  })
  if (roleRelay.value)
    form.value.listenPort = a.relayPort || null
}
// a saved record's relay port is picked by the server from what the protocols leave free: follow their ports
watch(() => specList.value.map(s => s.port).join(), () => {
  if (liveExit.value && stepKey.value === 'ports')
    fillNatPorts()
})
// switched back to a normal server: the usual ports again
watch(() => form.value.nat, (on, was) => {
  if (on || !was)
    return
  for (const s of specList.value) {
    s.port = cat.byId(s.catalogId)?.defaultPort || 0
    s.portAuto = !s.port
  }
  form.value.listenPort = null
})
/** the entry relay an earlier attempt created, when the form still names the same machine */
const savedEntry = computed(() => {
  const r = newRelay.value
  return r && r.host === relayForm.value.host.trim() && r.sshPort === relayForm.value.sshPort ? relaysStore.byId(r.id) ?? r : null
})
/** the port of the new entry relay (0 = random) */
const entryPort = computed(() => {
  const f = relayForm.value
  return f.nat
    ? assignNatPorts([], { ports: natPortsOf(f), sshPort: f.sshPort, roleRelay: true, relayPort: savedEntry.value?.listenPort }).relayPort
    : f.listenPort ?? 0
})
/** the forwards of the new entry relay (mode chain) */
const relayMappings = computed(() => {
  const f = relayForm.value
  const p = entryPort.value
  return f.nat && p ? [{ public: natPublic(natPortsOf(f), p), local: p, tcp: true, udp: true, names: ['中转'] }] : []
})

// relays usable as the entry of 中转+出口 (relay role, not this host)
const relayChoices = computed(() => relaysStore.relays.filter(r => hasRelayRole(r) && r.host !== form.value.host.trim()))
watch(relayChoices, (list) => {
  if (!list.length)
    entryKind.value = 'new'
}, { immediate: true })

// ---- 连接方式: the server the exit is logged in to through ----
const jump = computed(() => relaysStore.byId(form.value.sshViaId))
/** mode exit: the relay the generated nodes go through (home cannot dial this machine itself) */
const jumpRelayId = computed(() => (jump.value && hasRelayRole(jump.value) && trafficVia.value ? jump.value.id : null))
/** mode chain: that server is also the likely entry, unless the user picked one */
function preselectEntry() {
  if (viaRelayId.value !== autoEntry.value)
    return
  const id = relayChoices.value.find(r => r.id === form.value.sshViaId)?.id
  if (id && id !== autoEntry.value && !relayForm.value.host.trim())
    entryKind.value = 'existing'
  viaRelayId.value = autoEntry.value = id
}

// ---- same host as an existing record of this panel (one switchyard-relay service per host) ----
const existing = computed(() => relaysStore.relays.find(r => r.id !== exitServer.value?.id && sameMachine(r, form.value)) ?? null)
const existingRole = computed(() => (existing.value && isExitServer(existing.value) ? '出口服务器' : '中转机'))
watch(() => `${form.value.host}|${form.value.sshPort}`, () => {
  overrideExisting.value = false
})
function manageExisting() {
  const r = existing.value
  if (!r)
    return
  open.value = false
  emit('manage', r)
}
/** probe warnings with other_owner reworded: the local record is named in its own alert */
const checkProbe = computed<RelayProbeOk | null>(() => {
  const p = probe.value
  if (!p)
    return null
  const warnings = p.warnings.flatMap((w) => {
    if (w.code !== 'other_owner')
      return [w]
    if (existing.value)
      return []
    return [{ ...w, message: '这台服务器上已经有一个 Switchyard 部署的服务（可能来自另一个 Switchyard 面板）。继续部署会替换它，原来用它的节点或中转会失效。' }]
  })
  return { ...p, warnings }
})

// ---- probes ----
const sshStep = useTemplateRef<{ reveal: () => Promise<boolean> }>('sshStep')
const relaySshStep = useTemplateRef<{ reveal: () => Promise<boolean> }>('relaySshStep')
const formAlert = useTemplateRef<{ $el?: Element }>('formAlert')
async function revealFormProblem(step: { reveal: () => Promise<boolean> } | null) {
  if (await step?.reveal())
    return
  await nextTick()
  const el = formAlert.value?.$el
  if (el instanceof Element)
    el.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
}
const probeAlert = useTemplateRef<{ $el?: Element }>('probeAlert')
async function revealProbeError() {
  await nextTick()
  const el = probeAlert.value?.$el
  if (el instanceof Element)
    el.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
}

function sshBody(f: SshForm) {
  return {
    host: f.host.trim(),
    sshPort: f.sshPort,
    sshUser: f.sshUser.trim(),
    authType: f.authType,
    credentials: credentialsOf(f),
    hostKeyFingerprint: '',
    sshViaId: f.sshViaId || null,
  }
}
function portsKey() {
  return JSON.stringify(serverPortSet({ inbounds: specList.value.map(s => ({ port: s.port ?? 0, protocol: s.protocol ?? 'vless' })) }))
}
function realityTargets(): string[] {
  const out = new Set<string>()
  for (const s of specList.value) {
    const h = s.security === 'reality' ? s.realityTarget : s.protocol === 'shadowtls' ? s.handshakeSite : ''
    if (h)
      out.add(h.trim().toLowerCase())
  }
  return [...out]
}

function toFail(e: unknown): RelayProbeFail {
  return { ok: false, code: e instanceof ApiError ? e.code : '', error: e instanceof ApiError && e.problems.length ? e.problems.join('；') : e instanceof Error ? e.message : String(e) }
}

async function runProbe(retrust = false, quiet = false): Promise<boolean> {
  if (!quiet) {
    formProblem.value = sshFormProblem(form.value)
    if (formProblem.value) {
      void revealFormProblem(sshStep.value)
      return false
    }
  }
  // NAT machine: check the ports that will really be used, not the usual 443
  fillNatPorts()
  probing.value = true
  if (!quiet)
    probeError.value = null
  let ok = false
  const via = form.value.sshViaId
  try {
    const res = await serversApi.probe({
      ...sshBody(form.value),
      roleRelay: roleRelay.value,
      listenPort: roleRelay.value ? form.value.listenPort ?? 0 : 0,
      ports: serverPortSet({ inbounds: specList.value.map(s => ({ port: s.port ?? 0, protocol: s.protocol ?? 'vless' })) }),
      realityTargets: realityTargets(),
      ...(retrust ? { retrust: true } : {}),
    })
    if (res.ok) {
      probe.value = res
      lastProbedPorts.value = portsKey()
      ok = true
    }
    else if (!quiet) {
      probeError.value = { ...res, via }
    }
  }
  catch (e) {
    if (!quiet)
      probeError.value = { ...toFail(e), via }
  }
  finally {
    probing.value = false
  }
  if (probeError.value && !quiet)
    void revealProbeError()
  return ok
}

async function submitSsh(retrust = false) {
  if (!await runProbe(retrust))
    return
  stepKey.value = 'check'
  void detectLegacy()
}

/** best effort, next to the check step: the wizard works the same without an answer */
async function detectLegacy() {
  legacy.value = null
  const p = probe.value
  // the old clients use 443, which a NAT machine does not have
  if (!p || exitServer.value || natPorts.value.length)
    return
  try {
    const res = await serversApi.detectLegacy({ ...sshBody(form.value), hostKeyFingerprint: p.fingerprint })
    if (res.adoptable && res.legacy.domain && probe.value === p)
      legacy.value = res.legacy
  }
  catch {}
}

/** create the record without deploying; 接管旧安装 does the rest */
async function adoptLegacy() {
  const p = probe.value
  const l = legacy.value
  if (!p || !l)
    return
  const f = form.value
  const c = credentialsOf(f)
  saving.value = true
  saveError.value = null
  try {
    const s = (await serversApi.create({
      ...sshBody(f),
      name: f.name.trim() || f.host.trim(),
      hostKeyFingerprint: p.fingerprint,
      serverAddress: f.serverAddress.trim(),
      enabled: true,
      saveCredentials: f.saveCredentials,
      credentials: f.saveCredentials ? c : undefined,
      roleRelay: roleRelay.value,
      listenPort: roleRelay.value ? f.listenPort ?? 0 : 0,
      inbounds: [{ catalogId: 'trojan-domain', port: 443, domain: l.domain, acmeEmail: acmeEmail.value.trim() }],
      viaRelayId: mode.value === 'exit' ? jumpRelayId.value : null,
      ...(hasServerInfo(infoForm.value) ? { info: infoForm.value } : {}),
    })).server
    relaysStore.upsert(s)
    emit('created', s)
    open.value = false
    emit('adopt', s, c)
  }
  catch (e) {
    const err = e instanceof ApiError ? e : null
    saveError.value = { code: err?.code ?? '', error: e instanceof Error ? e.message : String(e), problems: err?.problems ?? [] }
  }
  finally {
    saving.value = false
  }
}

// 连不上 directly: offer one of 我的服务器 to connect through
const viaOffer = computed(() => sshViaOffer(probeError.value, relaysStore.relays, { ...form.value, id: exitServer.value?.id }))
function connectVia(id: number) {
  form.value.sshViaId = id
  void submitSsh()
}

const checkReality: RealityCheckFn = async (host) => {
  const res = await serversApi.probe({ ...sshBody(form.value), roleRelay: false, realityTargets: [host] })
  if (!res.ok)
    return { ok: false, ms: 0, detail: res.error }
  const r = res.reality?.find(x => x.host === host) ?? res.reality?.[0]
  return r ? { ok: r.ok, ms: r.ms, detail: r.detail } : { ok: false, ms: 0, detail: '服务器没有返回检测结果' }
}

async function runRelayProbe(retrust = false) {
  relayFormProblem.value = sshFormProblem(relayForm.value)
  if (relayFormProblem.value) {
    void relaySshStep.value?.reveal()
    return
  }
  if (relayForm.value.host.trim() === form.value.host.trim()) {
    relayFormProblem.value = '中转机要用另一台服务器（和出口服务器不能是同一台）'
    return
  }
  if (relayForm.value.nat && !entryPort.value) {
    relayFormProblem.value = natRelayProblem({ ports: natPortsOf(relayForm.value), sshPort: relayForm.value.sshPort, roleRelay: true })
    return
  }
  relayProbing.value = true
  relayProbeError.value = null
  relayProbe.value = null
  const via = relayForm.value.sshViaId
  try {
    const res = await relaysApi.probe({ ...sshBody(relayForm.value), listenPort: entryPort.value, ...(retrust ? { retrust: true } : {}) })
    if (res.ok)
      relayProbe.value = res
    else relayProbeError.value = { ...res, via }
  }
  catch (e) {
    relayProbeError.value = { ...toFail(e), via }
  }
  finally {
    relayProbing.value = false
  }
}

const relayViaOffer = computed(() => sshViaOffer(relayProbeError.value, relaysStore.relays, { ...relayForm.value, id: savedEntry.value?.id }))
function connectRelayVia(id: number) {
  relayForm.value.sshViaId = id
  void runRelayProbe()
}

// ---- step gates ----
const blocked = computed(() => !!probe.value?.blockers.length)
const realityResults = computed(() => probe.value?.reality ?? [])
const portLines = computed(() => portStateLines(probe.value?.ports, { oursFree: false }))
const protoProblems = computed(() => {
  if (!specList.value.length)
    return ['请至少选择一个协议']
  return specList.value.flatMap(s => specProblems(s))
})
const portErrors = computed(() => natPorts.value.length
  ? [...natPortProblems(specList.value, specNames.value, natCtx.value), natRelayProblem(natCtx.value)].filter(Boolean)
  : portProblems(specList.value.map(s => ({ port: s.port ?? 0, protocol: s.protocol ?? '', name: cat.byId(s.catalogId)?.short })), {
  sshPort: form.value.sshPort,
  relayPort: roleRelay.value ? form.value.listenPort : null,
}).filter(Boolean))
const entryReady = computed(() => entryKind.value === 'existing' ? !!viaRelayId.value : !!relayProbe.value && !relayProbe.value.blockers.length)

watch(stepKey, (k) => {
  if (k === 'ports')
    fillNatPorts()
  if (k === 'entry')
    preselectEntry()
  // entering 端口与防火墙: re-check the chosen ports when they changed since the last probe
  if (k === 'ports' && probe.value && portsKey() !== lastProbedPorts.value)
    void runProbe(false, true)
})

function goPurposeNext() {
  if (mode.value === 'relay') {
    open.value = false
    emit('relayOnly')
    return
  }
  stepKey.value = 'ssh'
}

// ---- create records, then deploy ----
function inboundsBody(): InboundInput[] {
  return specList.value.map(s => ({ ...s }))
}

async function createAndDeploy() {
  const p = probe.value
  if (!p || blocked.value)
    return
  const f = form.value
  const c = credentialsOf(f)
  saving.value = true
  saveError.value = null
  try {
    // 1. the new entry relay (mode chain)
    let via = mode.value === 'exit' ? jumpRelayId.value : null
    if (mode.value === 'chain') {
      if (entryKind.value === 'new') {
        const rp = relayProbe.value!
        const rf = relayForm.value
        const rc = credentialsOf(rf)
        // reuse the relay created by an earlier failed attempt only for the same host (换一台 → a new record)
        const prev = savedEntry.value
        const body = {
          name: rf.name.trim() || rf.host.trim(),
          host: rf.host.trim(),
          sshPort: rf.sshPort,
          sshUser: rf.sshUser.trim(),
          authType: rf.authType,
          hostKeyFingerprint: rp.fingerprint,
          serverAddress: rf.serverAddress.trim(),
          natPorts: natPortsOf(rf),
          sshViaId: rf.sshViaId || null,
          enabled: true,
          saveCredentials: rf.saveCredentials,
          ...(rf.saveCredentials ? { credentials: rc } : {}),
        }
        const r = prev
          ? (await relaysApi.update(prev.id, body)).relay
          : (await relaysApi.create({ ...body, listenPort: entryPort.value })).relay
        newRelay.value = r
        relaysStore.upsert(r)
        relayCreds.value = rc
        via = newRelay.value!.id
      }
      else {
        via = viaRelayId.value ?? null
      }
    }
    // 2. the exit server
    const base = {
      name: f.name.trim() || f.host.trim(),
      host: f.host.trim(),
      sshPort: f.sshPort,
      sshUser: f.sshUser.trim(),
      authType: f.authType,
      hostKeyFingerprint: p.fingerprint,
      serverAddress: f.serverAddress.trim(),
      natPorts: natPorts.value,
      sshViaId: f.sshViaId || null,
      enabled: true,
      saveCredentials: f.saveCredentials,
      ...(f.saveCredentials ? { credentials: c } : {}),
    }
    let s: Relay
    if (!exitServer.value) {
      s = (await serversApi.create({
        ...base,
        roleRelay: roleRelay.value,
        listenPort: roleRelay.value ? f.listenPort ?? 0 : 0,
        inbounds: inboundsBody(),
        viaRelayId: via,
        firewallAuto: firewallAuto.value,
        exitAllowPrivate: exitAllowPrivate.value,
        ...(hasServerInfo(infoForm.value) ? { info: infoForm.value } : {}),
      })).server
      emit('created', s)
    }
    else {
      // back from a failed deploy: the record exists (never deployed) — replace its protocols
      s = (await serversApi.update(exitServer.value.id, {
        ...base,
        roleRelay: roleRelay.value,
        inbounds: inboundsBody(),
        viaRelayId: via,
        firewallAuto: firewallAuto.value,
        exitAllowPrivate: exitAllowPrivate.value,
      })).server
      // also when every field was cleared on the way back
      if (hasServerInfo(infoForm.value) || hasServerInfo(exitServer.value.info))
        s = (await serversApi.saveInfo(s.id, infoForm.value)).server
    }
    exitServer.value = s
    relaysStore.upsert(s)
    void statusStore.load()
    creds.value = c
    // only the relay this exit actually chains through gates / is deployed here
    const used = mode.value === 'chain' && newRelay.value && via === newRelay.value.id ? relaysStore.byId(newRelay.value.id) ?? newRelay.value : null
    chainRelay.value = used
    relaySkip.value = !!used && used.status === 'ready' && !used.pendingDeploy
    relayReady.value = !used || relaySkip.value
    exitJob.value = null
    exitReady.value = false
    deployKey.value++
    stepKey.value = 'deploy'
  }
  catch (e) {
    const err = e instanceof ApiError ? e : null
    saveError.value = { code: err?.code ?? '', error: e instanceof Error ? e.message : String(e), problems: err?.problems ?? [] }
  }
  finally {
    saving.value = false
  }
}

const liveRelay = computed(() => (chainRelay.value ? relaysStore.byId(chainRelay.value.id) ?? chainRelay.value : null))
const exitResult = computed(() => (exitJob.value?.result && 'listenPort' in exitJob.value.result ? exitJob.value.result as DeployResult : null))

/** installed (succeeded, or only unreachable from here): the nodes exist, 完成 is reachable */
function onExitDeployed(j: RelayJob) {
  exitJob.value = j
  exitDeployed.value = true
  void nodesStore.load()
  if (exitServer.value)
    void relaysStore.refresh(exitServer.value.id)
}

// 完成 with a warning: 「重新检测」 after opening the security group
async function retestExit() {
  const s = exitServer.value
  if (!s)
    return
  retesting.value = true
  retestError.value = ''
  try {
    const res = await serversApi.test(s.id)
    relaysStore.upsert(res.server)
    void nodesStore.load()
    if (res.tcp.ok || res.inbounds.some(i => i.delayMs >= 0))
      exitReady.value = true
    else retestError.value = failureLabel(res.inbounds.find(i => i.error)?.error || res.tcp.error)
  }
  catch (e) {
    retestError.value = e instanceof Error ? e.message : String(e)
  }
  finally {
    retesting.value = false
  }
}

// ---- 完成 ----
// v0.18: share and 设为默认出口 are shown inline on this step (no modal on top of the wizard)
/** 连接方式 is another server: why home cannot reach this one ('' = the usual advice) */
const viaAdvice = computed(() => (liveExit.value ? sshViaUnreachable(liveExit.value, relaysStore.byId(liveExit.value.sshViaId ?? 0)) : ''))
const generatedIds = computed(() => (liveExit.value?.inbounds ?? []).map(i => i.nodeId).filter((x): x is number => !!x))
const shareChoices = computed(() => (liveExit.value?.inbounds ?? []).filter(i => !!i.nodeId).map(i => ({
  value: i.nodeId!,
  label: nodesStore.nodes.find(n => n.id === i.nodeId)?.name || i.nodeName || i.label,
})))
const sharePicked = ref<number | null>(null)
/** the node whose share links are shown: the picked one, else the first generated node */
const shareNodeId = computed(() => (sharePicked.value && generatedIds.value.includes(sharePicked.value) ? sharePicked.value : generatedIds.value[0] ?? null))
const shareBox = useTemplateRef<HTMLElement>('shareBox')
const defaultOpen = ref(false)
const defaultBox = useTemplateRef<HTMLElement>('defaultBox')
watch(open, () => {
  sharePicked.value = null
  defaultOpen.value = false
})
async function openShare(id: number) {
  sharePicked.value = id
  await nextTick()
  shareBox.value?.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
}
async function toggleDefault() {
  defaultOpen.value = !defaultOpen.value
  if (defaultOpen.value) {
    await nextTick()
    defaultBox.value?.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
  }
}

function goRules() {
  open.value = false
  void router.push({ name: 'rules' })
}

const title = computed(() => exitServer.value ? `添加我的服务器 · ${exitServer.value.name}` : '添加我的服务器')
// one width for every step (a dialog that changes width between steps jumps)
const WIDTH = 820
</script>

<template>
  <WizardShell v-model:open="open" :title="title" :steps="steps" :current="current" :width="WIDTH">
    <!-- 1. 用途 -->
    <template v-if="stepKey === 'purpose'">
      <div class="text-title mb-3">
        这台服务器用来做什么？
      </div>
      <ChoiceCardGroup v-model="mode" aria-label="服务器用途">
        <ChoiceCard value="exit" title="直接当出口" badge="推荐" description="家里设备的流量从这台服务器出去。买了海外 VPS 的大多数人选这个。" />
        <ChoiceCard value="chain" title="中转 + 出口（一条龙）" description="直连这台服务器线路不好时，用另一台线路好的服务器做入口，最后从这台出去。" />
        <ChoiceCard value="relay" title="只当中转机" description="只负责转发，出口用你已有的机场节点。" />
      </ChoiceCardGroup>
      <AdvancedSection v-if="mode === 'exit'" storage-key="server-purpose" title="高级" class="mt-3">
        <a-checkbox v-model:checked="alsoRelay">
          同时开启中转功能
        </a-checkbox>
        <div class="text-caption text-sy-faint mt-1">
          开启后，这台服务器还能给你的其它节点做中转（多占一个端口）。
        </div>
      </AdvancedSection>
    </template>

    <!-- 2. 登录服务器 -->
    <template v-else-if="stepKey === 'ssh'">
      <div class="text-body-sm text-sy-muted mb-4">
        填你买的 VPS 的 IP 和 root 密码（或密钥）。只用于安装和管理服务，默认不保存；勾选「保存凭据」后加密保存在本机。支持带 systemd 的 Linux（x86_64 / arm64）。
      </div>
      <WizardSshStep ref="sshStep" v-model="form" :self-id="exitServer?.id" :error-code="probeError?.code" @submit="submitSsh()">
        <template v-if="jump && mode === 'exit'" #via>
          <ViaTrafficField v-model="trafficVia" :jump="jump" :also-relay="alsoRelay" class="-mt-2 mb-5" />
        </template>
      </WizardSshStep>
      <AdvancedSection storage-key="server-info" title="购买与到期（可选）" class="mt-3">
        <div class="text-caption text-sy-muted mb-3">
          记下服务商、费用、到期日期和续费网址，到期前会提醒你。以后也可以在服务器详情里改。
        </div>
        <ServerInfoForm v-model:info="infoForm" />
      </AdvancedSection>
      <a-alert v-if="formProblem" ref="formAlert" type="warning" show-icon :title="formProblem" class="mt-2" />
      <RelayErrorAlert
        v-if="probeError"
        ref="probeAlert"
        class="mt-2"
        :code="probeError.code"
        :error="probeError.error"
        :hint="probeError.hint"
        :fingerprint="probeError.fingerprint"
        :expected-fingerprint="probeError.expectedFingerprint"
        :retrusting="probing"
        :via="!!probeError.via"
        @retrust="submitSsh(true)"
      >
        <template v-if="viaOffer" #default>
          <div>
            <a-button size="small" type="primary" :loading="probing" @click="connectVia(viaOffer.id)">
              改为经由 {{ viaOffer.name }} 连接
            </a-button>
          </div>
        </template>
      </RelayErrorAlert>
    </template>

    <!-- 3. 检查服务器 -->
    <template v-else-if="stepKey === 'check' && checkProbe">
      <a-alert v-if="existing" :type="overrideExisting ? 'warning' : 'error'" show-icon class="mb-4">
        <template #title>
          这台服务器已经在「{{ existing.name }}」里了（{{ existingRole }}）
        </template>
        <template #description>
          <div class="grid gap-2 text-body-sm">
            <span>一台服务器上只能运行一套 Switchyard 服务。继续部署会覆盖「{{ existing.name }}」，它的{{ existingRole === '出口服务器' ? '节点' : '中转' }}会立刻失效。想加协议请直接修改它。</span>
            <div class="flex flex-wrap items-center gap-2">
              <a-button type="primary" size="small" @click="manageExisting">
                {{ existingRole === '出口服务器' ? '去修改它的协议' : '去修改这台中转机' }}
              </a-button>
              <a-checkbox v-model:checked="overrideExisting">
                我知道，仍要覆盖
              </a-checkbox>
            </div>
          </div>
        </template>
      </a-alert>
      <a-alert v-if="legacy && !existing" type="info" show-icon class="mb-4" :title="`发现旧的 Trojan 安装：${legacyKindText(legacy.kind)}`">
        <template #description>
          <div class="grid gap-2 text-body-sm">
            <span>域名 <span class="mono">{{ legacy.domain }}</span>。可以直接接管：不用重装，原来的客户端不用改，切换时断开几秒，不成功会自动恢复。</span>
            <a-space-compact class="w-full max-w-[360px]">
              <a-input v-model:value="acmeEmail" placeholder="邮箱（申请证书用）" aria-label="邮箱" :status="acmeEmail && !isEmail(acmeEmail) ? 'error' : undefined" />
              <a-button type="primary" :loading="saving" :disabled="!isEmail(acmeEmail)" @click="adoptLegacy">
                接管旧安装
              </a-button>
            </a-space-compact>
            <span v-if="mode === 'chain'">接管后节点先直连，要经过中转的话，到服务器详情的「出口协议」里选。</span>
            <span v-if="saveError" class="text-sy-bad">{{ [saveError.error, ...saveError.problems].join('；') }}</span>
            <span class="text-sy-muted">不想接管就点下面的按钮继续，新协议要避开旧服务占用的 443 端口。</span>
          </div>
        </template>
      </a-alert>
      <WizardCheckStep :probe="checkProbe" :hide-relay-port="!roleRelay" :known-as="existing?.name">
        <div v-if="portLines.length || realityResults.length" class="sy-lines">
          <div v-for="l in portLines" :key="l.text" class="sy-row text-body-sm" :class="l.ok ? 'text-sy-ok' : 'text-sy-warn'">
            <CheckCircleFilled v-if="l.ok" />
            <span>{{ l.text }}</span>
          </div>
          <div v-for="r in realityResults" :key="r.host" class="text-body-sm" :class="r.ok ? 'text-sy-ok' : 'text-sy-warn'">
            {{ r.ok ? `服务器可以访问 ${r.host}（TLS 1.3，${r.ms}ms），可以做 Reality 伪装网站` : `服务器访问不到 ${r.host}，Reality 会连不上，下一步请换一个伪装网站` }}
          </div>
        </div>
      </WizardCheckStep>
      <!-- again here: 「改为经由 X 连接」 comes straight to this step -->
      <ViaTrafficField v-if="jump && mode === 'exit'" v-model="trafficVia" :jump="jump" :also-relay="alsoRelay" class="mt-4" />
    </template>

    <!-- 4. 选择协议 -->
    <template v-else-if="stepKey === 'protocols'">
      <a-alert v-if="cat.error.value" type="error" show-icon :title="`协议列表加载失败：${cat.error.value}`" class="mb-3" />
      <a-skeleton v-else-if="!cat.catalog.value" active :paragraph="{ rows: 6 }" />
      <ProtocolPicker
        v-else
        v-model="specs"
        :entries="cat.entries.value"
        :unsupported="cat.catalog.value.unsupported"
        :check-reality="checkReality"
        hide-port
      />
    </template>

    <!-- 5. 端口与防火墙 -->
    <template v-else-if="stepKey === 'ports'">
      <PortFirewallStep
        v-model:firewall-auto="firewallAuto"
        v-model:exit-allow-private="exitAllowPrivate"
        :specs="specList"
        :labels="specList.map(s => cat.byId(s.catalogId)?.short ?? '')"
        :ssh-port="form.sshPort"
        :relay-port="form.listenPort"
        :role-relay="roleRelay"
        :firewall="probe?.system.firewall"
        :port-states="probe?.ports"
        :rechecking="probing"
        :nat-ports="natPorts"
        :relay-port-editable="!exitServer"
        @update:relay-port="(v: number) => (form.listenPort = v || null)"
        :ours-free="false"
        @recheck="runProbe(false, true)"
      />
      <a-alert v-if="saveError && mode !== 'chain'" type="error" show-icon :title="saveError.error" class="mt-3">
        <template v-if="saveError.problems.length || serverErrorHelp(saveError.code)" #description>
          <div class="text-body-sm">
            {{ serverErrorHelp(saveError.code) }}
          </div>
          <ul v-if="saveError.problems.length" class="m-0 pl-4">
            <li v-for="x in saveError.problems" :key="x">
              {{ x }}
            </li>
          </ul>
        </template>
      </a-alert>
    </template>

    <!-- 6. 中转入口 (mode chain) -->
    <template v-else-if="stepKey === 'entry'">
      <div class="text-body-sm text-sy-muted mb-3">
        家里的流量先到中转机，再由中转机连到「{{ form.name || form.host }}」出去。中转机最好选离你近、线路好的服务器。
      </div>
      <a-radio-group v-model:value="entryKind" class="grid! gap-3 w-full">
        <div class="sy-entry" :class="{ 'sy-entry--on': entryKind === 'existing' }">
          <a-radio value="existing" :disabled="!relayChoices.length">
            用已有的中转机
          </a-radio>
          <div v-if="!relayChoices.length" class="text-caption text-sy-faint mt-1 ml-6">
            还没有中转机
          </div>
          <a-select
            v-else-if="entryKind === 'existing'"
            v-model:value="viaRelayId"
            class="w-full mt-2"
            placeholder="选择中转机"
            :options="relayChoices.map(r => ({ value: r.id, label: `${r.name}（${relayStatusMeta(r.status).label}）` }))"
          />
        </div>
        <div class="sy-entry" :class="{ 'sy-entry--on': entryKind === 'new' }">
          <a-radio value="new">
            再添加一台中转机
          </a-radio>
          <div v-if="entryKind === 'new'" class="mt-3">
            <template v-if="!relayProbe">
              <WizardSshStep ref="relaySshStep" v-model="relayForm" :self-id="savedEntry?.id" :error-code="relayProbeError?.code" @submit="runRelayProbe()">
                <template v-if="relayForm.sshViaId" #via>
                  <div class="text-caption text-sy-warn -mt-2 mb-5">
                    {{ SSH_VIA_RELAY_NOTE }}
                  </div>
                </template>
              </WizardSshStep>
              <a-alert v-if="relayFormProblem" type="warning" show-icon :title="relayFormProblem" class="mt-2" />
              <RelayErrorAlert
                v-if="relayProbeError"
                class="mt-2"
                :code="relayProbeError.code"
                :error="relayProbeError.error"
                :hint="relayProbeError.hint"
                :fingerprint="relayProbeError.fingerprint"
                :expected-fingerprint="relayProbeError.expectedFingerprint"
                :retrusting="relayProbing"
                :via="!!relayProbeError.via"
                @retrust="runRelayProbe(true)"
              >
                <template v-if="relayViaOffer" #default>
                  <div>
                    <a-button size="small" type="primary" :loading="relayProbing" @click="connectRelayVia(relayViaOffer.id)">
                      改为经由 {{ relayViaOffer.name }} 连接
                    </a-button>
                  </div>
                </template>
              </RelayErrorAlert>
              <div class="flex justify-end mt-2">
                <a-button type="primary" :loading="relayProbing" @click="runRelayProbe()">
                  连接中转机
                </a-button>
              </div>
            </template>
            <template v-else>
              <WizardCheckStep :probe="relayProbe" />
              <div v-if="relayForm.sshViaId" class="text-caption text-sy-warn mt-3">
                {{ SSH_VIA_RELAY_NOTE }}
              </div>
              <div v-if="relayMappings.length" class="grid gap-2 mt-3">
                <div class="text-body font-500">
                  在服务商后台添加这个端口映射
                </div>
                <NatMappings :rows="relayMappings" />
              </div>
              <div class="flex justify-end mt-2">
                <a-button size="small" @click="relayProbe = null">
                  换一台
                </a-button>
              </div>
            </template>
          </div>
        </div>
      </a-radio-group>
      <div class="text-caption text-sy-faint mt-3">
        以后可以在服务器详情的「经过哪台中转」里再加几台中转
      </div>
      <a-alert v-if="saveError" type="error" show-icon :title="saveError.error" class="mt-3">
        <template v-if="saveError.problems.length || serverErrorHelp(saveError.code)" #description>
          <div class="text-body-sm">
            {{ serverErrorHelp(saveError.code) }}
          </div>
          <ul v-if="saveError.problems.length" class="m-0 pl-4">
            <li v-for="x in saveError.problems" :key="x">
              {{ x }}
            </li>
          </ul>
        </template>
      </a-alert>
    </template>

    <!-- 7. 部署 -->
    <template v-else-if="stepKey === 'deploy' && liveExit">
      <div class="grid gap-5">
        <section v-if="liveRelay">
          <div class="text-title mb-2">
            1. 中转机「{{ liveRelay.name }}」
          </div>
          <div v-if="relaySkip" class="sy-row text-body-sm text-sy-ok">
            <CheckCircleFilled />
            <span>中转机已就绪</span>
          </div>
          <RelayJobPanel
            v-else
            :key="`r${deployKey}`"
            :relay="liveRelay"
            :credentials="relayCreds"
            auto-start
            show-back
            @back="stepKey = 'entry'"
            @ready="relayReady = true"
          />
        </section>
        <section>
          <div v-if="liveRelay" class="text-title mb-2">
            2. 出口服务器「{{ liveExit.name }}」
          </div>
          <div v-if="!relayReady" class="text-body-sm text-sy-muted">
            等中转机部署完成后自动开始…
          </div>
          <RelayJobPanel
            v-else
            :key="`e${deployKey}`"
            :relay="liveExit"
            :credentials="creds"
            exit
            :security-group-text="liveExit.securityGroupPorts"
            auto-start
            show-back
            @deployed="onExitDeployed"
            @ready="exitReady = true"
            @back="stepKey = 'protocols'"
          />
        </section>
      </div>
    </template>

    <!-- 8. 完成 -->
    <template v-else-if="stepKey === 'done' && liveExit">
      <div class="grid gap-4">
        <a-alert v-if="!exitReady" type="warning" show-icon>
          <template #title>
            节点已经生成，但暂时连不上「{{ liveExit.name }}」
          </template>
          <template #description>
            <div class="grid gap-2 text-body-sm">
              <span v-if="viaAdvice">{{ viaAdvice }}</span>
              <template v-else-if="liveExit.natPorts?.length">
                <span>{{ natOpenPortsAlert('') }}</span>
                <NatMappings :rows="serverNatMappings(liveExit)" />
                <span>加好后点「重新检测」。</span>
              </template>
              <span v-else>{{ securityGroupAlert(liveExit.securityGroupPorts || '') }} 放行后点「重新检测」。</span>
              <div class="flex flex-wrap items-center gap-2">
                <a-button type="primary" size="small" :loading="retesting" @click="retestExit">
                  重新检测
                </a-button>
                <router-link v-if="viaAdvice" :to="{ name: 'server', params: { id: liveExit.id } }">
                  打开详情页
                </router-link>
                <span v-if="retestError" class="text-sy-bad">仍然连不上：{{ retestError }}</span>
              </div>
            </div>
          </template>
        </a-alert>
        <div v-else class="sy-done">
          <CheckCircleFilled class="sy-done-icon" />
          <div class="min-w-0">
            <div class="text-title">
              「{{ liveExit.name }}」已经可以用了
            </div>
            <div class="text-body-sm text-sy-muted">
              每个协议生成了一个节点，已经出现在「节点」页。{{ viaRelaysLabel(liveExit) ? `连接会先${viaRelaysLabel(liveExit)}。` : '' }}
            </div>
          </div>
        </div>
        <GeneratedNodesList :server="liveExit" :results="exitResult?.inbounds" @share="openShare" />

        <section v-if="shareNodeId" ref="shareBox" class="sy-done-sec" aria-label="分享节点">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="text-body font-500">
              分享到手机或其他设备
            </div>
            <a-segmented
              v-if="shareChoices.length > 1"
              :value="shareNodeId"
              :options="shareChoices"
              size="small"
              class="sy-done-seg"
              @change="(v: unknown) => (sharePicked = Number(v))"
            />
          </div>
          <ShareNodePanel :node-id="shareNodeId" compact />
        </section>

        <section v-if="defaultOpen && generatedIds.length" ref="defaultBox" class="sy-done-sec" aria-label="设为设备默认出口">
          <div class="text-body font-500">
            设为设备默认出口
          </div>
          <DefaultExitPanel :node-ids="generatedIds" @done="defaultOpen = false" @cancel="defaultOpen = false" />
        </section>
        <div class="flex flex-wrap gap-2">
          <a-button v-if="!defaultOpen" type="primary" :disabled="!generatedIds.length" @click="toggleDefault">
            设为设备默认出口
          </a-button>
          <a-button @click="goRules">
            去添加分流规则
          </a-button>
        </div>
      </div>
    </template>

    <template #footer>
      <div class="flex flex-wrap items-center justify-end gap-2 w-full">
        <template v-if="stepKey === 'purpose'">
          <a-button @click="open = false">
            取消
          </a-button>
          <a-button type="primary" @click="goPurposeNext">
            {{ mode === 'relay' ? '继续（添加中转机）' : '下一步' }}
          </a-button>
        </template>
        <template v-else-if="stepKey === 'ssh'">
          <a-button @click="stepKey = 'purpose'">
            上一步
          </a-button>
          <a-button type="primary" :loading="probing" @click="submitSsh()">
            连接服务器
          </a-button>
        </template>
        <template v-else-if="stepKey === 'check'">
          <a-button @click="stepKey = 'ssh'">
            上一步
          </a-button>
          <a-button type="primary" :disabled="blocked || (!!existing && !overrideExisting)" @click="stepKey = 'protocols'">
            {{ probe?.trusted ? '下一步' : '是我的服务器，继续' }}
          </a-button>
        </template>
        <template v-else-if="stepKey === 'protocols'">
          <span v-if="protoProblems.length" class="text-body-sm text-sy-bad mr-auto truncate">{{ protoProblems[0] }}</span>
          <a-button @click="stepKey = 'check'">
            上一步
          </a-button>
          <a-button type="primary" :disabled="!!protoProblems.length" @click="stepKey = 'ports'">
            下一步
          </a-button>
        </template>
        <template v-else-if="stepKey === 'ports'">
          <a-button @click="stepKey = 'protocols'">
            上一步
          </a-button>
          <a-button v-if="mode === 'chain'" type="primary" :disabled="!!portErrors.length" @click="stepKey = 'entry'">
            下一步
          </a-button>
          <a-button v-else type="primary" :disabled="!!portErrors.length || blocked" :loading="saving" @click="createAndDeploy">
            开始部署
          </a-button>
        </template>
        <template v-else-if="stepKey === 'entry'">
          <a-button @click="stepKey = 'ports'">
            上一步
          </a-button>
          <a-button type="primary" :disabled="!entryReady" :loading="saving" @click="createAndDeploy">
            开始部署
          </a-button>
        </template>
        <template v-else-if="stepKey === 'deploy'">
          <a-button @click="open = false">
            关闭
          </a-button>
          <a-button type="primary" :disabled="!exitReady && !exitDeployed" @click="stepKey = 'done'">
            下一步：查看节点
          </a-button>
        </template>
        <template v-else>
          <a-button type="primary" @click="open = false">
            完成
          </a-button>
        </template>
      </div>
    </template>
  </WizardShell>
</template>

<style scoped>
.sy-lines {
  display: grid;
  gap: 4px;
  padding: 12px 16px;
  border-radius: var(--sy-radius-lg);
  background: var(--sy-sunken);
}
.sy-entry {
  padding: 12px 14px;
  border: 1px solid var(--sy-line-strong);
  border-radius: var(--sy-radius-lg);
  min-width: 0;
}
.sy-entry--on {
  border-color: var(--sy-accent);
}
.sy-done {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  padding: 14px 16px;
  border-radius: var(--sy-radius-lg);
  background: var(--sy-ok-soft);
}
.sy-done-sec {
  display: grid;
  gap: 12px;
  padding: 14px 16px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  min-width: 0;
}
.sy-done-seg {
  max-width: 100%;
  overflow-x: auto;
}
.sy-done-icon {
  font-size: 22px;
  color: var(--sy-ok);
  margin-top: 2px;
}
</style>
