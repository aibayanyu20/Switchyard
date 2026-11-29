<script setup lang="ts">
import type { CondGroup } from '@/utils/ruleTree'
import { computed } from 'vue'
import { feedback } from '@/utils/feedback'
import { disableCombination, enableCombination, MAX_CHILDREN } from '@/utils/ruleTree'
import CondGroupEditor from './CondGroupEditor.vue'
import WhyNoConditions from './WhyNoConditions.vue'

/**
 * Visual condition builder (高级规则 / 自己写的规则集). Edits the tree in place; the parent
 * turns it into a RuleMatch with treeToMatch.
 */
withDefaults(defineProps<{
  /** inline rule sets: only conditions a rule set may contain */
  headless?: boolean
  title?: string
  /** empty groups to mark after a failed save (see emptyGroupIds) */
  errorIds?: readonly string[]
  /** how many groups the top level may hold (rule sets: one group per rule, up to 256) */
  maxGroups?: number
}>(), { headless: false, title: '当以下条件满足时', errorIds: () => [], maxGroups: MAX_CHILDREN })
const tree = defineModel<CondGroup>('tree', { required: true })

const combined = computed({
  get: () => tree.value.groups.length > 0,
  set: (on: boolean) => {
    if (on) {
      enableCombination(tree.value)
    }
    else if (!disableCombination(tree.value)) {
      feedback.message.warning('现在有多组条件，请先删到只剩一组，再取消组合')
    }
  },
})
</script>

<template>
  <div class="sy-rb">
    <div class="text-body-sm font-500">
      {{ title }}
    </div>
    <CondGroupEditor v-model:group="tree" :headless="headless" :error-ids="errorIds" :max-children="maxGroups" />
    <div class="sy-rb-toggles">
      <label class="sy-rb-toggle">
        <a-switch v-model:checked="tree.invert" size="small" />
        <span class="text-body-sm">反过来：不满足这些条件时才生效</span>
      </label>
      <label class="sy-rb-toggle">
        <a-switch v-model:checked="combined" size="small" />
        <span class="text-body-sm">组合条件（高级）</span>
        <span class="text-caption color-ant-text-tertiary">把条件分成几组，再选「并且 / 或者」</span>
      </label>
    </div>
    <WhyNoConditions v-if="!headless" />
  </div>
</template>

<style scoped>
.sy-rb { display: grid; gap: 10px; min-width: 0; }
.sy-rb-toggles { display: grid; gap: 6px; }
.sy-rb-toggle { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; cursor: pointer; }
</style>
