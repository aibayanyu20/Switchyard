<script setup lang="ts">
import type { RowAction } from './RuleListRow.vue'
import type { OutboundRef, Rule } from '@/api/types'
import type { RuleScope } from '@/utils/ruleDocs'
import type { RuleWip } from '@/utils/ruleExit'
import type { RuleItem, Stage } from '@/utils/ruleItems'
import type { CondGroup } from '@/utils/ruleTree'
import { VueDraggable } from 'vue-draggable-plus'
import RuleInlineEditor from './RuleInlineEditor.vue'
import RuleListRow from './RuleListRow.vue'

/**
 * v0.16 one ordered list of rules (global rules: one per stage) with drag sorting; the
 * expanded row shows its inline editor right below it.
 */
const props = withDefaults(defineProps<{
  scope: RuleScope
  stage: Stage
  /** global: the 前置 / 后置 lists share this drag group (dragging across changes the stage) */
  group?: string
  expandedUid: number | null
  flashUid?: number | null
  /** highlight of the row at this index (saved order) */
  markOf?: (index: number) => 'matched' | 'uncertain' | null
  submitted?: boolean
  gateway?: boolean
  proxy?: boolean
  defaultOutbound?: OutboundRef
  /** show 移到前置 / 移到后置 in the row menu */
  stages?: boolean
}>(), { group: undefined, flashUid: null, markOf: () => null, submitted: false, gateway: undefined, proxy: undefined, defaultOutbound: undefined, stages: false })
const list = defineModel<RuleItem[]>('list', { required: true })
const emit = defineEmits<{
  toggle: [uid: number]
  change: [uid: number, rule: Rule | null, tree: CondGroup, problems: string[], wip: RuleWip]
  action: [uid: number, key: RowAction]
  collapse: [uid: number]
}>()

const stageLabel = () => (props.stages ? (props.stage === 'pre' ? '移到后置' : '移到前置') : undefined)
</script>

<template>
  <VueDraggable
    v-model="list"
    handle=".sy-grip"
    :animation="150"
    :group="group"
    class="sy-rlv"
    :class="{ 'is-empty': !list.length }"
  >
    <div
      v-for="(it, i) in list"
      :key="it.uid"
      class="sy-rlv-item"
      :class="{ 'sy-rlv-flash': flashUid === it.uid }"
      :data-uid="it.uid"
    >
      <RuleListRow
        :rule="it.rule"
        :index="i"
        :mark="markOf(i)"
        :draggable="list.length >= 2 || !!group"
        :expanded="expandedUid === it.uid"
        :invalid="it.problems.length > 0"
        :server-error="it.serverProblems.length > 0"
        :is-new="it.isNew"
        :stage-label="stageLabel()"
        :can-up="i > 0"
        :can-down="i < list.length - 1"
        class="sy-rule-row"
        @toggle="emit('toggle', it.uid)"
        @action="k => emit('action', it.uid, k)"
      />
      <RuleInlineEditor
        v-if="expandedUid === it.uid"
        :item="it"
        :scope="scope"
        :gateway="gateway"
        :proxy="proxy"
        :default-outbound="defaultOutbound"
        :submitted="submitted"
        @change="(r, t, p, w) => emit('change', it.uid, r, t, p, w)"
        @collapse="emit('collapse', it.uid)"
        @remove="emit('action', it.uid, 'remove')"
        @duplicate="emit('action', it.uid, 'duplicate')"
      />
    </div>
  </VueDraggable>
</template>

<style scoped>
.sy-rlv {
  display: grid;
  gap: 8px;
}
.sy-rlv.is-empty {
  min-height: 12px;
}
.sy-rlv-item {
  min-width: 0;
  border-radius: var(--sy-radius-md);
}
.sy-rlv-flash :deep(.sy-rule) {
  border-color: var(--sy-warn);
  box-shadow: 0 0 0 2px var(--sy-warn-soft);
}
</style>
