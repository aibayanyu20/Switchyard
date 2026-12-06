<script setup lang="ts">
import type { JobKind, Relay, RelayCredentials, RelayJob } from '@/api/types'
import { computed, ref, toRef, useTemplateRef, watch } from 'vue'
import DeployProgress from '@/components/relays/DeployProgress.vue'
import RelayJobPanel from '@/components/relays/RelayJobPanel.vue'
import NatPortSelect from '@/components/servers/NatPortSelect.vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useRelayJob } from '@/composables/useRelayJob'
import { useNodesStore } from '@/stores/nodes'
import { isNat, MIN_RELAY_PORT } from '@/utils/natPorts'
import { hasPortRange } from '@/utils/portRange'
import { jobVerb, serverJobTitle } from '@/utils/serverDetail'
import { inboundLabel, isExitServer } from '@/utils/servers'

/**
 * The one progress dialog for a server's job (v0.31): 部署 / 重新部署 / 升级 / 接管旧安装 / 卸载
 * from 我的服务器 and from the server page, for exits and relay-only records alike (was
 * ServerJobModal + RelayJobModal + the inline ServerJobSection steps). With `jobId` it opens
 * on a job that already runs (or just finished): the cards' 「查看进度」. Closing it never
 * cancels the job: it keeps running on the panel and the card shows its current step.
 */
const props = withDefaults(defineProps<{
  server: Relay | null
  kind: JobKind
  removeRecord?: boolean
  detach?: boolean
  /** skip the confirmation page */
  confirmed?: boolean
  /** v0.10 接管旧安装 */
  adoptLegacy?: boolean
  /** typed a moment ago and not saved (接管 from 添加服务器) */
  credentials?: RelayCredentials | null
  /** open on this job instead of starting one */
  jobId?: string | null
}>(), { credentials: null, removeRecord: false, detach: false, confirmed: false, adoptLegacy: false, jobId: null })
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ removed: [] }>()
const nodesStore = useNodesStore()

const started = ref(false)
/** remounts the panel on every open (the dialog content is destroyed when hidden anyway) */
const runKey = ref(0)
/** relay role, deployed before: 同时更换中转端口 */
const changePort = ref(false)
const port = ref<number | null>(null)
/** the title stays what it was when the dialog opened (deployedAt / pendingDeploy change during the job) */
const frozenTitle = ref('')
const exit = computed(() => (props.server ? isExitServer(props.server) : false))
const attached = computed(() => !!props.jobId)
const runKind = computed<'deploy' | 'uninstall'>(() => (props.kind === 'uninstall' ? 'uninstall' : 'deploy'))

function titleNow(): string {
  const s = props.server
  if (!s)
    return ''
  if (props.jobId)
    return `${jobVerb(props.kind)}进度 · ${s.name}`
  return `${serverJobTitle(s, runKind.value, props.adoptLegacy)} · ${s.name}`
}
const title = computed(() => frozenTitle.value || titleNow())
const protocols = computed(() => (props.server?.inbounds ?? []).map(i => i.label || inboundLabel(i)).join('、'))
const canChangePort = computed(() => !!props.server && !exit.value && !!props.server.deployedAt && props.kind === 'deploy' && !props.adoptLegacy)
const portProblem = computed(() => changePort.value && port.value !== null && (port.value < 1024 || port.value > 65535 || port.value === 22) ? '中转端口必须在 1024-65535 之间' : '')
const listenPort = computed(() => (canChangePort.value && changePort.value ? (port.value ?? 0) : undefined))

// declared after everything titleNow reads (the immediate run would hit them uninitialised)
watch(open, (v) => {
  if (!v)
    return
  started.value = props.confirmed || !!props.jobId
  changePort.value = false
  port.value = null
  runKey.value++
  frozenTitle.value = titleNow()
}, { immediate: true }) // loaded on first use: open is already true then

// 检测节点 (suggest) jobs have no panel of their own: just the steps
const suggest = useRelayJob(toRef(() => (open.value && attached.value && props.kind === 'suggest' ? props.jobId : null)))

const panel = useTemplateRef<InstanceType<typeof RelayJobPanel>>('panel')
const running = computed(() => !!panel.value?.running || !!suggest.running.value)

