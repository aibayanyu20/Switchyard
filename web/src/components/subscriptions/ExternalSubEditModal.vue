<script setup lang="ts">
import type { ExternalSub, ExternalSubInput } from '@/api/types'
import { computed, reactive, ref, watch } from 'vue'
import { externalSubsApi } from '@/api'
import FetchServerSelect from '@/components/relays/FetchServerSelect.vue'
import RelaySelect from '@/components/relays/RelaySelect.vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { feedback } from '@/utils/feedback'
import { NODES_DIRECT_LABEL, VIA_HELP, viaChoiceOf, viaPatch } from '@/utils/fetchVia'
import { INTERVAL_OPTIONS } from '@/utils/subscriptions'

/** 添加 / 编辑外部订阅 (机场订阅): name, URL, UA, interval, 导入规则, 规则也用于本机设备. */
const props = defineProps<{ sub: ExternalSub | null }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ saved: [s: ExternalSub] }>()
const store = useSubscriptionsStore()
const nodesStore = useNodesStore()

const relaysStore = useRelaysStore()
void relaysStore.ensure()
const hasServers = computed(() => relaysStore.relays.length > 0)

const draft = reactive({ name: '', url: '', ua: '', intervalMin: 720, importRules: true, applyLocal: true, enabled: true })
/** 下载订阅经由 / 节点经由中转机; 0 = direct */
const via = reactive(viaChoiceOf(null))
const saving = ref(false)
const submitted = ref(false)

watch(open, (v) => {
  if (!v)
    return
  const s = props.sub
  Object.assign(via, viaChoiceOf(s))
  draft.name = s?.name ?? ''
  draft.url = ''
  draft.ua = s?.ua ?? ''
  draft.intervalMin = s?.intervalMin ?? 720
  draft.importRules = s?.importRules ?? true
  draft.applyLocal = s?.applyLocal ?? true
  draft.enabled = s?.enabled ?? true
  submitted.value = false
}, { immediate: true })

const urlOk = computed(() => /^https?:\/\/\S+$/i.test(draft.url.trim()))
const problems = computed(() => {
  const p: string[] = []
  if (!draft.name.trim())
    p.push('请填写名称')
  if (!props.sub && !urlOk.value)
    p.push('请填写 http:// 或 https:// 开头的订阅地址')
  if (props.sub && draft.url.trim() && !urlOk.value)
    p.push('订阅地址要以 http:// 或 https:// 开头')
  return p
})
const urlExtra = computed(() => props.sub ? `现在：${props.sub.urlHint}。留空 = 不改；填了会马上重新更新` : '机场给你的订阅链接（Clash 格式最好，也支持通用链接）')
const urlError = computed(() => problems.value.some(p => p.includes('地址')))
const intervalOptions = computed(() => INTERVAL_OPTIONS.some(o => o.value === draft.intervalMin)
  ? INTERVAL_OPTIONS
  : [...INTERVAL_OPTIONS, { label: `每 ${draft.intervalMin} 分钟`, value: draft.intervalMin }])

async function submit() {
  submitted.value = true
  if (problems.value.length)
    return
  const body: ExternalSubInput = {
    name: draft.name.trim(),
    ua: draft.ua.trim(),
    intervalMin: draft.intervalMin,
    importRules: draft.importRules,
    applyLocal: draft.applyLocal,
    enabled: draft.enabled,
    ...viaPatch({ ...via }, props.sub ? viaChoiceOf(props.sub) : null),
  }
  if (draft.url.trim())
    body.url = draft.url.trim()
  saving.value = true
  try {
    if (props.sub) {
      const r = await externalSubsApi.update(props.sub.id, body)
      store.upsertExternal(r.subscription)
      feedback.message.success(body.url ? '已保存并重新更新' : '已保存')
      emit('saved', r.subscription)
    }
    else {
      const r = await externalSubsApi.create(body)
      store.upsertExternal(r.subscription)
      if (r.error)
        feedback.message.warning(`已添加，但第一次更新失败：${r.error}`)
      else feedback.message.success(`已添加，导入 ${r.result?.added ?? 0} 个节点、${r.result?.rules ?? 0} 条规则`)
      emit('saved', r.subscription)
    }
    void nodesStore.load()
    open.value = false
  }
  catch {}
  finally {
    saving.value = false
  }
}
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="sub ? `编辑 · ${sub.name}` : '添加外部订阅'" :width="600">
    <a-form layout="vertical" @submit.prevent>
      <a-form-item label="名称" required :validate-status="submitted && !draft.name.trim() ? 'error' : undefined">
        <a-input v-model:value="draft.name" :maxlength="64" placeholder="例如「某机场」" />
      </a-form-item>
      <a-form-item
        :label="sub ? '新的订阅地址' : '订阅地址'"
        :required="!sub"
        :validate-status="submitted && urlError ? 'error' : undefined"
        :extra="urlExtra"
      >
        <a-input v-model:value="draft.url" class="mono" placeholder="粘贴机场给你的订阅链接" autocomplete="off" />
      </a-form-item>
      <div class="grid grid-cols-1 sm:grid-cols-2 gap-x-4">
        <a-form-item label="更新频率">
          <a-select v-model:value="draft.intervalMin" :options="intervalOptions" />
        </a-form-item>
        <a-form-item label="UA" extra="留空 = 用系统设置里的">
          <a-input v-model:value="draft.ua" class="mono" placeholder="例如 clash.meta" />
        </a-form-item>
      </div>
      <template v-if="hasServers">
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-x-4">
          <a-form-item label="下载订阅经由">
            <FetchServerSelect v-if="open" v-model:value="via.fetchServerId" />
          </a-form-item>
          <a-form-item label="节点经由中转机">
            <RelaySelect v-model:value="via.nodesRelayId" class="w-full" :none-label="NODES_DIRECT_LABEL" />
          </a-form-item>
        </div>
        <div class="text-caption text-sy-faint -mt-2 mb-4 sy-break">
          {{ VIA_HELP }}
        </div>
      </template>
      <a-form-item class="mb-2!">
        <label class="sy-row cursor-pointer">
          <a-switch v-model:checked="draft.importRules" size="small" />
          <span class="text-body-sm">导入规则</span>
        </label>
        <div class="text-caption text-sy-faint mt-1">
          把机场订阅里的分流规则也拿过来，排在你自己的规则后面
        </div>
      </a-form-item>
      <a-form-item class="mb-2!">
        <label class="sy-row cursor-pointer">
          <a-switch v-model:checked="draft.applyLocal" size="small" :disabled="!draft.importRules" />
          <span class="text-body-sm">规则也用于本机设备</span>
        </label>
        <div class="text-caption text-sy-faint mt-1">
          设备的默认出口是这个订阅的节点时，也按它的规则分流
        </div>
      </a-form-item>
      <a-form-item v-if="sub" label="启用" class="mb-0!">
        <a-switch v-model:checked="draft.enabled" />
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
    <template #footer>
      <a-button @click="open = false">
        取消
      </a-button>
      <a-button type="primary" :loading="saving" @click="submit">
        {{ sub ? '保存' : '添加并更新' }}
      </a-button>
    </template>
  </ResponsiveDialog>
</template>
