<script setup lang="ts">
import type { Relay } from '@/api/types'
import { computed, ref, watch } from 'vue'
import NatPortSelect from '@/components/servers/NatPortSelect.vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { isNat, MIN_RELAY_PORT } from '@/utils/natPorts'
import { hasPortRange } from '@/utils/portRange'
import RelayJobPanel from './RelayJobPanel.vue'

/** 重新部署 / 升级 / 卸载 from a relay card. Uninstall asks for confirmation first. */
const props = withDefaults(defineProps<{
  relay: Relay | null
  kind: 'deploy' | 'uninstall'
  removeRecord?: boolean
  detach?: boolean
  /** uninstall: skip the confirmation (already confirmed elsewhere) */
  confirmed?: boolean
}>(), { removeRecord: false, detach: false, confirmed: false })
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ removed: [] }>()

const started = ref(false)
const changePort = ref(false)
const port = ref<number | null>(null)
watch(open, (v) => {
  if (v) {
    started.value = props.kind === 'uninstall' && props.confirmed
    changePort.value = false
    port.value = null
  }
})

const title = computed(() => {
  const r = props.relay
  if (!r)
    return ''
  if (props.kind === 'uninstall')
    return `卸载中转机 · ${r.name}`
  return `${!r.deployedAt ? '部署' : r.upgradeAvailable ? '升级' : '重新部署'}中转机 · ${r.name}`
})
const portProblem = computed(() => changePort.value && port.value !== null && (port.value < 1024 || port.value > 65535 || port.value === 22) ? '中转端口必须在 1024-65535 之间' : '')
const listenPort = computed(() => (changePort.value ? (port.value ?? 0) : undefined))
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="title" :width="640">
    <template v-if="relay">
      <template v-if="!started">
        <template v-if="kind === 'uninstall'">
          <a-alert type="warning" show-icon title="确定卸载？">
            <template #description>
              将停止并删除服务器上的中转服务（/opt/switchyard-relay、/etc/switchyard-relay、sy-relay 用户和防火墙规则）。经由它的节点会无法连接，不会自动改为直连。
            </template>
          </a-alert>
        </template>
        <template v-else>
          <div class="grid gap-3 text-body-sm">
            <div class="color-ant-text-secondary">
              面板会重新登录 <span class="mono">{{ relay.sshUser }}@{{ relay.host }}:{{ relay.sshPort }}</span>{{ relay.sshViaName ? `（经由 ${relay.sshViaName} 连接）` : '' }}，安装 sing-box {{ relay.upgradeAvailable ? '新版本' : '' }} 并重启中转服务。密钥不变，经由它的节点不需要改。
            </div>
            <a-checkbox v-model:checked="changePort">
              同时更换中转端口（当前 <span class="mono">{{ relay.listenPort }}</span>）
            </a-checkbox>
            <div v-if="changePort" class="flex flex-wrap items-center gap-2">
              <div v-if="isNat(relay)" class="w-full max-w-[240px]">
                <NatPortSelect :model-value="port ?? 0" :ports="relay.natPorts ?? []" :ssh-port="relay.sshPort" :min="MIN_RELAY_PORT" auto-text="自动换一个" aria-label="中转端口" @update:model-value="(v: number) => (port = v || null)" />
              </div>
              <a-input-number v-else v-model:value="port" :min="1024" :max="65535" :precision="0" :placeholder="hasPortRange(relay) ? '留空 = 从放行的端口区间里选' : '留空 = 随机'" class="w-[220px]" />
              <span v-if="portProblem" class="color-ant-error text-body-sm">{{ portProblem }}</span>
              <span v-else class="color-ant-text-tertiary text-body-sm">{{ isNat(relay) ? '换端口后要在服务商后台给新端口加 TCP 和 UDP 映射' : '换端口后要在云安全组放行新端口' }}</span>
            </div>
          </div>
        </template>
      </template>
      <RelayJobPanel
        v-else
        :relay="relay"
        :kind="kind"
        :listen-port="listenPort"
        :remove-record="removeRecord"
        :detach="detach"
        auto-start
        @removed="emit('removed')"
      />
    </template>
    <template #footer>
      <div class="flex justify-end gap-2">
        <template v-if="!started">
          <a-button @click="open = false">
            取消
          </a-button>
          <a-button type="primary" :danger="kind === 'uninstall'" :disabled="!!portProblem" @click="started = true">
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
