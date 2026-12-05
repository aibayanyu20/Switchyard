<script setup lang="ts">
import type { Relay, RelayCredentials, RelayJob } from '@/api/types'
import { computed, ref, watch } from 'vue'
import RelayJobPanel from '@/components/relays/RelayJobPanel.vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useNodesStore } from '@/stores/nodes'
import { inboundLabel, isExitServer } from '@/utils/servers'

/** 部署 / 重新部署 / 卸载 of a server with exit protocols (relay-only records keep RelayJobModal). */
const props = withDefaults(defineProps<{
  server: Relay | null
  kind: 'deploy' | 'uninstall'
  removeRecord?: boolean
  detach?: boolean
  /** skip the confirmation page */
  confirmed?: boolean
  /** v0.10 接管旧安装 */
  adoptLegacy?: boolean
  /** typed a moment ago and not saved (接管 from 添加服务器) */
  credentials?: RelayCredentials | null
}>(), { credentials: null, removeRecord: false, detach: false, confirmed: false, adoptLegacy: false })
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ removed: [] }>()
const nodesStore = useNodesStore()

const started = ref(false)
watch(open, (v) => {
  if (v)
    started.value = props.confirmed
}, { immediate: true }) // loaded on first use: open is already true then

const title = computed(() => {
  const s = props.server
  if (!s)
    return ''
  if (props.kind === 'uninstall')
    return `卸载 · ${s.name}`
  if (props.adoptLegacy)
    return `接管旧安装 · ${s.name}`
  return `${!s.deployedAt ? '部署' : s.pendingDeploy ? '部署改动' : s.upgradeAvailable ? '升级' : '重新部署'} · ${s.name}`
})
const protocols = computed(() => (props.server?.inbounds ?? []).map(i => i.label || inboundLabel(i)).join('、'))

function onSucceeded(_j: RelayJob) {
  void nodesStore.load()
}
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="title" :width="640">
    <template v-if="server">
      <template v-if="!started">
        <a-alert v-if="kind === 'uninstall'" type="warning" show-icon title="确定卸载？">
          <template #description>
            将停止并删除服务器上的服务（/opt/switchyard-relay、/etc/switchyard-relay、sy-relay 用户和防火墙规则）。{{ isExitServer(server) ? '它生成的节点会保留但无法连接，重新部署后恢复。' : '' }}{{ server.nodeCount ? '经由它中转的节点也会无法连接，不会自动改为直连。' : '' }}
          </template>
        </a-alert>
        <div v-else class="grid gap-2 text-body-sm color-ant-text-secondary">
          <div>
            面板会登录 <span class="mono">{{ server.sshUser }}@{{ server.host }}:{{ server.sshPort }}</span>{{ server.sshViaName ? `（经由 ${server.sshViaName} 连接）` : '' }}，安装 sing-box 并启动服务。
          </div>
          <div v-if="protocols">
            出口协议：{{ protocols }}。已有的密钥和节点保持不变，新协议会自动生成节点。
          </div>
        </div>
      </template>
      <RelayJobPanel
        v-else
        :relay="server"
        :kind="kind"
        :remove-record="removeRecord"
        :detach="detach"
        exit
        :security-group-text="server.securityGroupPorts"
        :adopt-legacy="adoptLegacy"
        :credentials="credentials"
        auto-start
        @succeeded="onSucceeded"
        @removed="emit('removed')"
      />
    </template>
    <template #footer>
      <div class="flex justify-end gap-2">
        <template v-if="!started">
          <a-button @click="open = false">
            取消
          </a-button>
          <a-button type="primary" :danger="kind === 'uninstall'" @click="started = true">
            {{ kind === 'uninstall' ? '卸载' : '开始' }}
          </a-button>
        </template>
        <a-button v-else @click="open = false">
          关闭
        </a-button>
      </div>
    </template>
  </ResponsiveDialog>
</template>
