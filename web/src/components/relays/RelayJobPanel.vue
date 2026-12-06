<script setup lang="ts">
import type { DeployResult, Relay, RelayBinarySource, RelayCredentials, RelayJob, RelayTestResponse } from '@/api/types'
import { CheckCircleFilled } from '@antdv-next/icons'
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { ApiError, relaysApi } from '@/api'
import { useRelayJob } from '@/composables/useRelayJob'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useStatusStore } from '@/stores/status'
import { isNat, natOpenPortsAlert } from '@/utils/natPorts'
import { formatFingerprint, securityGroupNotice } from '@/utils/relay'
import { hasRelayRole, inboundsOkText, securityGroupAlert, serverDeployUsable } from '@/utils/servers'
import { askAgain } from '@/utils/sshCredentials'
import { sshViaUnreachable } from '@/utils/sshVia'
import CredentialsInline from './CredentialsInline.vue'
import DeployProgress from './DeployProgress.vue'
import RelayErrorAlert from './RelayErrorAlert.vue'

/**
 * Runs a deploy (also upgrade / redeploy) or uninstall job for one relay and shows its
 * progress, errors with fixes (重试 / 换一个随机端口 / 让中转机自己下载) and the
 * security-group reminder. Asks for SSH credentials when none are held or saved (v0.18:
 * inline in the panel, no modal on top).
 */
const props = withDefaults(defineProps<{
  relay: Relay
  kind?: 'deploy' | 'uninstall'
  /** credentials held by the caller (wizard); never stored */
  credentials?: RelayCredentials | null
  /** start right away on mount */
  autoStart?: boolean
  /** deploy: listenPort to request on the first start (undefined = keep) */
  listenPort?: number
  /** uninstall options */
  removeRecord?: boolean
  detach?: boolean
  /** show 返回修改 on failure (wizard) */
  showBack?: boolean
  /** attach to an already running job instead of starting */
  jobId?: string | null
  /** v0.9 我的服务器: the record has exit protocols (UDP-only exits count as ready when a node passed the delay test) */
  exit?: boolean
  /** v0.9: "TCP 443、UDP 443" for the security-group reminder (default: the relay port) */
  securityGroupText?: string
  /** v0.10 接管旧安装: deploy with adoptLegacy (back up + stop the old service first) */
  adoptLegacy?: boolean
}>(), { kind: 'deploy', credentials: null, autoStart: false, removeRecord: false, detach: false, showBack: false, jobId: null, exit: false, securityGroupText: '', adoptLegacy: false })
const emit = defineEmits<{
  succeeded: [job: RelayJob]
  /** deploy finished with the service installed (succeeded, or only the reachability test
   *  failed: unreachable_port / chain_unreachable — the nodes exist, the user still has to
   *  open the security group) */
  deployed: [job: RelayJob]
  /** deploy finished and the port is reachable (also after 我已放行，重新测试) */
  ready: []
  back: []
  removed: []
}>()

const route = useRoute()
const relaysStore = useRelaysStore()
const nodesStore = useNodesStore()
const statusStore = useStatusStore()

const currentJobId = ref<string | null>(props.jobId)
const { job, running, expired, cancel, seed } = useRelayJob(currentJobId)
const startError = ref<{ code: string, error: string, hint: string } | null>(null)
const starting = ref(false)
const canceling = ref(false)
/** credentials typed into the prompt (kept for 重试 within this panel only) */
const held = ref<RelayCredentials | null>(props.credentials)
const promptOpen = ref(false)
const promptError = ref('')
let pending: { listenPort?: number, binarySource?: RelayBinarySource, regenerate?: boolean } = {}
const retest = ref<RelayTestResponse | null>(null)
const retesting = ref(false)
let reportedId = ''
/** the kind of the job shown (an attached job may not be props.kind): 重试 repeats it, never the other one */
const runKind = computed<'deploy' | 'uninstall'>(() => (job.value?.kind === 'deploy' || job.value?.kind === 'uninstall' ? job.value.kind : props.kind))

