<script setup lang="ts">
import type { Node } from '@/api/types'
import type { AddNodeTab } from '@/stores/ui'
import { ApartmentOutlined, CloudServerOutlined, ImportOutlined, LeftOutlined } from '@antdv-next/icons'
import { computed, ref, useTemplateRef, watch } from 'vue'
import ChoiceCard from '@/components/ui/ChoiceCard.vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { feedback } from '@/utils/feedback'
import { isExitServer } from '@/utils/servers'
import AddRelayRoute from './AddRelayRoute.vue'
import AddServerProtocol from './AddServerProtocol.vue'
import NodeManualForm from './NodeManualForm.vue'
import NodePasteImport from './NodePasteImport.vue'

/**
 * 添加节点 / 编辑节点 (v0.8). Contract (kept from G0): v-model:open, tab?: AddNodeTab,
 * emits imported(count). Additions: `node` opens 编辑节点 (manual form only), emits saved(node).
 * After an import the new nodes are tested right away and a 「导入完成：…」 toast follows.
 * v0.31: with 我的服务器 the dialog starts with what to add ('choose'): a protocol on a server
 * (AddServerProtocol), one more relay route of a server (AddRelayRoute), or someone else's node
 * (粘贴导入 / 手动填写, as before). Without servers 'choose' is 粘贴导入.
 */
const props = withDefaults(defineProps<{ tab?: AddNodeTab, node?: Node | null }>(), { tab: 'paste', node: null })
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ imported: [count: number], saved: [node: Node] }>()

const nodesStore = useNodesStore()
const relaysStore = useRelaysStore()
const active = ref<AddNodeTab>(props.tab)
/** remounts the server steps on every open (they keep their own state) */
const openKey = ref(0)
watch(open, (v) => {
  if (!v)
    return
  active.value = props.node ? 'manual' : props.tab
  openKey.value++
  void relaysStore.ensure()
}, { immediate: true })

const hasServers = computed(() => relaysStore.relays.length > 0)
const hasExits = computed(() => relaysStore.relays.some(r => isExitServer(r)))
/** what is shown: 'choose' without servers is 粘贴导入 */
const view = computed<AddNodeTab>(() => (active.value === 'choose' && relaysStore.loaded && !hasServers.value ? 'paste' : active.value))
const importing = computed(() => view.value === 'paste' || view.value === 'manual')

const editing = computed(() => !!props.node)
const title = computed(() => {
  if (editing.value)
    return '编辑节点'
  if (view.value === 'server')
    return '添加节点 · 在我的服务器上加一个协议'
  if (view.value === 'relay')
    return '添加节点 · 多加一条中转线路'
  return '添加节点'
})
const tabOptions = [
  { label: '粘贴导入（推荐）', value: 'paste' },
  { label: '手动填写', value: 'manual' },
]

const paste = useTemplateRef<InstanceType<typeof NodePasteImport>>('paste')
const manual = useTemplateRef<InstanceType<typeof NodeManualForm>>('manual')
const protocol = useTemplateRef<InstanceType<typeof AddServerProtocol>>('protocol')
const route = useTemplateRef<InstanceType<typeof AddRelayRoute>>('route')

async function onImported({ count, ids }: { count: number, ids: number[] }) {
  open.value = false
  try {
    await nodesStore.load()
  }
  catch {}
  if (!count) {
    feedback.message.info('没有导入新节点')
    emit('imported', 0)
    return
  }
  try {
    const { ok, bad } = await nodesStore.testLatency(ids)
    feedback.message.success(`导入完成：${ok} 个可用，${bad} 个超时`)
  }
  catch {
    feedback.message.success(`已导入 ${count} 个节点`)
  }
  emit('imported', count)
}

async function saveManual(test: boolean) {
  if (await manual.value?.save(test))
    open.value = false
}

function choose(v: AddNodeTab) {
  active.value = v
}
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="title" :width="640">
    <!-- what to add (v0.31) -->
    <div v-if="!editing && view === 'choose'" class="grid gap-3">
      <div class="text-body-sm text-sy-muted">
        你想添加什么样的节点？
      </div>
      <ChoiceCard
        value="server"
        :icon="CloudServerOutlined"
        title="在我的服务器上加一个协议"
        description="给自己的服务器再开一个协议（比如 Hysteria2、Trojan），会自动部署，生成一个新节点。"
        @select="choose('server')"
      />
      <ChoiceCard
        value="relay"
        :icon="ApartmentOutlined"
        title="给服务器多加一条中转线路"
        description="让一台服务器也能经过另一台中转机连接：已经有中转的，它的每个协议多一个「· 经 那台的名字」的节点，可以手动选；还没有中转的，选的那台会成为它的中转（现有节点改道）。"
        :disabled="relaysStore.loaded && !hasExits"
        disabled-reason="还没有带出口协议的服务器"
        @select="choose('relay')"
      />
      <ChoiceCard
        value="import"
        :icon="ImportOutlined"
        title="导入别人的节点"
        description="粘贴机场订阅、分享链接，或者手动填写。"
        @select="choose('paste')"
      />
    </div>

    <template v-else>
      <div v-if="!editing && hasServers" class="mb-3">
        <a-button type="link" size="small" class="px-0!" @click="choose('choose')">
          <template #icon>
            <LeftOutlined />
          </template>
          换一种添加方式
        </a-button>
      </div>
      <AddServerProtocol v-if="!editing && view === 'server'" :key="`p${openKey}`" ref="protocol" @leave="open = false" />
      <AddRelayRoute v-else-if="!editing && view === 'relay'" :key="`r${openKey}`" ref="route" @leave="open = false" />
      <template v-else>
        <a-segmented
          v-if="!editing"
          :value="view"
          :options="tabOptions"
          block
          class="mb-4"
          aria-label="添加方式"
          @update:value="(v: any) => choose(v)"
        />
        <NodePasteImport v-if="view === 'paste' && !editing" ref="paste" @done="onImported" />
        <NodeManualForm v-else ref="manual" :node="node" @saved="n => emit('saved', n)" />
      </template>
    </template>

    <template #footer>
      <template v-if="!editing && view === 'choose'">
        <a-button @click="open = false">
          取消
        </a-button>
      </template>
      <template v-else-if="!editing && view === 'server'">
        <a-button @click="open = false">
          {{ protocol?.done ? '关闭' : '取消' }}
        </a-button>
        <a-button v-if="!protocol?.done" type="primary" :disabled="!protocol?.canSubmit" :loading="protocol?.busy" @click="protocol?.submit()">
          保存并部署
        </a-button>
      </template>
      <template v-else-if="!editing && view === 'relay'">
        <a-button @click="open = false">
          {{ route?.done ? '关闭' : '取消' }}
        </a-button>
        <a-button v-if="!route?.done" type="primary" :disabled="!route?.canSubmit" :loading="route?.busy" @click="route?.submit()">
          {{ route?.submitLabel ?? '加上这条线路' }}
        </a-button>
      </template>
      <template v-else-if="importing && !editing && view === 'paste'">
        <a-button @click="open = false">
          取消
        </a-button>
        <a-button type="primary" :disabled="!paste?.count" :loading="paste?.busy" @click="paste?.submit()">
          导入 {{ paste?.count ?? 0 }} 个节点
        </a-button>
      </template>
      <template v-else>
        <a-button @click="open = false">
          取消
        </a-button>
        <a-button :loading="manual?.saving" @click="saveManual(false)">
          保存
        </a-button>
        <a-button type="primary" :loading="manual?.saving" @click="saveManual(true)">
          测试并保存
        </a-button>
      </template>
    </template>
  </ResponsiveDialog>
</template>
