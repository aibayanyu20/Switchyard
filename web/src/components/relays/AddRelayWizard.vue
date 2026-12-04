<script setup lang="ts">
import type { Relay, RelayCredentials, RelayProbeOk } from '@/api/types'
import type { SshForm } from '@/utils/relay'
import type { ProbeFailure } from '@/utils/sshVia'
import { computed, nextTick, ref, shallowRef, useTemplateRef, watch } from 'vue'
import { ApiError, relaysApi } from '@/api'
import { useRelaysStore } from '@/stores/relays'
import { useStatusStore } from '@/stores/status'
import NatMappings from '@/components/servers/NatMappings.vue'
import WizardShell from '@/components/ui/WizardShell.vue'
import { assignNatPorts, natPublic, natRelayProblem } from '@/utils/natPorts'
import { credentialsOf, emptySshForm, natPortsOf, sshFormProblem } from '@/utils/relay'
import { SSH_VIA_RELAY_NOTE, sshViaOffer } from '@/utils/sshVia'
import RelayErrorAlert from './RelayErrorAlert.vue'
import RelayJobPanel from './RelayJobPanel.vue'
import WizardCheckStep from './WizardCheckStep.vue'
import WizardNodesStep from './WizardNodesStep.vue'
import WizardSshStep from './WizardSshStep.vue'

/**
 * 添加中转机 (v0.8 on WizardShell): 连接服务器 → 确认服务器 (fingerprint + system) → 安装 → 选节点.
 * SSH credentials live only in this component's state and are cleared when it closes.
 */
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ created: [relay: Relay] }>()

const relaysStore = useRelaysStore()
const statusStore = useStatusStore()

const STEP_SSH = 0
const STEP_CHECK = 1
const STEP_DEPLOY = 2
const STEP_NODES = 3

const step = ref(STEP_SSH)
const form = ref<SshForm>(emptySshForm())
const probe = shallowRef<RelayProbeOk | null>(null)
const probeError = shallowRef<ProbeFailure | null>(null)
const formProblem = ref('')
const probing = ref(false)
const relay = shallowRef<Relay | null>(null)
const saving = ref(false)
const saveError = ref<{ error: string, problems: string[] } | null>(null)
/** credentials snapshot handed to the deploy panel (component state only) */
const creds = shallowRef<RelayCredentials | null>(null)
const deployKey = ref(0)
const deployListenPort = ref<number | undefined>()
const ready = ref(false)

function reset() {
  step.value = STEP_SSH
  // 保存凭据 is on by default here (UI default only; the API field is unchanged)
  form.value = { ...emptySshForm(), saveCredentials: true }
  probe.value = null
  probeError.value = null
  formProblem.value = ''
  relay.value = null
  saveError.value = null
  creds.value = null
  ready.value = false
}
// clear everything (including typed passwords) both when opening and closing
watch(open, reset, { immediate: true })

const steps = [
  { key: 'ssh', title: '连接服务器' },
  { key: 'check', title: '确认服务器' },
  { key: 'deploy', title: '安装' },
  { key: 'nodes', title: '选节点' },
]

// the error can render below the fold of the scrolling wizard body: bring it into view
const probeAlert = useTemplateRef<{ $el?: Element }>('probeAlert')
async function revealProbeError() {
  await nextTick()
  const el = probeAlert.value?.$el
  if (el instanceof Element)
    el.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
}

const liveRelay = computed(() => (relay.value ? relaysStore.byId(relay.value.id) ?? relay.value : null))

// v0.21 NAT machine: the relay port comes from the typed list (a deploy may have moved the saved one)
const natPorts = computed(() => natPortsOf(form.value))
const natPort = computed(() => (natPorts.value.length
  ? assignNatPorts([], { ports: natPorts.value, sshPort: form.value.sshPort, roleRelay: true, relayPort: liveRelay.value?.listenPort }).relayPort
  : 0))
const mappings = computed(() => (natPort.value
  ? [{ public: natPublic(natPorts.value, natPort.value), local: natPort.value, tcp: true, udp: true, names: ['中转'] }]
  : []))

async function runProbe(retrust = false) {
  formProblem.value = sshFormProblem(form.value)
  if (!formProblem.value && form.value.nat && !natPort.value)
    formProblem.value = natRelayProblem({ ports: natPorts.value, sshPort: form.value.sshPort, roleRelay: true })
  if (formProblem.value)
    return
  probing.value = true
  probeError.value = null
  const f = form.value
  const via = f.sshViaId
  try {
    const res = await relaysApi.probe({
      host: f.host.trim(),
      sshPort: f.sshPort,
      sshUser: f.sshUser.trim(),
      authType: f.authType,
      credentials: credentialsOf(f),
      hostKeyFingerprint: '',
      sshViaId: via || null,
      listenPort: natPort.value || (f.listenPort ?? relay.value?.listenPort ?? 0),
      ...(retrust ? { retrust: true } : {}),
    })
    if (res.ok) {
      probe.value = res
      step.value = STEP_CHECK
    }
    else {
      probeError.value = { ...res, via }
    }
  }
  catch (e) {
    probeError.value = { ok: false, code: e instanceof ApiError ? e.code : '', error: e instanceof ApiError && e.problems.length ? e.problems.join('；') : e instanceof Error ? e.message : String(e), via }
  }
  finally {
    probing.value = false
  }
  if (probeError.value)
    void revealProbeError()
}

