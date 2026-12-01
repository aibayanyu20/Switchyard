<script setup lang="ts">
import type { OutboundRef, Rule, RuleMatch } from '@/api/types'
import type { RuleScope } from '@/utils/ruleDocs'
import type { Stage } from '@/utils/ruleItems'
import type { RulePack } from '@/utils/presets'
import { BulbOutlined, DownOutlined, PlusOutlined } from '@antdv-next/icons'
import { computed, useTemplateRef } from 'vue'
import { EXAMPLE_GROUPS, examplesFor } from '@/utils/ruleExamples'
import QuickPacks from './QuickPacks.vue'
import SmartRuleInput from './SmartRuleInput.vue'

/**
 * v0.16 top of the visual rules editor: paste sites (SmartRuleInput), 常用 packs,
 * 「+ 新建规则」 (opens an empty rule inline) and 「从示例添加」.
 */
const props = withDefaults(defineProps<{
  scope: RuleScope
  /** the rules of the target list (QuickPacks marks packs already added) */
  rules: Rule[]
  defaultOutbound?: OutboundRef
  /** global: choose 前置 / 后置 for new rules */
  stages?: boolean
}>(), { defaultOutbound: undefined, stages: false })
const target = defineModel<Stage>('target', { default: 'pre' })
const emit = defineEmits<{
  add: [rule: Rule]
  advanced: [match: RuleMatch | null, outbound: OutboundRef]
  pack: [pack: RulePack, outbound: OutboundRef]
  create: []
  example: [id: string]
}>()

const smart = useTemplateRef<{ focus: () => void }>('smart')
defineExpose({ focus: () => smart.value?.focus() })

const exampleMenu = computed(() => {
  const list = examplesFor(props.scope)
  return EXAMPLE_GROUPS
    .map(g => ({ g, items: list.filter(e => e.group === g) }))
    .filter(x => x.items.length)
    .map(x => ({
      type: 'group' as const,
      key: `g-${x.g}`,
      label: x.g,
      children: x.items.map(e => ({ key: e.id, label: e.title, title: e.explain })),
    }))
})
const stageOptions = [
  { label: '加到前置', value: 'pre' },
  { label: '加到后置', value: '' },
]
</script>

<template>
  <div class="sy-rqa">
    <SmartRuleInput ref="smart" :default-outbound="defaultOutbound" :context="scope" @add="r => emit('add', r)" @advanced="(m, o) => emit('advanced', m, o)" />
    <div class="sy-rqa-row">
      <QuickPacks :rules="rules" :default-outbound="defaultOutbound" :context="scope" @add="(p, o) => emit('pack', p, o)" />
      <span class="sy-rqa-btns">
        <a-segmented v-if="stages" v-model:value="target" size="small" :options="stageOptions" aria-label="新规则加到哪一组" />
        <a-button @click="emit('create')">
          <template #icon>
            <PlusOutlined />
          </template>
          新建规则
        </a-button>
        <a-dropdown :menu="{ items: exampleMenu }" :styles="{ menu: { maxHeight: '60vh', overflowY: 'auto' } }" :trigger="['click']" placement="bottomRight" @menu-click="(e: { key: string | number }) => emit('example', String(e.key))">
          <a-button>
            <template #icon>
              <BulbOutlined />
            </template>
            从示例添加
            <DownOutlined class="text-caption" />
          </a-button>
        </a-dropdown>
      </span>
    </div>
  </div>
</template>

<style scoped>
.sy-rqa {
  display: grid;
  gap: 12px;
  min-width: 0;
}
.sy-rqa-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.sy-rqa-btns {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
</style>
