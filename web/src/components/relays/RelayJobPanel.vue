<script setup lang="ts">
import type { DeployResult, Relay, RelayBinarySource, RelayCredentials, RelayJob, RelayTestResponse } from '@/api/types'
import { CheckCircleFilled } from '@antdv-next/icons'
import { computed, onMounted, ref, watch } from 'vue'
import { ApiError, relaysApi } from '@/api'
import { useRelayJob } from '@/composables/useRelayJob'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useStatusStore } from '@/stores/status'
import { formatFingerprint, securityGroupNotice } from '@/utils/relay'
import CredentialsPrompt from './CredentialsPrompt.vue'
import DeployProgress from './DeployProgress.vue'
import RelayErrorAlert from './RelayErrorAlert.vue'

/**
 * Runs a deploy (also upgrade / redeploy) or uninstall job for one relay and shows its
 * progress, errors with fixes (重试 / 换一个随机端口 / 让中转机自己下载) and the
 * security-group reminder. Asks for SSH credentials when none are held or saved.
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
}>(), { kind: 'deploy', credentials: null, autoStart: false, removeRecord: false, detach: false, showBack: false, jobId: null })
const emit = defineEmits<{
  succeeded: [job: RelayJob]
  /** deploy finished and the port is reachable (also after 我已放行，重新测试) */
  ready: []
  back: []
  removed: []
}>()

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
let pending: { listenPort?: number, binarySource?: RelayBinarySource } = {}
const retest = ref<RelayTestResponse | null>(null)
const retesting = ref(false)
let reportedId = ''

async function start(opts: { listenPort?: number, binarySource?: RelayBinarySource } = {}) {
  pending = opts
  startError.value = null
  retest.value = null
  starting.value = true
  try {
    const credentials = held.value ?? undefined
    const res = props.kind === 'deploy'
      ? await relaysApi.deploy(props.relay.id, { credentials, binarySource: opts.binarySource ?? 'auto', ...(opts.listenPort !== undefined ? { listenPort: opts.listenPort } : {}) })
      : await relaysApi.uninstall(props.relay.id, { credentials, removeRecord: props.removeRecord, detach: props.detach })
    promptOpen.value = false
    currentJobId.value = res.job.id
    seed(res.job)
    void relaysStore.refresh(props.relay.id)
  }
  catch (e) {
    const err = e instanceof ApiError ? e : null
    if (err?.code === 'credentials_required') {
      promptError.value = promptOpen.value ? err.message : ''
      promptOpen.value = true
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
  if (promptFor === 'retrust') {
    promptFor = 'start'
    await retrust()
    return
  }
  await start(pending)
}

// ---- 服务器重装过？重新信任 (host_key_mismatch) ----
// Probe with retrust:true (saved credentials are not used for that), show the new
// fingerprint, and only after the user confirms it store it and deploy again.
let promptFor: 'start' | 'retrust' = 'start'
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
      promptFor = 'retrust'
      promptError.value = ''
      promptOpen.value = true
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
const showSecurityGroup = computed(() => props.kind === 'deploy' && finished.value && (succeeded.value || code.value === 'unreachable_port'))
const reachable = computed(() => (succeeded.value && deployResult.value?.tcpOk !== false) || !!retest.value?.tcp.ok)

// notify the parent once per finished job
watch(job, (j) => {
  if (j && j.status !== 'running' && j.id !== reportedId) {
    reportedId = j.id
    onFinished(j)
  }
})

function onFinished(j: RelayJob) {
  void statusStore.load()
  if (j.status !== 'succeeded')
    return
  emit('succeeded', j)
  if (j.kind === 'deploy' && (j.result as DeployResult | null)?.tcpOk !== false)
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
    if (retest.value.tcp.ok)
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
    <RelayErrorAlert v-if="startError" :code="startError.code" :error="startError.error" :hint="startError.hint">
      <div v-if="startError.code === 'untrusted'">
        请先在「编辑」里重新信任服务器指纹。
      </div>
    </RelayErrorAlert>
    <div v-if="!job && !startError && !starting && !expired && !promptOpen" class="flex justify-center py-4">
      <a-button type="primary" @click="start()">
        {{ kind === 'deploy' ? '开始部署' : '开始卸载' }}
      </a-button>
    </div>
    <a-spin v-if="starting && !job" class="py-4" />
    <DeployProgress v-if="job || expired" :job="job" :expired="expired" :canceling="canceling" @cancel="doCancel" />

    <template v-if="finished && failed">
      <RelayErrorAlert :code="code" :error="job?.error || (job?.status === 'canceled' ? '已取消' : '失败')" :hint="job?.hint" :retrusting="retrusting" @retrust="retrust" />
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
      <div class="flex flex-wrap gap-2">
        <a-button v-if="showBack" @click="emit('back')">
          返回修改
        </a-button>
        <a-button v-if="code === 'port_busy'" type="primary" :loading="starting" @click="start({ listenPort: 0 })">
          换一个随机端口
        </a-button>
        <template v-if="code === 'download_failed'">
          <a-button type="primary" :loading="starting" @click="start({ binarySource: 'remote' })">
            让中转机自己下载
          </a-button>
          <router-link :to="{ name: 'system' }" class="self-center text-body-sm">
            去设置 GitHub 加速前缀
          </router-link>
        </template>
        <a-button v-if="code !== 'unreachable_port'" :type="code === 'port_busy' || code === 'download_failed' ? 'default' : 'primary'" :loading="starting" @click="start(pending)">
          重试
        </a-button>
      </div>
    </template>

    <template v-if="showSecurityGroup">
      <a-alert :type="reachable ? 'info' : 'warning'" show-icon>
        <template #title>
          {{ securityGroupNotice(port) }}
        </template>
        <template #description>
          <div class="text-body-sm grid gap-2">
            <span>大多数云服务商（阿里云、腾讯云、AWS、GCP、Oracle…）默认只开放 SSH，中转端口需要你在控制台手动放行，否则面板连不上中转机。</span>
            <div v-if="code === 'unreachable_port' && !retest?.tcp.ok" class="flex flex-wrap items-center gap-2">
              <a-button type="primary" size="small" :loading="retesting" @click="retestPort">
                我已放行，重新测试
              </a-button>
              <span v-if="retest && !retest.tcp.ok" class="color-ant-error text-body-sm">仍然连不上：{{ retest.tcp.error || '连接失败' }}</span>
            </div>
          </div>
        </template>
      </a-alert>
      <div v-if="reachable" class="flex items-center gap-2 text-body-sm">
        <CheckCircleFilled class="color-ant-success" />
        <span>中转机已就绪
          <template v-if="retest">（端口已连通{{ retest.delay.ok ? `，经中转访问测速地址 ${retest.delay.latencyMs} ms` : '' }}）</template>
          <template v-else-if="deployResult && deployResult.delayMs >= 0">（经中转访问测速地址 {{ deployResult.delayMs }} ms）</template>
        </span>
      </div>
    </template>
    <div v-if="kind === 'uninstall' && succeeded" class="flex items-center gap-2 text-body-sm">
      <CheckCircleFilled class="color-ant-success" />
      <span>{{ removeRecord ? '已从服务器卸载，并删除了这条中转机记录' : '已从服务器卸载' }}</span>
    </div>

    <CredentialsPrompt
      v-model:open="promptOpen"
      :relay="relay"
      :action="kind === 'deploy' ? '部署' : '卸载'"
      :loading="starting"
      :error="promptError"
      @submit="onPrompt"
    />
  </div>
</template>
