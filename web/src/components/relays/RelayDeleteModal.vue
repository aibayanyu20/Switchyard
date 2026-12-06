<script setup lang="ts">
import type { Relay } from '@/api/types'
import { computed, ref, watch } from 'vue'
import { ApiError, relaysApi } from '@/api'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useStatusStore } from '@/stores/status'
import { feedback } from '@/utils/feedback'
import { nodesViaRelay } from '@/utils/relay'
import { viaUsersOf, viaUsersText } from '@/utils/servers'
import { sshViaUsers } from '@/utils/sshVia'
import RelayJobPanel from './RelayJobPanel.vue'

/** 删除中转机: detach chained nodes (explicit), optionally uninstall from the server first. */
const props = defineProps<{ relay: Relay | null }>()
const open = defineModel<boolean>('open', { required: true })

const nodesStore = useNodesStore()
const relaysStore = useRelaysStore()
const statusStore = useStatusStore()

const choice = ref<'detach' | 'cancel' | undefined>()
const uninstall = ref(false)
const started = ref(false)
const deleting = ref(false)
const error = ref<{ code: string, error: string } | null>(null)

watch(open, (v) => {
  if (!v)
    return
  void nodesStore.ensure()
  choice.value = undefined
  uninstall.value = !!props.relay?.deployedAt
  started.value = false
  error.value = null
})

// only imported nodes can be made direct; nodes of 我的服务器 follow their server's 「经过哪台中转」
const chained = computed(() => (props.relay ? nodesViaRelay(nodesStore.nodes, props.relay.id).filter(n => !n.serverId) : []))
const count = computed(() => (nodesStore.loaded ? chained.value.length : Math.max(chained.value.length, props.relay?.nodeCount ?? 0)))
/** exits that go through this one (v0.31: also as an 额外中转): the panel refuses the delete */
const viaUsers = computed(() => viaUsersText(props.relay ? viaUsersOf(relaysStore.relays, props.relay.id) : { primary: [], extra: [] }))
/** servers logged in to through this one: the panel refuses the delete */
const sshUsers = computed(() => (props.relay ? sshViaUsers(relaysStore.relays, props.relay.id) : []))
const canDelete = computed(() => !sshUsers.value.length && !viaUsers.value && (count.value === 0 || choice.value === 'detach'))

async function confirm() {
  const r = props.relay
  if (!r || !canDelete.value)
    return
  if (uninstall.value) {
    started.value = true
    return
  }
  deleting.value = true
  error.value = null
  try {
    const res = await relaysApi.remove(r.id, count.value > 0)
    relaysStore.remove(r.id)
    if (res.detached?.length)
      await nodesStore.load()
    void statusStore.load()
    feedback.message.success(`已删除中转机「${r.name}」`)
    open.value = false
  }
  catch (e) {
    error.value = { code: e instanceof ApiError ? e.code : '', error: e instanceof Error ? e.message : String(e) }
    if (e instanceof ApiError && e.code === 'relay_in_use')
      void nodesStore.load()
    if (e instanceof ApiError && e.code === 'relay_referenced')
      void relaysStore.load().catch(() => {})
  }
  finally {
    deleting.value = false
  }
}
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="`删除中转机 · ${relay?.name ?? ''}`" :width="600">
    <template v-if="relay">
      <div v-if="!started" class="grid gap-4">
        <a-alert v-if="sshUsers.length" type="warning" show-icon :title="`「${sshUsers.join('、')}」正经由这台服务器连接`" description="请先在它们的「编辑登录信息」里修改「连接方式」，再删除这台。" />
        <a-alert v-if="viaUsers" type="warning" show-icon :title="viaUsers" description="请先在这些服务器的「经过哪台中转」里改掉或去掉它，再删除这台。" />
        <template v-if="count > 0">
          <div class="text-body-sm">
            还有 <b>{{ count }}</b> 个节点经由这台中转机：
          </div>
          <div class="flex flex-wrap gap-1.5">
            <span v-for="n in chained" :key="n.id" class="sy-chip">{{ n.name }}</span>
          </div>
          <a-radio-group v-model:value="choice" class="grid! gap-2">
            <a-radio value="detach">
              取消这些节点的中转（之后它们会直接连接）
            </a-radio>
            <a-radio value="cancel">
              先不删除
            </a-radio>
          </a-radio-group>
        </template>
        <div v-else class="text-body-sm color-ant-text-secondary">
          没有节点经由这台中转机。
        </div>
        <a-checkbox v-model:checked="uninstall" :disabled="!relay.deployedAt">
          同时从服务器上卸载中转服务（需要 SSH）
        </a-checkbox>
        <div v-if="uninstall" class="text-body-sm color-ant-text-tertiary -mt-2">
          将停止并删除服务器上的中转服务（/opt/switchyard-relay、/etc/switchyard-relay、sy-relay 用户和防火墙规则）。
        </div>
        <div v-else-if="relay.deployedAt" class="text-body-sm color-ant-warning -mt-2">
          不卸载的话，中转服务会继续在服务器上运行。
        </div>
        <a-alert v-if="error && !sshUsers.length && !viaUsers" type="error" show-icon :title="error.error">
          <template v-if="error.code === 'relay_referenced'" #description>
            有设备、规则或设置直接把这台中转机当作出口，请先改掉它们，例如
            <router-link :to="{ name: 'rules' }" @click="open = false">
              全局规则
            </router-link>
            或
            <router-link :to="{ name: 'devices' }" @click="open = false">
              设备
            </router-link>。
          </template>
        </a-alert>
      </div>
      <RelayJobPanel
        v-else
        :relay="relay"
        kind="uninstall"
        remove-record
        :detach="count > 0"
        auto-start
        @removed="open = false"
      />
    </template>
    <template #footer>
      <div class="flex justify-end gap-2">
        <a-button @click="open = false">
          {{ started ? '关闭' : '取消' }}
        </a-button>
        <a-button v-if="!started" type="primary" danger :disabled="!canDelete" :loading="deleting" @click="confirm">
          {{ uninstall ? '卸载并删除' : '删除' }}
        </a-button>
      </div>
    </template>
  </ResponsiveDialog>
</template>
