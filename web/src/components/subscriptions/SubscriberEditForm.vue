<script setup lang="ts">
import type { Subscriber } from '@/api/types'
import type { SubscriberScope } from '@/utils/subscriberForm'
import type { NodePickServer } from '@/utils/subscriberNodes'
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { subscribersApi } from '@/api'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { feedback } from '@/utils/feedback'
import { ipv6ProxyHint, subscriberFormDirty, subscriberFormInput, subscriberFormProblems, subscriberFormState } from '@/utils/subscriberForm'
import { filterNodePickTree, mergeCheckedNodes, missingNodeGroup, nodeIdsOfServers, nodeIdsToChecked, nodePickCount, nodePickTree } from '@/utils/subscriberNodes'
import { isExitServer } from '@/utils/servers'

/**
 * v0.18 新建 / 编辑订阅用户 form (name, note, 规则方案, servers or v0.31 nodes, quota + reset day, expiry,
 * 外部订阅节点, v0.29 我的网络有 IPv6).
 * No buttons of its own: the container (SubscriberEditModal footer / SubscriberDrawer edit mode)
 * calls the exposed submit(). The form is filled from `subscriber` when mounted / when the id changes.
 */
const props = defineProps<{ subscriber: Subscriber | null }>()
const emit = defineEmits<{ saved: [s: Subscriber, created: boolean] }>()

const store = useSubscriptionsStore()
const relays = useRelaysStore()
const nodesStore = useNodesStore()
onMounted(() => {
  void relays.ensure()
  void nodesStore.ensure().catch(() => {})
  void store.ensureProfiles()
})

const form = reactive(subscriberFormState(props.subscriber, store.sharedProfiles[0]?.id))
const saving = ref(false)
const submitted = ref(false)

function reset() {
  submitted.value = false
  prefill = null
  nodeQuery.value = ''
  Object.assign(form, subscriberFormState(props.subscriber, store.sharedProfiles[0]?.id))
}
watch(() => props.subscriber?.id, reset)
// a new user: preselect the first profile once the list arrives
watch(() => store.sharedProfiles[0]?.id, (id) => {
  if (!props.subscriber && form.ruleProfileId === -1 && id)
    form.ruleProfileId = id
})

const serverOptions = computed(() => relays.relays.filter(isExitServer).map(r => ({ label: r.name, value: r.id })))

// ---- v0.31 选择节点 ----
const scopeOptions: { label: string, value: SubscriberScope }[] = [
  { label: '全部服务器（以后加的也算）', value: 'all' },
  { label: '选择服务器', value: 'servers' },
  { label: '选择节点', value: 'nodes' },
]
const nodesReady = computed(() => nodesStore.loaded && relays.loaded)
const pickTree = computed(() => nodePickTree(relays.relays, nodesStore.nodes))
/** the picker: the tree plus the chosen nodes that are gone (「已删除」, to untick) */
const fullTree = computed<NodePickServer[]>(() => {
  const missing = nodesReady.value ? missingNodeGroup(pickTree.value, form.nodeIds, nodesStore.nodes) : null
  return missing ? [...pickTree.value, missing] : pickTree.value
})
const nodeQuery = ref('')
const shownTree = computed(() => filterNodePickTree(fullTree.value, nodeQuery.value))
const shownKeys = computed(() => new Set(shownTree.value.flatMap(s => s.children.map(c => c.key))))
const checkedKeys = computed(() => nodeIdsToChecked(form.nodeIds).filter(k => shownKeys.value.has(k)))
const pickTotal = computed(() => nodePickCount(pickTree.value))
// every server open: new ones open when they arrive, and all shown ones while searching
const expandedKeys = ref<(string | number)[]>([])
watch(() => shownTree.value.map(s => s.key), (keys, old) => {
  const fresh = nodeQuery.value.trim() ? keys : keys.filter(k => !(old ?? []).includes(k))
  expandedKeys.value = [...new Set([...expandedKeys.value, ...fresh])]
}, { immediate: true })

function onCheck(keys: (string | number)[]) {
  form.nodeIds = mergeCheckedNodes(form.nodeIds, shownTree.value, keys)
}

