<script setup lang="ts">
import type { Subscriber } from '@/api/types'
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { subscribersApi } from '@/api'
import { useRelaysStore } from '@/stores/relays'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { feedback } from '@/utils/feedback'
import { ipv6ProxyHint, subscriberFormDirty, subscriberFormInput, subscriberFormProblems, subscriberFormState } from '@/utils/subscriberForm'
import { isExitServer } from '@/utils/servers'

/**
 * v0.18 新建 / 编辑订阅用户 form (name, note, 规则方案, servers, quota + reset day, expiry, 外部订阅节点,
 * v0.29 我的网络有 IPv6).
 * No buttons of its own: the container (SubscriberEditModal footer / SubscriberDrawer edit mode)
 * calls the exposed submit(). The form is filled from `subscriber` when mounted / when the id changes.
 */
const props = defineProps<{ subscriber: Subscriber | null }>()
const emit = defineEmits<{ saved: [s: Subscriber, created: boolean] }>()

const store = useSubscriptionsStore()
const relays = useRelaysStore()
onMounted(() => {
  void relays.ensure()
  void store.ensureProfiles()
})

const form = reactive(subscriberFormState(props.subscriber, store.profiles[0]?.id))
const saving = ref(false)
const submitted = ref(false)

function reset() {
  submitted.value = false
  Object.assign(form, subscriberFormState(props.subscriber, store.profiles[0]?.id))
}
watch(() => props.subscriber?.id, reset)
// a new user: preselect the first profile once the list arrives
watch(() => store.profiles[0]?.id, (id) => {
  if (!props.subscriber && form.ruleProfileId === -1 && id)
    form.ruleProfileId = id
})

const serverOptions = computed(() => relays.relays.filter(isExitServer).map(r => ({ label: r.name, value: r.id })))
const profileOptions = computed(() => [
  ...(store.profiles.length ? [] : [{ label: '默认（国内直连，自动创建）', value: -1 }]),
  ...store.profiles.map(p => ({ label: p.name, value: p.id })),
  { label: '不用规则方案（全部走节点选择）', value: 0 },
])
const resetOptions = [
  { label: '不重置', value: 0 },
  ...Array.from({ length: 28 }, (_, i) => ({ label: `每月 ${i + 1} 日`, value: i + 1 })),
]

const problems = computed(() => subscriberFormProblems(form))
const ipv6Hint = computed(() => ipv6ProxyHint(form.ipv6Proxy))
const dirty = computed(() => subscriberFormDirty(form, props.subscriber, store.profiles[0]?.id))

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
      <a-radio-group v-model:value="form.allServers" class="mb-2">
        <a-radio :value="true">
          全部服务器（以后加的也算）
        </a-radio>
        <a-radio :value="false">
          只用选中的
        </a-radio>
      </a-radio-group>
      <a-select
        v-if="!form.allServers"
        v-model:value="form.serverIds"
        mode="multiple"
        :options="serverOptions"
        placeholder="选择服务器"
        :status="submitted && !form.serverIds.length ? 'error' : undefined"
        not-found-content="还没有出口服务器"
      />
    </a-form-item>

    <div class="grid grid-cols-1 sm:grid-cols-2 gap-x-4">
      <a-form-item label="每期流量" extra="留空 = 不限量">
        <a-input-number v-model:value="form.quotaGb" :min="0" :max="100000" placeholder="不限量" addon-after="GB" class="w-full!" />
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