async function start(opts: { listenPort?: number, binarySource?: RelayBinarySource, regenerate?: boolean } = {}) {
  pending = opts
  startError.value = null
  retest.value = null
  starting.value = true
  try {
    const credentials = held.value ?? undefined
    const res = runKind.value === 'deploy'
      ? await relaysApi.deploy(props.relay.id, { credentials, binarySource: opts.binarySource ?? 'auto', ...(opts.listenPort !== undefined ? { listenPort: opts.listenPort } : {}), ...(opts.regenerate ? { regenerate: true } : {}), ...(props.adoptLegacy ? { adoptLegacy: true } : {}) })
      : await relaysApi.uninstall(props.relay.id, { credentials, removeRecord: props.removeRecord, detach: props.detach })
    promptOpen.value = false
    currentJobId.value = res.job.id
    seed(res.job)
    void relaysStore.refresh(props.relay.id)
  }
  catch (e) {
    const err = e instanceof ApiError ? e : null
    if (err?.code === 'credentials_required') {
      const next = askAgain(promptOpen.value, err.message)
      promptError.value = next.error
      promptOpen.value = next.asking
    }
    else if (err?.code === 'relay_busy' && typeof err.body.jobId === 'string') {
      currentJobId.value = err.body.jobId
    }
    else {
      startError.value = { code: err?.code ?? '', error: e instanceof Error ? e.message : String(e), hint: typeof err?.body.hint === 'string' ? err.body.hint : '' }
      promptOpen.value = false
    }
  }
  finally {
    starting.value = false
  }
}

async function onPrompt(c: RelayCredentials, save: boolean) {
  held.value = c
  if (save) {
    try {
      await relaysApi.update(props.relay.id, { saveCredentials: true, credentials: c })
    }
    catch {}
  }
  if (promptFor.value === 'retrust') {
    promptFor.value = 'start'
    await retrust()
    return
  }
  await start(pending)
}

// ---- 服务器重装过？重新信任 (host_key_mismatch) ----
// Probe with retrust:true (saved credentials are not used for that), show the new
// fingerprint, and only after the user confirms it store it and deploy again.
const promptFor = ref<'start' | 'retrust'>('start')
const retrusting = ref(false)
const newFp = ref<string | null>(null)
const retrustError = ref('')
async function retrust() {
  retrusting.value = true
  retrustError.value = ''
  newFp.value = null
  try {
    const res = await relaysApi.probe({ relayId: props.relay.id, retrust: true, ...(held.value ? { credentials: held.value } : {}) })
    promptOpen.value = false
    if (res.ok)
      newFp.value = res.fingerprint
    else retrustError.value = res.error
  }
  catch (e) {
    if (e instanceof ApiError && e.code === 'credentials_required') {
      promptFor.value = 'retrust'
      const next = askAgain(promptOpen.value, e.message)
      promptError.value = next.error
      promptOpen.value = next.asking
    }
    else {
      promptOpen.value = false
      retrustError.value = e instanceof Error ? e.message : String(e)
    }
  }
  finally {
    retrusting.value = false
  }
}
async function confirmRetrust() {
  if (!newFp.value)
    return
  retrusting.value = true
  try {
    const res = await relaysApi.update(props.relay.id, { hostKeyFingerprint: newFp.value })
    relaysStore.upsert(res.relay)
    newFp.value = null
    await start(pending)
  }
  catch (e) {
    retrustError.value = e instanceof Error ? e.message : String(e)
  }
  finally {
    retrusting.value = false
  }
}

/** 取消 on the inline credentials form: nothing ran; back to the start button (or the
 *  failed job with its 重试) */
function onPromptCancel() {
  promptOpen.value = false
  promptError.value = ''
  promptFor.value = 'start'
}

async function doCancel() {
  canceling.value = true
  await cancel()
  canceling.value = false
}

const finished = computed(() => !!job.value && job.value.status !== 'running')
const failed = computed(() => job.value?.status === 'failed' || job.value?.status === 'canceled')
const code = computed(() => job.value?.code ?? '')
const deployResult = computed(() => job.value?.kind === 'deploy' && job.value.result && 'listenPort' in job.value.result ? job.value.result as DeployResult : null)
const port = computed(() => deployResult.value?.listenPort || relaysStore.byId(props.relay.id)?.listenPort || props.relay.listenPort)
const succeeded = computed(() => job.value?.status === 'succeeded')
/** installed but not reachable from here: one combined alert (no separate error alert) */
const unreachableOnly = computed(() => code.value === 'unreachable_port' || code.value === 'chain_unreachable')
const showSecurityGroup = computed(() => runKind.value === 'deploy' && finished.value && (succeeded.value || code.value === 'unreachable_port' || code.value === 'chain_unreachable'))
const retestOk = computed(() => !!retest.value?.tcp.ok || (props.exit && !!(retest.value as { inbounds?: { delayMs: number }[] } | null)?.inbounds?.some(i => i.delayMs >= 0)))
const reachable = computed(() => (succeeded.value && (props.exit ? serverDeployUsable(deployResult.value) : deployResult.value?.tcpOk !== false)) || retestOk.value)
const nat = computed(() => isNat(relaysStore.byId(props.relay.id) ?? props.relay))
/**
 * a new port is only picked for the relay (its hint names the button); a busy
 * protocol port, or 443 still held by an old Trojan, is changed elsewhere
 */