/** switching to 选择节点 with nothing chosen yet: start from the nodes of the servers chosen before */
let prefill: readonly number[] | 'all' | null = null
function setScope(v: SubscriberScope) {
  const prev = form.scope
  form.scope = v
  if (v !== 'nodes' || form.nodeIds.length)
    return
  prefill = prev === 'servers' ? [...form.serverIds] : 'all'
  applyPrefill()
}
function applyPrefill() {
  if (prefill === null || !nodesReady.value)
    return
  if (form.scope === 'nodes' && !form.nodeIds.length)
    form.nodeIds = nodeIdsOfServers(pickTree.value, prefill)
  prefill = null
}
watch(nodesReady, applyPrefill)
const profileOptions = computed(() => [
  // v0.32: a device's private copy (设备专用) is never offered to subscribers
  ...(store.sharedProfiles.length ? [] : [{ label: '默认（国内直连，自动创建）', value: -1 }]),
  ...store.sharedProfiles.map(p => ({ label: p.name, value: p.id })),
  { label: '不用规则方案（全部走节点选择）', value: 0 },
])
const resetOptions = [
  { label: '不重置', value: 0 },
  ...Array.from({ length: 28 }, (_, i) => ({ label: `每月 ${i + 1} 日`, value: i + 1 })),
]

const problems = computed(() => subscriberFormProblems(form))
const ipv6Hint = computed(() => ipv6ProxyHint(form.ipv6Proxy))
const dirty = computed(() => subscriberFormDirty(form, props.subscriber, store.sharedProfiles[0]?.id))

function onDate(_d: unknown, s: string | string[] | null) {
  form.expiresAt = typeof s === 'string' ? s : ''
}

/** saves; resolves true on success */
async function submit(): Promise<boolean> {
  submitted.value = true
  if (problems.value.length || saving.value)
    return false
  const autoProfile = form.ruleProfileId < 0
  saving.value = true
  try {
    const s = props.subscriber
      ? await subscribersApi.update(props.subscriber.id, subscriberFormInput(form))
      : await subscribersApi.create(subscriberFormInput(form))
    store.upsertSubscriber(s)
    if (autoProfile)
      void store.loadProfiles()
    feedback.message.success(props.subscriber ? '已保存' : `已添加「${s.name}」`)
    emit('saved', s, !props.subscriber)
    return true
  }
  catch {
    return false
  }
  finally {
    saving.value = false
  }
}

defineExpose({ submit, reset, saving, dirty })
</script>

