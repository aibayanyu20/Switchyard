<script setup lang="ts">
import type { OutboundRef, Rule } from '@/api/types'
import type { RuleScope } from '@/utils/ruleDocs'
import type { RuleWip } from '@/utils/ruleExit'
import type { RuleItem } from '@/utils/ruleItems'
import type { CondGroup } from '@/utils/ruleTree'
import { CopyOutlined, DeleteOutlined, UpOutlined } from '@antdv-next/icons'
import { computed, nextTick, onMounted, ref, useTemplateRef, watch } from 'vue'
import { useFailoverStatus } from '@/composables/useFailoverStatus'
import { useNodesStore } from '@/stores/nodes'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { sanitizeBackups, withBackups } from '@/utils/failover'
import { useExitAdapter } from '@/utils/ruleExit'
import { emptyGroupIds, matchToTree, newGroup, newRow, ruleSetNames, ruleWarnings, treeToMatch } from '@/utils/ruleTree'
import { describeRule } from '@/utils/rules'
import ActionPicker from './ActionPicker.vue'
import RuleBuilder from './RuleBuilder.vue'

/**
 * v0.16 the inline editor of one rule, right under its row (replaces the old 编辑规则 dialog).
 * Every change is applied live: a valid draft replaces the item's rule, an invalid one only
 * reports its problems (the item keeps its last valid rule and save stays blocked).
 */
const props = withDefaults(defineProps<{
  item: RuleItem
  scope: RuleScope
  /** device rules: reached through 旁路由 / has a proxy account */
  gateway?: boolean
  proxy?: boolean
  /** device: its default outbound; node: this node */
  defaultOutbound?: OutboundRef
  /** a save was attempted: mark empty groups */
  submitted?: boolean
}>(), { gateway: undefined, proxy: undefined, defaultOutbound: undefined, submitted: false })
const emit = defineEmits<{
  /** rule: the new valid rule (null while invalid); tree: the draft; problems: what blocks it;
   *  wip (v0.18): the exit / note / enabled as edited, also while the rule is invalid */
  change: [rule: Rule | null, tree: CondGroup, problems: string[], wip: RuleWip]
  collapse: []
  remove: []
  duplicate: []
}>()

const nodesStore = useNodesStore()
const ruleSetsStore = useRuleSetsStore()
void ruleSetsStore.ensure()
const failover = useFailoverStatus()
/** v0.18: null = OutboundRef exits with 备用节点; the 规则方案 page provides its own picker */
const exit = useExitAdapter()

const r0 = props.item.rule
const tree = ref<CondGroup>(props.item.tree ?? (Object.keys(r0.match ?? {}).length ? matchToTree(r0.match) : newGroup([newRow('domainSuffix')])))
const outbound = ref<OutboundRef | undefined>(r0.outbound)
const backups = ref<OutboundRef[]>([...(r0.backups ?? [])])
const note = ref(r0.note ?? '')
const enabled = ref(r0.enabled !== false)

/** v0.16: 备用节点 in use for this exit right now */
const activeIndex = computed(() => failover.lookup(outbound.value, backups.value)?.activeIndex ?? -1)
const known = computed(() => (ruleSetsStore.loaded ? ruleSetsStore.ruleSets.map(s => s.name) : undefined))
const checked = computed(() => treeToMatch(tree.value, { ruleSets: known.value }))
const warnings = computed(() => checked.value.match
  ? ruleWarnings(checked.value.match, { context: exit?.warnContext ?? props.scope, gateway: props.gateway, proxy: props.proxy })
  : [])
const usesSets = computed(() => (checked.value.match ? ruleSetNames(checked.value.match).length > 0 : false))
const problems = computed(() => [
  ...checked.value.problems,
  ...warnings.value.filter(w => w.level === 'error').map(w => w.text),
  ...(outbound.value ? [] : [exit?.required ?? '请选择命中后怎么走']),
])
const draft = computed<Rule | null>(() => {
  if (problems.value.length || !checked.value.match || !outbound.value)
    return null
  const base: Rule = { id: props.item.rule.id, enabled: enabled.value, match: checked.value.match, outbound: outbound.value, note: note.value.trim() }
  if (props.item.rule.stage === 'pre')
    base.stage = 'pre'
  if (exit && !exit.backups)
    return base
  return withBackups<Rule>(base, sanitizeBackups(outbound.value, backups.value))
})
const sentence = computed(() => draft.value
  ? exit ? exit.describe(draft.value.match, draft.value.outbound) : describeRule({ match: draft.value.match, outbound: draft.value.outbound, backups: draft.value.backups }, nodesStore.label, ruleSetsStore.label)
  : '')

// the row menu can toggle 启用 while the editor is open
watch(() => props.item.rule.enabled, (v) => {
  enabled.value = v !== false
})
// v0.18 adapter exits: the page may set the exit from outside (「＋ 新建分组…」 done)
if (exit) {
  watch(() => props.item.rule.outbound, (v) => {
    if (v)
      outbound.value = v
  })
}

