<script setup lang="ts">
import type { OutboundRef, Rule } from '@/api/types'
import type { RuleContext } from '@/utils/layers'
import { PlusOutlined } from '@antdv-next/icons'
import { computed, ref, useTemplateRef } from 'vue'
import DeadNodeHint from '@/components/common/DeadNodeHint.vue'
import OutboundSelect from '@/components/common/OutboundSelect.vue'
import { useNodesStore } from '@/stores/nodes'
import { smartInitialOutbound } from '@/utils/layers'
import { describeRule, geoipName, geositeName } from '@/utils/rules'
import { classify, itemsToMatch, mixWarning, SMART_CATEGORY_LABEL } from '@/utils/smartInput'

const props = defineProps<{
  /** preferred node for the outbound picker (device: its default outbound; node: this node) */
  defaultOutbound?: OutboundRef
  /** editor context; in the node context the picker starts at this node even if it is disabled */
  context?: RuleContext
}>()
const emit = defineEmits<{ add: [rule: Rule] }>()

const nodesStore = useNodesStore()

const text = ref('')
const chosen = ref<OutboundRef>()
/** a node by default (people usually add a site because it should go through the proxy) */
const outbound = computed<OutboundRef | undefined>({
  get: () => chosen.value ?? smartInitialOutbound(props.context ?? 'device', props.defaultOutbound, nodesStore.preferredRef),
  set: (v) => { chosen.value = v },
})

const parsed = computed(() => classify(text.value))

const inputRef = useTemplateRef<{ focus: () => void }>('inputRef')
/** focus the input (「添加规则」 buttons) */
function focus() {
  inputRef.value?.focus()
}
defineExpose({ focus })
const items = computed(() => parsed.value.items)
const hints = computed(() => [...new Set(items.value.map(i => i.hint).filter((h): h is string => !!h))])
const warning = computed(() => mixWarning(items.value))
const preview = computed(() => items.value.length && outbound.value
  ? describeRule({ match: itemsToMatch(items.value), outbound: outbound.value }, nodesStore.label)
  : '')

function chipExtra(category: string, value: string): string {
  if (category === 'geosite')
    return geositeName(value)
  if (category === 'geoip')
    return geoipName(value)
  return ''
}

const canAdd = computed(() => items.value.length > 0 && !!outbound.value)

function add() {
  if (!canAdd.value)
    return
  emit('add', {
    id: 0,
    enabled: true,
    match: itemsToMatch(items.value),
    outbound: outbound.value!,
    note: '',
  })
  // keep the tokens we could not understand so the user can fix and re-add them
  text.value = parsed.value.errors.map(e => e.input).join(' ')
}

const examples = ['openai.com', 'https://github.com', '192.168.1.0/24', '8000-9000', 'geosite:netflix', '关键词:google']
</script>

<template>
  <div class="sy-smart">
    <div class="text-body-sm font-500 mb-2">
      添加一个网站 / IP / 端口
    </div>
    <div class="flex flex-wrap items-center gap-2">
      <a-input
        v-model:value="text"
        ref="inputRef"
        placeholder="输入网址或关键词，比如 openai.com、netflix"
        allow-clear
        class="sy-smart-input flex-1 min-w-[220px]"
        aria-label="输入网站、IP 或端口"
        @press-enter="add"
      />
      <span class="text-body-sm color-ant-text-secondary">时走</span>
      <OutboundSelect v-model:value="outbound" compact class="w-[200px]!" />
      <a-button type="primary" :disabled="!canAdd" @click="add">
        <template #icon>
          <PlusOutlined />
        </template>
        添加
      </a-button>
    </div>
    <DeadNodeHint v-model:value="outbound" class="mt-2" />

    <div v-if="!text.trim()" class="mt-2 text-caption color-ant-text-tertiary flex flex-wrap items-center gap-x-1.5 gap-y-1">
      <span>可以直接粘贴网址或一整串列表（用空格、逗号或换行分隔）。例如：</span>
      <a v-for="x in examples" :key="x" class="mono" @click.prevent="text = x">{{ x }}</a>
    </div>

    <div v-else class="mt-2 grid gap-1.5" aria-live="polite">
      <div v-if="items.length" class="flex flex-wrap items-center gap-1.5">
        <span class="text-caption color-ant-text-tertiary">将匹配：</span>
        <span v-for="it in items" :key="`${it.category}:${it.value}`" class="sy-chip">
          <i>{{ SMART_CATEGORY_LABEL[it.category] }}</i>{{ it.value }}<em v-if="chipExtra(it.category, it.value)">{{ chipExtra(it.category, it.value) }}</em>
        </span>
      </div>
      <div v-for="h in hints" :key="h" class="text-caption color-ant-text-tertiary">
        · {{ h }}
      </div>
      <div v-for="e in parsed.errors" :key="e.input" class="text-caption color-ant-error">
        · {{ e.error }}
      </div>
      <div v-if="warning" class="text-caption color-ant-warning">
        · {{ warning }}
      </div>
      <div v-if="preview" class="text-body-sm color-ant-text-secondary">
        添加后：{{ preview }}
        <span class="color-ant-text-tertiary">（会放在最前面，优先生效）</span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.sy-smart {
  padding: 16px;
  border-radius: var(--sy-radius-lg);
  background: var(--sy-sunken);
}
.sy-smart-input :deep(input) {
  font-family: var(--sy-font-mono);
  font-size: 13px;
}
.sy-chip {
  display: inline-flex;
  align-items: baseline;
  gap: 5px;
  padding: 1px 7px;
  border-radius: var(--sy-radius-sm);
  background: var(--sy-surface);
  font-family: var(--sy-font-mono);
  font-size: 12px;
  line-height: 20px;
  color: var(--sy-fg);
  word-break: break-all;
}
.sy-chip i, .sy-chip em {
  font-style: normal;
  font-family: var(--sy-font-body);
  font-size: 11px;
  color: var(--sy-muted);
}
.sy-chip em { color: var(--sy-signal); }
</style>