const canRepick = computed(() => code.value === 'port_busy' && !!job.value?.hint?.includes('「换一个')
  && (!nat.value || hasRelayRole(relaysStore.byId(props.relay.id) ?? props.relay)))
const sgTitle = computed(() => {
  const live = relaysStore.byId(props.relay.id)?.securityGroupPorts
  if (nat.value)
    return natOpenPortsAlert(live || props.securityGroupText)
  return props.exit || props.securityGroupText ? securityGroupAlert(live || props.securityGroupText) : securityGroupNotice(port.value)
})
/** 连接方式 is another server: why home cannot reach this one ('' = the usual advice) */
const viaAdvice = computed(() => {
  const r = relaysStore.byId(props.relay.id) ?? props.relay
  return code.value === 'unreachable_port' ? sshViaUnreachable(r, relaysStore.byId(r.sshViaId ?? 0)) : ''
})
const okText = computed(() => inboundsOkText(deployResult.value?.inbounds))

// notify the parent once per finished job
watch(job, (j) => {
  if (j && j.status !== 'running' && j.id !== reportedId) {
    reportedId = j.id
    onFinished(j)
  }
})

function onFinished(j: RelayJob) {
  void statusStore.load()
  if (j.kind === 'deploy' && (j.status === 'succeeded' || (j.status === 'failed' && (j.code === 'unreachable_port' || j.code === 'chain_unreachable'))))
    emit('deployed', j)
  if (j.status !== 'succeeded')
    return
  emit('succeeded', j)
  if (j.kind === 'deploy' && (props.exit ? serverDeployUsable(j.result as DeployResult | null) : (j.result as DeployResult | null)?.tcpOk !== false))
    emit('ready')
  if (j.kind === 'uninstall' && props.removeRecord) {
    relaysStore.remove(props.relay.id)
    void nodesStore.load()
    emit('removed')
  }
}

async function retestPort() {
  retesting.value = true
  try {
    retest.value = await relaysApi.test(props.relay.id)
    relaysStore.upsert(retest.value.relay)
    if (retestOk.value)
      emit('ready')
  }
  catch {}
  finally {
    retesting.value = false
  }
}

onMounted(() => {
  if (props.autoStart && !currentJobId.value)
    void start(props.listenPort !== undefined ? { listenPort: props.listenPort } : {})
})

defineExpose({ start, running })
</script>