// live apply (deep: RuleBuilder edits the tree in place)
watch([tree, outbound, backups, note, enabled, known, () => props.gateway], () => {
  emit('change', draft.value, tree.value, problems.value, { outbound: outbound.value, note: note.value.trim(), enabled: enabled.value })
}, { deep: true, immediate: true })

/** empty groups, marked after a failed save */
const errorIds = computed(() => (props.submitted && checked.value.problems.length ? emptyGroupIds(tree.value) : []))

const root = useTemplateRef<HTMLElement>('root')
function onKeydown(e: KeyboardEvent) {
  // Esc collapses unless a popup inside (select, dropdown) handled it
  if (e.key === 'Escape' && !e.defaultPrevented) {
    const t = e.target as HTMLElement | null
    if (t?.closest('.ant-select-open, .ant-select-dropdown'))
      return
    e.stopPropagation()
    emit('collapse')
  }
}
/** focus the first condition input (new rules) */
function focusFirst() {
  void nextTick(() => root.value?.querySelector<HTMLElement>('.sy-rie-body input, .sy-rie-body textarea')?.focus())
}
defineExpose({ focusFirst })
onMounted(() => {
  if (props.item.isNew)
    focusFirst()
})
</script>

<template>
  <div ref="root" class="sy-rie" role="region" :aria-label="`编辑规则`" @keydown="onKeydown">
    <div class="sy-rie-body">
      <RuleBuilder v-model:tree="tree" :error-ids="errorIds" />

      <section class="sy-rie-then">
        <div class="text-body-sm font-500">
          然后
        </div>
        <component :is="exit.picker" v-if="exit" v-model:value="outbound" />
        <ActionPicker
          v-else
          v-model:value="outbound"
          v-model:backups="backups"
          :context="scope"
          :default-outbound="scope === 'node' ? defaultOutbound : undefined"
          allow-drop
          with-backups
          :active-index="activeIndex"
        />
      </section>

      <div class="sy-rie-meta">
        <label class="sy-rie-field">
          <span class="text-body-sm color-ant-text-secondary">备注</span>
          <a-input v-model:value="note" placeholder="可选，例如「AI 服务」" :maxlength="100" aria-label="备注" />
        </label>
        <label class="sy-rie-switch">
          <span class="text-body-sm color-ant-text-secondary">启用</span>
          <a-switch v-model:checked="enabled" aria-label="启用这条规则" />
        </label>
      </div>

      <div v-if="sentence" class="sy-rie-sentence text-body-sm" aria-live="polite">
        <span class="color-ant-text-tertiary">这条规则的意思：</span>{{ sentence }}
      </div>
      <a-alert v-for="w in warnings.filter(x => x.level !== 'error')" :key="w.text" :type="w.level" show-icon :title="w.text" />
      <div v-if="usesSets" class="text-caption color-ant-text-tertiary">
        规则集在「分流规则 → 我的规则集」里管理。
      </div>
      <a-alert v-if="problems.length" class="sy-rie-problems" type="error" show-icon :title="item.isNew && !submitted ? '还没填完' : '还不能保存'">
        <template #description>
          <ul class="m-0 pl-4">
            <li v-for="p in problems" :key="p">
              {{ p }}
            </li>
          </ul>
        </template>
      </a-alert>
      <a-alert v-if="item.serverProblems.length" type="error" show-icon title="上次保存时服务器指出的问题">
        <template #description>
          <ul class="m-0 pl-4">
            <li v-for="p in item.serverProblems" :key="p">
              {{ p }}
            </li>
          </ul>
        </template>
      </a-alert>
    </div>

    <div class="sy-rie-foot">
      <span class="text-caption color-ant-text-tertiary">改动会直接用到这条规则，点页面底部「保存并生效」后生效</span>
      <span class="sy-rie-btns">
        <a-button size="small" @click="emit('duplicate')">
          <template #icon>
            <CopyOutlined />
          </template>
          复制一条
        </a-button>
        <a-button size="small" danger @click="emit('remove')">
          <template #icon>
            <DeleteOutlined />
          </template>
          删除
        </a-button>
        <a-button size="small" type="primary" ghost @click="emit('collapse')">
          <template #icon>
            <UpOutlined />
          </template>
          收起
        </a-button>
      </span>
    </div>
  </div>
</template>

<style scoped>
.sy-rie {
  display: grid;
  gap: 12px;
  padding: 16px;
  border: 1px solid var(--sy-accent);
  border-top: 0;
  border-radius: 0 0 var(--sy-radius-md) var(--sy-radius-md);
  background: var(--sy-surface);
  min-width: 0;
}
.sy-rie-body { display: grid; gap: 16px; min-width: 0; }
.sy-rie-then { display: grid; gap: 8px; }
.sy-rie-meta {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  gap: 12px;
  align-items: end;
}
.sy-rie-field, .sy-rie-switch { display: grid; gap: 4px; }
.sy-rie-switch { justify-items: start; }
.sy-rie-sentence {
  padding: 10px 12px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-accent-soft);
  color: var(--sy-fg);
  overflow-wrap: anywhere;
}
.sy-rie-foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding-top: 12px;
  border-top: 1px dashed var(--sy-line);
}
.sy-rie-btns { display: inline-flex; flex-wrap: wrap; gap: 8px; }
</style>
