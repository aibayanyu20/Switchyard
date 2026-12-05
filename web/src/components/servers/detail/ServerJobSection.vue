<script setup lang="ts">
import type { Relay, RelayCredentials } from '@/api/types'
import { computed, ref, shallowRef, toRef } from 'vue'
import DeployProgress from '@/components/relays/DeployProgress.vue'
import RelayJobPanel from '@/components/relays/RelayJobPanel.vue'
import NatPortSelect from '@/components/servers/NatPortSelect.vue'
import { useRelayJob } from '@/composables/useRelayJob'
import { useNodesStore } from '@/stores/nodes'
import { formatTime } from '@/utils/format'
import { isNat, MIN_RELAY_PORT } from '@/utils/natPorts'
import { serverDeployLabel, serverJobTitle } from '@/utils/serverDetail'
import { inboundLabel, isExitServer } from '@/utils/servers'

/**
 * v0.18 部署 / 卸载 inline on the server page (was ServerJobModal / RelayJobModal over the drawer).
 * idle → (confirm) → RelayJobPanel with live progress, errors and fixes. A job started elsewhere
 * shows its progress here too.
 */
const props = defineProps<{ server: Relay }>()

type Mode = 'idle' | 'confirm' | 'run'
const mode = ref<Mode>('idle')
const kind = ref<'deploy' | 'uninstall'>('deploy')
const adopt = ref(false)
/** typed a moment ago in 接管旧安装 and not saved */
const creds = shallowRef<RelayCredentials | null>(null)
const runKey = ref(0)
// relay-only records: 同时更换中转端口 (was in RelayJobModal)
const changePort = ref(false)
const port = ref<number | null>(null)

const nodesStore = useNodesStore()
const exit = computed(() => isExitServer(props.server))
const { job, cancel } = useRelayJob(toRef(() => (mode.value === 'run' ? null : props.server.activeJobId ?? null)))

const title = computed(() => serverJobTitle(props.server, kind.value, adopt.value))
const protocols = computed(() => (props.server.inbounds ?? []).map(i => i.label || inboundLabel(i)).join('、'))
const portProblem = computed(() => changePort.value && port.value !== null && (port.value < 1024 || port.value > 65535 || port.value === 22) ? '中转端口必须在 1024-65535 之间' : '')
const listenPort = computed(() => (!exit.value && changePort.value ? (port.value ?? 0) : undefined))

/** Open the job: with `confirmed` it starts right away, else the short confirmation comes first */
function start(k: 'deploy' | 'uninstall', opts: { adoptLegacy?: boolean, confirmed?: boolean, credentials?: RelayCredentials | null } = {}) {
  kind.value = k
  adopt.value = !!opts.adoptLegacy
  creds.value = opts.credentials ?? null
  changePort.value = false
  port.value = null
  if (opts.confirmed) {
    runKey.value++
    mode.value = 'run'
  }
  else {
    mode.value = 'confirm'
  }
}
function go() {
  runKey.value++
  mode.value = 'run'
}
function close() {
  mode.value = 'idle'
  adopt.value = false
  creds.value = null
}

defineExpose({ start, mode })
</script>

<template>
  <div class="grid gap-3">
    <!-- confirm -->
    <template v-if="mode === 'confirm'">
      <div class="text-body font-500">
        {{ title }}
      </div>
      <a-alert v-if="kind === 'uninstall'" type="warning" show-icon title="确定卸载？">
        <template #description>
          将停止并删除服务器上的服务（/opt/switchyard-relay、/etc/switchyard-relay、sy-relay 用户和防火墙规则）。{{ exit ? '它生成的节点会保留但无法连接，重新部署后恢复。' : '' }}{{ server.nodeCount ? '经由它中转的节点也会无法连接，不会自动改为直连。' : '' }}
        </template>
      </a-alert>
      <div v-else class="grid gap-2 text-body-sm text-sy-muted">
        <div>
          面板会登录 <span class="mono">{{ server.sshUser }}@{{ server.host }}:{{ server.sshPort }}</span>{{ server.sshViaName ? `（经由 ${server.sshViaName} 连接）` : '' }}，安装 sing-box 并启动服务。
        </div>
        <div v-if="protocols">
          出口协议：{{ protocols }}。已有的密钥和节点保持不变，新协议会自动生成节点。
        </div>
        <template v-if="!exit && server.deployedAt">
          <a-checkbox v-model:checked="changePort">
            同时更换中转端口（当前 <span class="mono">{{ server.listenPort }}</span>）
          </a-checkbox>
          <div v-if="changePort" class="flex flex-wrap items-center gap-2">
            <div v-if="isNat(server)" class="w-full max-w-[240px]">
                <NatPortSelect :model-value="port ?? 0" :ports="server.natPorts ?? []" :ssh-port="server.sshPort" :min="MIN_RELAY_PORT" auto-text="自动换一个" aria-label="中转端口" @update:model-value="(v: number) => (port = v || null)" />
              </div>
              <a-input-number v-else v-model:value="port" :min="1024" :max="65535" :precision="0" placeholder="留空 = 随机" class="w-[180px]" />
            <span v-if="portProblem" class="text-sy-bad">{{ portProblem }}</span>
            <span v-else class="text-sy-faint">{{ isNat(server) ? '换端口后要在服务商后台给新端口加 TCP 和 UDP 映射' : '换端口后要在云安全组放行新端口' }}</span>
          </div>
        </template>
      </div>
      <div class="flex flex-wrap justify-end gap-2">
        <a-button @click="close">
          取消
        </a-button>
        <a-button type="primary" :danger="kind === 'uninstall'" :disabled="!!portProblem" @click="go">
          {{ kind === 'uninstall' ? '卸载' : '开始' }}
        </a-button>
      </div>
    </template>

    <!-- running here -->
    <template v-else-if="mode === 'run'">
      <div class="sy-row justify-between gap-2">
        <span class="text-body font-500">{{ title }}</span>
        <a-button size="small" type="link" class="px-0!" @click="close">
          收起
        </a-button>
      </div>
      <RelayJobPanel
        :key="runKey"
        :relay="server"
        :kind="kind"
        :exit="exit"
        :listen-port="listenPort"
        :security-group-text="exit ? server.securityGroupPorts : undefined"
        :adopt-legacy="adopt"
        :credentials="creds"
        auto-start
        @succeeded="nodesStore.load()"
      />
    </template>

    <!-- a job started elsewhere (list page, another tab) -->
    <template v-else-if="server.activeJobId">
      <div class="text-body-sm text-sy-muted">
        {{ job?.kind === 'uninstall' ? '正在卸载' : job?.kind === 'suggest' ? '正在检测节点' : '正在部署' }}
      </div>
      <DeployProgress :job="job" @cancel="cancel" />
    </template>

    <!-- idle -->
    <template v-else>
      <div class="text-body-sm text-sy-muted grid gap-1">
        <span v-if="!server.deployedAt">还没部署：点「{{ serverDeployLabel(server) }}」把服务装到服务器上。</span>
        <span v-else>上次部署：{{ formatTime(server.deployedAt) }}</span>
        <span v-if="server.lastCheckAt">上次检测：{{ formatTime(server.lastCheckAt) }}</span>
        <span v-if="server.statusMessage" class="text-sy-warn sy-break">{{ server.statusMessage }}</span>
      </div>
      <div>
        <a-button :type="!server.deployedAt || server.pendingDeploy ? 'primary' : 'default'" @click="start('deploy')">
          {{ serverDeployLabel(server) }}
        </a-button>
      </div>
    </template>
  </div>
</template>