<template>
  <a-form layout="vertical" @submit.prevent="submit">
    <div class="grid grid-cols-1 sm:grid-cols-2 gap-x-4">
      <a-form-item label="名字" :validate-status="submitted && !form.name.trim() ? 'error' : undefined" required>
        <a-input v-model:value="form.name" :maxlength="64" placeholder="例如「小王的手机」" />
      </a-form-item>
      <a-form-item label="备注">
        <a-input v-model:value="form.note" :maxlength="500" placeholder="可选" />
      </a-form-item>
    </div>

    <a-form-item label="规则方案" extra="决定哪些网站直连、哪些走代理。在「分流规则 → 规则方案」里修改">
      <a-select v-model:value="form.ruleProfileId" :options="profileOptions" class="max-w-[360px]" />
    </a-form-item>

    <a-form-item label="能用哪些服务器">
      <a-radio-group :value="form.scope" class="mb-2" @update:value="(v: SubscriberScope) => setScope(v)">
        <a-radio v-for="o in scopeOptions" :key="o.value" :value="o.value">
          {{ o.label }}
        </a-radio>
      </a-radio-group>
      <a-select
        v-if="form.scope === 'servers'"
        v-model:value="form.serverIds"
        mode="multiple"
        :options="serverOptions"
        placeholder="选择服务器"
        :status="submitted && !form.serverIds.length ? 'error' : undefined"
        not-found-content="还没有出口服务器"
      />
      <template v-else-if="form.scope === 'nodes'">
        <div class="sy-np" :class="{ 'sy-np--error': submitted && !form.nodeIds.length }">
          <a-input
            v-if="pickTotal > 8 || nodeQuery"
            v-model:value="nodeQuery"
            size="small"
            allow-clear
            placeholder="搜索服务器或节点名字"
            aria-label="搜索节点"
            class="mb-2"
          />
          <div v-if="!nodesReady && nodesStore.error" class="text-body-sm text-sy-bad py-2" role="alert">
            节点列表没有加载出来：{{ nodesStore.error }}
            <a-button type="link" size="small" @click="nodesStore.load().catch(() => {})">
              重试
            </a-button>
          </div>
          <div v-else-if="!nodesReady" class="text-body-sm text-sy-faint py-2">
            正在加载节点…
          </div>
          <div v-else-if="!fullTree.length" class="text-body-sm text-sy-faint py-2">
            还没有可以给订阅用户的节点：先部署一台服务器（Shadowsocks、Snell 不能给订阅用户）
          </div>
          <div v-else-if="!shownTree.length" class="text-body-sm text-sy-faint py-2">
            没有找到「{{ nodeQuery.trim() }}」
          </div>
          <a-tree
            v-else
            checkable
            block-node
            :selectable="false"
            :tree-data="shownTree"
            :checked-keys="checkedKeys"
            :expanded-keys="expandedKeys"
            @update:checked-keys="onCheck"
            @update:expanded-keys="(k: (string | number)[]) => (expandedKeys = k)"
          >
            <template #titleRender="n">
              <span :class="{ 'text-sy-bad': 'missing' in n && n.missing, 'font-500': n.children }">{{ n.title }}</span>
              <span v-if="n.children && n.key !== 'missing'" class="text-caption text-sy-faint ml-1">{{ n.children.length }} 个节点</span>
            </template>
          </a-tree>
        </div>
        <div class="text-caption text-sy-faint mt-1">
          <template v-if="form.nodeIds.length">
            已选 {{ form.nodeIds.length }} 个节点。
          </template>
          每个协议的节点和它的「· 经 X」「· 直连」节点都能单独选，勾服务器就是选它现在的全部节点。以后新加的服务器、协议和中转线路不会自动加进来。
        </div>
      </template>
    </a-form-item>

    <div class="grid grid-cols-1 sm:grid-cols-2 gap-x-4">
      <a-form-item label="每期流量" extra="留空 = 不限量">
        <a-space-compact block>
          <a-input-number v-model:value="form.quotaGb" :min="0" :max="100000" placeholder="不限量" class="flex-1 min-w-0" />
          <a-space-addon>GB</a-space-addon>
        </a-space-compact>
      </a-form-item>
      <a-form-item label="流量重置日">
        <a-select v-model:value="form.quotaResetDay" :options="resetOptions" :disabled="!form.quotaGb" />
      </a-form-item>
    </div>

    <a-form-item label="到期日" extra="留空 = 长期有效。到期后服务器上会停掉这个人的账号">
      <a-date-picker :value-format="'YYYY-MM-DD'" :value="form.expiresAt || undefined" placeholder="长期有效" class="w-[200px]!" @change="onDate" />
    </a-form-item>

    <a-form-item>
      <label class="sy-row cursor-pointer">
        <a-switch v-model:checked="form.includeExternal" size="small" />
        <span class="text-body-sm">把外部订阅的节点也给这个人</span>
      </label>
      <a-alert v-if="form.includeExternal" type="warning" show-icon class="mt-2" title="机场一般不允许把订阅分享给别人，被发现可能会封号。请确认对方是你自己或家人。" />
      <div v-else class="text-caption text-sy-faint mt-1">
        默认关闭：这个人只拿到你自己服务器的节点
      </div>
    </a-form-item>

    <a-form-item>
      <label class="sy-row cursor-pointer">
        <a-switch v-model:checked="form.ipv6Proxy" size="small" />
        <span class="text-body-sm">我的网络有 IPv6（IPv6 也走代理）</span>
      </label>
      <a-alert v-if="form.ipv6Proxy" :type="ipv6Hint.type" show-icon class="mt-2" :title="ipv6Hint.text" />
      <div v-else class="text-caption text-sy-faint mt-1">
        {{ ipv6Hint.text }}
      </div>
    </a-form-item>

    <a-form-item v-if="subscriber" label="启用" class="mb-0!">
      <a-switch v-model:checked="form.enabled" />
    </a-form-item>

    <a-alert v-if="submitted && problems.length" type="error" show-icon class="mt-3">
      <template #title>
        <ul class="m-0 pl-4">
          <li v-for="p in problems" :key="p">
            {{ p }}
          </li>
        </ul>
      </template>
    </a-alert>
  </a-form>
</template>

<style scoped>
.sy-np {
  max-height: 320px;
  overflow: auto;
  padding: 8px;
  border: 1px solid var(--sy-line-strong);
  border-radius: var(--sy-radius-md);
}
.sy-np--error { border-color: var(--sy-bad); }
</style>