function onSucceeded(_j: RelayJob) {
  void nodesStore.load()
}

defineExpose({ started })
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="title" :width="640">
    <template v-if="server">
      <!-- confirm -->
      <template v-if="!started">
        <a-alert v-if="kind === 'uninstall'" type="warning" show-icon title="确定卸载？">
          <template #description>
            将停止并删除服务器上的服务（/opt/switchyard-relay、/etc/switchyard-relay、sy-relay 用户和防火墙规则）。{{ exit ? '它生成的节点会保留但无法连接，重新部署后恢复。' : '' }}{{ server.nodeCount ? '经由它中转的节点也会无法连接，不会自动改为直连。' : '' }}
          </template>
        </a-alert>
        <div v-else class="grid gap-2 text-body-sm text-sy-muted">
          <div>
            面板会登录 <span class="mono">{{ server.sshUser }}@{{ server.host }}:{{ server.sshPort }}</span>{{ server.sshViaName ? `（经由 ${server.sshViaName} 连接）` : '' }}，安装 sing-box{{ server.upgradeAvailable ? ' 新版本' : '' }} 并启动服务。
          </div>
          <div v-if="protocols">
            出口协议：{{ protocols }}。已有的密钥和节点保持不变，新协议会自动生成节点。
          </div>
          <div v-else-if="server.deployedAt">
            密钥不变，经由它的节点不需要改。
          </div>
          <template v-if="canChangePort">
            <a-checkbox v-model:checked="changePort">
              同时更换中转端口（当前 <span class="mono">{{ server.listenPort }}</span>）
            </a-checkbox>
            <div v-if="changePort" class="flex flex-wrap items-center gap-2">
              <div v-if="isNat(server)" class="w-full max-w-[240px]">
                <NatPortSelect :model-value="port ?? 0" :ports="server.natPorts ?? []" :ssh-port="server.sshPort" :min="MIN_RELAY_PORT" auto-text="自动换一个" aria-label="中转端口" @update:model-value="(v: number) => (port = v || null)" />
              </div>
              <a-input-number v-else v-model:value="port" :min="1024" :max="65535" :precision="0" :placeholder="hasPortRange(server) ? '留空 = 从放行的端口区间里选' : '留空 = 随机'" class="w-[220px]!" aria-label="新的中转端口" />
              <span v-if="portProblem" class="text-sy-bad">{{ portProblem }}</span>
              <span v-else class="text-sy-faint">{{ isNat(server) ? '换端口后要在服务商后台给新端口加 TCP 和 UDP 映射' : '换端口后要在云安全组放行新端口' }}</span>
            </div>
          </template>
        </div>
      </template>

      <!-- the steps: a 检测节点 job started elsewhere -->
      <DeployProgress v-else-if="attached && kind === 'suggest'" :job="suggest.job.value" :expired="suggest.expired.value" @cancel="suggest.cancel" />

      <!-- the steps: started here, or reopened from a card -->
      <RelayJobPanel
        v-else
        ref="panel"
        :key="runKey"
        :relay="server"
        :kind="runKind"
        :job-id="jobId"
        :exit="exit"
        :listen-port="listenPort"
        :security-group-text="exit ? server.securityGroupPorts : undefined"
        :remove-record="removeRecord"
        :detach="detach"
        :adopt-legacy="adoptLegacy"
        :credentials="credentials"
        :auto-start="!attached"
        @succeeded="onSucceeded"
        @removed="emit('removed')"
      />
    </template>
    <template #footer>
      <template v-if="!started">
        <a-button @click="open = false">
          取消
        </a-button>
        <a-button type="primary" :danger="kind === 'uninstall'" :disabled="!!portProblem" @click="started = true">
          {{ kind === 'uninstall' ? '卸载' : '开始' }}
        </a-button>
      </template>
      <template v-else>
        <span v-if="running" class="text-caption text-sy-faint mr-auto">关掉窗口不会中断，在卡片上点「查看进度」可以回来看</span>
        <a-button @click="open = false">
          关闭
        </a-button>
      </template>
    </template>
  </ResponsiveDialog>
</template>