<template>
  <div class="grid gap-4">
    <RelayErrorAlert v-if="startError" :code="startError.code" :error="startError.error" :hint="startError.hint" :via="!!relay.sshViaId" :self-id="relay.id">
      <div v-if="startError.code === 'untrusted'">
        请先在「编辑」里重新信任服务器指纹。
      </div>
    </RelayErrorAlert>
    <div v-if="!job && !currentJobId && !startError && !starting && !expired && !promptOpen" class="flex justify-center py-4">
      <a-button type="primary" @click="start()">
        {{ runKind === 'deploy' ? '开始部署' : '开始卸载' }}
      </a-button>
    </div>
    <a-spin v-if="starting && !job" class="py-4" />
    <!-- an attached job (jobId) shows its skeleton until the first poll answers -->
    <DeployProgress v-if="job || expired || currentJobId" :job="job" :expired="expired" :canceling="canceling" @cancel="doCancel" />

    <template v-if="finished && failed">
      <RelayErrorAlert v-if="!unreachableOnly" :code="code" :error="job?.error || (job?.status === 'canceled' ? '已取消' : '失败')" :hint="job?.hint" :via="!!relay.sshViaId" :self-id="relay.id" :retrusting="retrusting" @retrust="retrust" />
      <a-alert v-if="newFp" type="info" show-icon>
        <template #title>
          服务器现在的指纹
        </template>
        <template #description>
          <div class="grid gap-2 text-body-sm">
            <code class="mono break-all">{{ formatFingerprint(newFp) }}</code>
            <span>确认是你重装后的服务器（可在服务器上运行 <code class="mono">ssh-keygen -lf /etc/ssh/ssh_host_ecdsa_key.pub</code> 核对），再继续。</span>
            <div>
              <a-button type="primary" size="small" :loading="retrusting" @click="confirmRetrust">
                信任此指纹并重新部署
              </a-button>
            </div>
          </div>
        </template>
      </a-alert>
      <a-alert v-if="retrustError" type="error" show-icon :title="retrustError" />
      <div v-if="!promptOpen" class="flex flex-wrap gap-2">
        <a-button v-if="showBack" @click="emit('back')">
          返回修改
        </a-button>
        <a-button v-if="canRepick" type="primary" :loading="starting" @click="start({ listenPort: 0 })">
          {{ nat ? '换一个端口' : '换一个随机端口' }}
        </a-button>
        <template v-if="code === 'download_failed'">
          <a-button type="primary" :loading="starting" @click="start({ binarySource: 'remote' })">
            让中转机自己下载
          </a-button>
          <router-link :to="{ name: 'system' }" class="self-center text-body-sm">
            去设置 GitHub 加速前缀
          </router-link>
        </template>
        <a-button v-if="code === 'secrets_lost'" type="primary" :loading="starting" @click="start({ ...pending, regenerate: true })">
          重新生成密钥并部署
        </a-button>
        <a-button v-if="code !== 'unreachable_port' && code !== 'chain_unreachable'" :type="canRepick || code === 'download_failed' || code === 'secrets_lost' ? 'default' : 'primary'" :loading="starting" @click="start(pending)">
          重试
        </a-button>
      </div>
    </template>

    <template v-if="showSecurityGroup">
      <a-alert :type="reachable ? 'info' : 'warning'" show-icon>
        <template #title>
          {{ unreachableOnly && !retestOk ? (code === 'chain_unreachable' ? '服务已部署，但中转机连不上它' : '服务已部署，但从这里暂时连不上') : sgTitle }}
        </template>
        <template #description>
          <div class="text-body-sm grid gap-2">
            <template v-if="viaAdvice && !retestOk">
              <span>{{ viaAdvice }}</span>
              <span v-if="!exit">如果家里本来能连上它：{{ sgTitle }}</span>
            </template>
            <span v-else-if="unreachableOnly && !retestOk">{{ code === 'chain_unreachable' ? `${sgTitle}${nat ? '' : ' 同时确认安全组允许中转机的 IP 访问。'}` : sgTitle }}</span>
            <span v-else-if="nat">带 UDP 的端口，TCP 和 UDP 的映射要分别检查。</span>
            <span v-else-if="exit">大多数云服务商默认只开放 SSH，这些端口需要你在控制台手动放行，否则连不上这台服务器。</span>
            <span v-else>大多数云服务商（阿里云、腾讯云、AWS、GCP、Oracle…）默认只开放 SSH，中转端口需要你在控制台手动放行，否则面板连不上中转机。</span>
            <div v-if="unreachableOnly && !retestOk" class="flex flex-wrap items-center gap-2">
              <a-button type="primary" size="small" :loading="retesting" @click="retestPort">
                {{ viaAdvice ? '重新测试' : nat ? '我已加好映射，重新测试' : '我已放行，重新测试' }}
              </a-button>
              <router-link v-if="viaAdvice && exit && route.name !== 'server'" :to="{ name: 'server', params: { id: relay.id } }">
                打开详情页
              </router-link>
              <span v-if="retest && !retestOk" class="color-ant-error text-body-sm">仍然连不上：{{ retest.tcp.error || '连接失败' }}</span>
            </div>
          </div>
        </template>
      </a-alert>
      <div v-if="reachable" class="flex items-center gap-2 text-body-sm">
        <CheckCircleFilled class="color-ant-success" />
        <span v-if="exit">服务器已就绪<template v-if="okText">（{{ okText }}）</template></span>
        <span v-else>中转机已就绪
          <template v-if="retest">（端口已连通{{ retest.delay.ok ? `，经中转访问测速地址 ${retest.delay.latencyMs} ms` : '' }}）</template>
          <template v-else-if="deployResult && deployResult.delayMs >= 0">（经中转访问测速地址 {{ deployResult.delayMs }} ms）</template>
        </span>
      </div>
    </template>
    <div v-if="runKind === 'uninstall' && succeeded" class="flex items-center gap-2 text-body-sm">
      <CheckCircleFilled class="color-ant-success" />
      <span>{{ removeRecord ? `已从服务器卸载，并删除了这条${exit ? '服务器' : '中转机'}记录${exit ? '和它生成的节点' : ''}` : '已从服务器卸载' }}</span>
    </div>

    <CredentialsInline
      v-if="promptOpen"
      :relay="relay"
      :action="promptFor === 'retrust' ? '连接' : runKind === 'deploy' ? '部署' : '卸载'"
      :loading="starting || retrusting"
      :error="promptError"
      @submit="onPrompt"
      @cancel="onPromptCancel"
    />
  </div>
</template>
