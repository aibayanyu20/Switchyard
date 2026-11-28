<script setup lang="ts">
import type { OutboundRef, Rule } from '@/api/types'
import type { RuleDraft } from '@/utils/rules'
import { ref, watch } from 'vue'
import OutboundSelect from '@/components/common/OutboundSelect.vue'
import { draftToMatch, emptyDraft, MATCHER_CATEGORIES, ruleToDraft } from '@/utils/rules'

const props = defineProps<{
  /** rule being edited; null = new rule */
  rule: Rule | null
  /** outbound preselected for a new rule (node rules: this node) */
  defaultOutbound?: OutboundRef
}>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ save: [rule: Rule] }>()

const draft = ref<RuleDraft>(emptyDraft())
const problems = ref<string[]>([])

watch(open, (v) => {
  if (!v)
    return
  draft.value = props.rule ? ruleToDraft(props.rule) : emptyDraft(props.defaultOutbound)
  problems.value = []
}, { immediate: true })

const destCats = MATCHER_CATEGORIES.filter(c => c.kind === 'dest')
const portCats = MATCHER_CATEGORIES.filter(c => c.kind === 'port')
const separators = [',', '，', ' ', '\n', '\t', ';']

const networkOptions = [
  { label: '不限', value: '' },
  { label: 'TCP', value: 'tcp' },
  { label: 'UDP', value: 'udp' },
]

function submit() {
  const { match, problems: p } = draftToMatch(draft.value)
  problems.value = p
  if (p.length)
    return
  emit('save', {
    id: props.rule?.id ?? 0,
    enabled: draft.value.enabled,
    match,
    outbound: draft.value.outbound,
    note: draft.value.note.trim(),
  })
  open.value = false
}
</script>

<template>
  <a-modal v-model:open="open" :title="rule ? '高级编辑' : '高级添加'" :width="680" ok-text="确定" destroy-on-hidden @ok="submit">
    <a-alert type="info" show-icon class="mb-4">
      <template #title>
        同一栏里写多个值，命中任意一个就算；「目标」和「端口」都填了时，要同时满足。
      </template>
      <template #description>
        geosite = 网站分类（如 cn 国内网站、netflix、category-ads-all 广告）；geoip = IP 归属地（如 cn 国内 IP、private 内网）。IP 段和 geoip 只在访问的是 IP 地址时才判断。
      </template>
    </a-alert>
    <a-form layout="vertical">
      <div class="text-[12.5px] font-500 color-ant-text-secondary mb-2">
        目标（任一命中即可）
      </div>
      <div class="grid grid-cols-1 sm:grid-cols-2 gap-x-4">
        <a-form-item v-for="c in destCats" :key="c.key" :label="c.label" class="mb-3!">
          <a-select
            v-model:value="draft[c.key]"
            mode="tags"
            :token-separators="separators"
            :placeholder="c.placeholder"
            :open="false"
            :suffix-icon="null"
            class="mono-tags"
          />
        </a-form-item>
      </div>
      <div class="text-[12.5px] font-500 color-ant-text-secondary mb-2 mt-1">
        端口与协议（与目标同时满足）
      </div>
      <div class="grid grid-cols-1 sm:grid-cols-3 gap-x-4">
        <a-form-item v-for="c in portCats" :key="c.key" :label="c.label" class="mb-3!">
          <a-select
            v-model:value="draft[c.key]"
            mode="tags"
            :token-separators="separators"
            :placeholder="c.placeholder"
            :open="false"
            :suffix-icon="null"
            class="mono-tags"
          />
        </a-form-item>
        <a-form-item label="网络" class="mb-3!">
          <a-select v-model:value="draft.network" :options="networkOptions" />
        </a-form-item>
      </div>
      <a-divider class="my-3!" />
      <div class="grid grid-cols-1 sm:grid-cols-[1fr_1fr_auto] gap-x-4">
        <a-form-item label="出口" required>
          <OutboundSelect v-model:value="draft.outbound" />
        </a-form-item>
        <a-form-item label="备注">
          <a-input v-model:value="draft.note" placeholder="可选" />
        </a-form-item>
        <a-form-item label="启用">
          <a-switch v-model:checked="draft.enabled" />
        </a-form-item>
      </div>
      <a-alert v-if="problems.length" type="error" show-icon title="请修正以下问题">
        <template #description>
          <ul class="m-0 pl-4">
            <li v-for="p in problems" :key="p">
              {{ p }}
            </li>
          </ul>
        </template>
      </a-alert>
    </a-form>
  </a-modal>
</template>

<style scoped>
.mono-tags :deep(.ant-select-selection-item-content) {
  font-family: var(--sy-font-mono);
  font-size: 12px;
}
</style>
