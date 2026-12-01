<script setup lang="ts">
import type { OutboundRef, Rule, RuleMatch } from '@/api/types'
import type { RuleContext } from '@/utils/layers'
import { PlusOutlined } from '@antdv-next/icons'
import { computed, ref, useTemplateRef } from 'vue'
import ActionPicker from './ActionPicker.vue'
import { useNodesStore } from '@/stores/nodes'
import { smartInitialOutbound } from '@/utils/layers'
import { useExitAdapter } from '@/utils/ruleExit'
import { COND_META } from '@/utils/ruleTree'
import { describeRule, geoipName, geositeName } from '@/utils/rules'
import { classify, itemsToMatch, mixWarning } from '@/utils/smartInput'

/**
 * 「快速添加」: paste sites → recognised conditions → 走代理 / 直连 / 拦截 → 添加.
 * 「展开完整编辑」 hands the recognised conditions to a new rule opened inline in the list
 * (v0.16 page editor; no dialog).
 */
const props = defineProps<{
  /** preferred node for the outbound picker (device: its default outbound; node: this node) */
  defaultOutbound?: OutboundRef
  /** editor context; in the node context the picker starts at this node even if it is disabled */
  context?: RuleContext
}>()
const emit = defineEmits<{ add: [rule: Rule], advanced: [match: RuleMatch | null, outbound: OutboundRef] }>()

const nodesStore = useNodesStore()
/** v0.18: null = OutboundRef exits; the 规则方案 page provides its own (picker, sentence, start value) */
const exit = useExitAdapter()

const text = ref('')
const chosen = ref<OutboundRef>()
/** a node by default (people usually add a site because it should go through the proxy) */
const outbound = computed<OutboundRef | undefined>({
  get: () => chosen.value ?? (exit ? exit.initial as OutboundRef : smartInitialOutbound(props.context ?? 'device', props.defaultOutbound, nodesStore.preferredRef)),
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
  ? exit ? exit.describe(itemsToMatch(items.value), outbound.value) : describeRule({ match: itemsToMatch(items.value), outbound: outbound.value }, nodesStore.label)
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

function openAdvanced() {
  emit('advanced', items.value.length ? itemsToMatch(items.value) : null, outbound.value ?? 'direct')
  if (items.value.length)
    text.value = parsed.value.errors.map(e => e.input).join(' ')
}

/** Enter adds, Shift+Enter starts a new line */
function onEnter(e: KeyboardEvent) {
  if (e.shiftKey || e.isComposing)
    return
  e.preventDefault()
  add()
}

const examples = ['openai.com', 'https://github.com', '192.168.1.0/24', '8000-9000', 'geosite:netflix', '关键词:google']
</script>

<template>
  <div class="sy-smart">
    <div class="text-body-sm font-500 mb-2">
      快速添加
    </div>
    <a-textarea
      v-model:value="text"
      ref="inputRef"
      :auto-size="{ minRows: 1, maxRows: 6 }"
      placeholder="粘贴网址或域名，一行一个，例如 openai.com、*.google.com、1.1.1.1、geosite:netflix"
      allow-clear
      class="sy-smart-input"
      aria-label="输入网站、IP 或端口"
      @keydown.enter="onEnter"
    />

    <div v-if="!text.trim()" class="mt-2 text-caption color-ant-text-tertiary flex flex-wrap items-center gap-x-1.5 gap-y-1">
      <span>可以一次粘贴一整串（换行、空格或逗号分隔）。例如：</span>
      <a v-for="x in examples" :key="x" class="mono" @click.prevent="text = x">{{ x }}</a>
    </div>

    <div v-else class="mt-2 grid gap-1.5" aria-live="polite">
      <div v-if="items.length" class="flex flex-wrap items-center gap-1.5">
        <span v-for="it in items" :key="`${it.category}:${it.value}`" class="sy-chip">
          {{ it.value }}<i>→ {{ COND_META[it.category].label }}</i><em v-if="chipExtra(it.category, it.value)">{{ chipExtra(it.category, it.value) }}</em>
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
    </div>

    <div class="sy-smart-act">
      <!-- v0.18 #action: the exit picker (slot props value / update); default = ActionPicker -->
      <slot name="action" :value="outbound" :update="(v: OutboundRef | undefined) => (outbound = v)">
        <component :is="exit.picker" v-if="exit" v-model:value="outbound" />
        <ActionPicker v-else v-model:value="outbound" :context="context" :default-outbound="defaultOutbound" />
      </slot>
      <a-button type="primary" :disabled="!canAdd" @click="add">
        <template #icon>
          <PlusOutlined />
        </template>
        添加规则
      </a-button>
    </div>
    <div v-if="preview" class="mt-2 text-body-sm color-ant-text-secondary">
      添加后：{{ preview }}
      <span class="color-ant-text-tertiary">（会放在最前面，优先生效）</span>
    </div>
    <div class="mt-2 text-caption">
      <a role="button" tabindex="0" @click.prevent="openAdvanced" @keydown.enter.prevent="openAdvanced">需要更复杂的条件？在列表里展开完整编辑</a>
    </div>
  </div>
</template>

<style scoped>
.sy-smart {
  padding: 16px;
  border-radius: var(--sy-radius-lg);
  background: var(--sy-sunken);
}
.sy-smart-input :deep(textarea) {
  font-family: var(--sy-font-mono);
  font-size: 13px;
}
.sy-smart-act {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  justify-content: space-between;
  gap: 8px;
  margin-top: 12px;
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