// 连不上 directly: offer one of 我的服务器 to connect through
const viaOffer = computed(() => sshViaOffer(probeError.value, relaysStore.relays, { ...form.value, id: relay.value?.id }))
function connectVia(id: number) {
  form.value.sshViaId = id
  void runProbe()
}

const blocked = computed(() => !!probe.value?.blockers.length)

async function trustAndDeploy() {
  const p = probe.value
  if (!p || blocked.value)
    return
  const f = form.value
  const c = credentialsOf(f)
  saving.value = true
  saveError.value = null
  try {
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
    let r: Relay
    if (!relay.value) {
      r = (await relaysApi.create({ ...base, listenPort: natPort.value || (f.listenPort ?? 0) })).relay
      deployListenPort.value = undefined
      emit('created', r)
    }
    else {
      r = (await relaysApi.update(relay.value.id, base)).relay
      deployListenPort.value = !f.nat && f.listenPort && f.listenPort !== r.listenPort ? f.listenPort : undefined
    }
    relay.value = r
    relaysStore.upsert(r)
    void statusStore.load()
    creds.value = c
    ready.value = false
    deployKey.value++
    step.value = STEP_DEPLOY
  }
  catch (e) {
    saveError.value = { error: e instanceof Error ? e.message : String(e), problems: e instanceof ApiError ? e.problems : [] }
  }
  finally {
    saving.value = false
  }
}

const title = computed(() => relay.value ? `添加中转机 · ${relay.value.name}` : '添加中转机')
</script>

<template>
  <WizardShell v-model:open="open" :title="title" :steps="steps" :current="step" :width="step === STEP_NODES ? 820 : 720">

    <template v-if="step === STEP_SSH">
      <div class="text-body-sm text-sy-muted mb-4">
        填上你的 VPS 的 SSH 登录信息，面板会自动登录并装好中转服务。支持带 systemd 的 Linux（x86_64 / arm64）。
      </div>
      <WizardSshStep v-model="form" :self-id="relay?.id" :error-code="probeError?.code" @submit="runProbe()">
        <template v-if="form.sshViaId" #via>
          <div class="text-caption text-sy-warn -mt-2 mb-5">
            {{ SSH_VIA_RELAY_NOTE }}
          </div>
        </template>
      </WizardSshStep>
      <a-alert v-if="formProblem" type="warning" show-icon :title="formProblem" class="mt-2" />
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
        @retrust="runProbe(true)"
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

    <template v-else-if="step === STEP_CHECK && probe">
      <WizardCheckStep :probe="probe" />
      <!-- again here: 「改为经由 X 连接」 comes straight to this step -->
      <div v-if="form.sshViaId" class="text-caption text-sy-warn mt-4">
        {{ SSH_VIA_RELAY_NOTE }}
      </div>
      <div v-if="mappings.length" class="grid gap-2 mt-4">
        <div class="text-body font-500">
          先在服务商后台添加这个端口映射
        </div>
        <NatMappings :rows="mappings" />
      </div>
      <a-alert v-if="saveError" type="error" show-icon :title="saveError.error" class="mt-3">
        <template v-if="saveError.problems.length" #description>
          <ul class="m-0 pl-4">
            <li v-for="p in saveError.problems" :key="p">
              {{ p }}
            </li>
          </ul>
        </template>
      </a-alert>
    </template>

    <template v-else-if="step === STEP_DEPLOY && liveRelay">
      <RelayJobPanel
        :key="deployKey"
        :relay="liveRelay"
        :credentials="creds"
        :listen-port="deployListenPort"
        auto-start
        show-back
        @ready="ready = true"
        @back="step = STEP_SSH"
      />
    </template>

    <template v-else-if="step === STEP_NODES && liveRelay">
      <WizardNodesStep :relay="liveRelay" @done="() => {}" @skip="open = false" />
    </template>

    <template #footer>
      <div class="flex flex-wrap items-center justify-end gap-2 w-full">
        <template v-if="step === STEP_SSH">
          <a-button @click="open = false">
            取消
          </a-button>
          <a-button type="primary" :loading="probing" @click="runProbe()">
            连接服务器
          </a-button>
        </template>
        <template v-else-if="step === STEP_CHECK">
          <a-button @click="step = STEP_SSH">
            上一步
          </a-button>
          <a-button type="primary" :disabled="blocked" :loading="saving" @click="trustAndDeploy">
            {{ probe?.trusted ? '继续安装' : '是我的服务器，继续' }}
          </a-button>
        </template>
        <template v-else-if="step === STEP_DEPLOY">
          <a-button @click="open = false">
            关闭
          </a-button>
          <a-button type="primary" :disabled="!ready" @click="step = STEP_NODES">
            下一步：选择节点
          </a-button>
        </template>
        <template v-else>
          <a-button type="primary" @click="open = false">
            关闭
          </a-button>
        </template>
      </div>
    </template>
  </WizardShell>
</template>
