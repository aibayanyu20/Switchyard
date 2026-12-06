<script setup lang="ts">
import type { Relay } from '@/api/types'
import { computed, ref, watch } from 'vue'
import { ApiError, serversApi } from '@/api'
import RelayErrorAlert from '@/components/relays/RelayErrorAlert.vue'
import RelayJobPanel from '@/components/relays/RelayJobPanel.vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useStatusStore } from '@/stores/status'
import { feedback } from '@/utils/feedback'
import { nodesViaRelay } from '@/utils/relay'
import { viaUsersOf, viaUsersText } from '@/utils/servers'
import { sshViaUsers } from '@/utils/sshVia'

/** 删除服务器 (with exit protocols): its generated nodes go with it; optionally uninstall first. */
const props = defineProps<{ server: Relay | null }>()
const open = defineModel<boolean>('open', { required: true })

const nodesStore = useNodesStore()
const relaysStore = useRelaysStore()
const statusStore = useStatusStore()

const uninstall = ref(false)
const detach = ref(false)
const started = ref(false)
const deleting = ref(false)
const error = ref<{ code: string, error: string } | null>(null)

watch(open, (v) => {
  if (!v)
    return
  void nodesStore.ensure()
  uninstall.value = !!props.server?.deployedAt
  detach.value = false
  started.value = false
  error.value = null
})

const generated = computed(() => (props.server ? nodesStore.nodes.filter(n => n.serverId === props.server!.id) : []))
// imported nodes through it can become direct (detach); nodes of other servers follow their server's
// 「经过哪台中转」 (primary or 额外中转), which has to be changed there first
const chained = computed(() => (props.server ? nodesViaRelay(nodesStore.nodes, props.server.id).filter(n => !n.serverId) : []))
/** exits that go through this one (v0.31: also as an 额外中转): the panel refuses the delete */
const viaUsers = computed(() => viaUsersText(props.server ? viaUsersOf(relaysStore.relays, props.server.id) : { primary: [], extra: [] }))
/** servers logged in to through this one: the panel refuses the delete */
const sshUsers = computed(() => (props.server ? sshViaUsers(relaysStore.relays, props.server.id) : []))
const canDelete = computed(() => !sshUsers.value.length && !viaUsers.value && (!chained.value.length || detach.value))

async function confirm() {
  const s = props.server
  if (!s || !canDelete.value)
    return
  if (uninstall.value) {
    started.value = true
    return
  }
  deleting.value = true
  error.value = null
  try {
    await serversApi.remove(s.id, detach.value)
    relaysStore.remove(s.id)
    await nodesStore.load()
    void statusStore.load()
    feedback.message.success(`已删除「${s.name}」`)
    open.value = false
  }
  catch (e) {
    error.value = { code: e instanceof ApiError ? e.code : '', error: e instanceof Error ? e.message : String(e) }
    if (e instanceof ApiError && e.code === 'relay_referenced')
      void relaysStore.load().catch(() => {})
  }
  finally {
    deleting.value = false
  }
}

function onRemoved() {
  void nodesStore.load()
  void statusStore.load()
}
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="`删除服务器 · ${server?.name ?? ''}`" :width="600">
    <template v-if="server">
      <div v-if="!started" class="grid gap-3 text-body-sm">
        <a-alert v-if="sshUsers.length" type="warning" show-icon :title="`「${sshUsers.join('、')}」正经由这台服务器连接`" description="请先在它们的「编辑登录信息」里修改「连接方式」，再删除这台。" />
        <a-alert v-if="viaUsers" type="warning" show-icon :title="viaUsers" description="请先在这些服务器的「经过哪台中转」里改掉或去掉它，再删除这台。" />
        <div>
          删除后，这台服务器生成的
          <b>{{ generated.length }}</b> 个节点也会一起删除。如果有设备或规则正在用这些节点，需要先把它们改成别的出口。
        </div>
        <ul v-if="generated.length" class="m-0 pl-4 text-sy-muted">
          <li v-for="n in generated" :key="n.id">
            {{ n.name }}
          </li>
        </ul>
        <a-checkbox v-if="chained.length" v-model:checked="detach">
          还有 {{ chained.length }} 个节点经由它中转：改为直连
        </a-checkbox>
        <a-checkbox v-model:checked="uninstall" :disabled="!server.deployedAt">
          同时从服务器上卸载服务（推荐）
        </a-checkbox>
        <RelayErrorAlert v-if="error" :code="error.code" :error="error.error" />
      </div>
      <RelayJobPanel
        v-else
        :relay="server"
        kind="uninstall"
        remove-record
        :detach="detach"
        exit
        auto-start
        @removed="onRemoved"
      />
    </template>
    <template #footer>
      <div class="flex justify-end gap-2">
        <template v-if="!started">
          <a-button @click="open = false">
            取消
          </a-button>
          <a-button type="primary" danger :disabled="!canDelete" :loading="deleting" @click="confirm">
            删除
          </a-button>
        </template>
        <a-button v-else @click="open = false">
          关闭
        </a-button>
      </div>
    </template>
  </ResponsiveDialog>
</template>
