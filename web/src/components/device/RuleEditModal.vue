<script setup lang="ts">
import type { OutboundRef, Rule, RuleMatch } from '@/api/types'
import type { RuleContext } from '@/utils/layers'
import type { CondGroup } from '@/utils/ruleTree'
import { computed, nextTick, ref, useTemplateRef, watch } from 'vue'
import ActionPicker from '@/components/rules/ActionPicker.vue'
import RuleBuilder from '@/components/rules/RuleBuilder.vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useNodesStore } from '@/stores/nodes'
import { useAdvanced } from '@/stores/prefs'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { smartInitialOutbound } from '@/utils/layers'
import { emptyGroupIds, matchToTree, newGroup, newRow, ruleSetNames, ruleWarnings, treeToMatch } from '@/utils/ruleTree'
import { describeRule } from '@/utils/rules'
import RuleJsonEditor from './RuleJsonEditor.vue'

/**
 * 高级规则: the visual condition builder (+ JSON for experts) for one rule. Used by the
 * device / node / global rule editors.
 */
const props = withDefaults(defineProps<{
  /** rule being edited; null = new rule */
  rule: Rule | null
  /** outbound preselected for a new rule (node rules: this node) */
  defaultOutbound?: OutboundRef
  /** v0.9: editor layer (warnings, 走代理 default) */
  context?: RuleContext
  /** v0.9 device rules: the device is reached through 旁路由 / has a proxy account */
  gateway?: boolean
  proxy?: boolean
  /** v0.9: start a new rule from these conditions (simple input → 高级编辑) */
  initialMatch?: RuleMatch | null
  initialOutbound?: OutboundRef
}>(), { defaultOutbound: undefined, context: 'device', gateway: undefined, proxy: undefined, initialMatch: null, initialOutbound: undefined })
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ save: [rule: Rule] }>()

const nodesStore = useNodesStore()
const ruleSetsStore = useRuleSetsStore()
const advanced = useAdvanced()

const tree = ref<CondGroup>(newGroup())
const outbound = ref<OutboundRef | undefined>()
const note = ref('')
const enabled = ref(true)
const tab = ref<'visual' | 'json'>('visual')
/** shown after a failed 保存 (live problems appear per field) */
const submitted = ref(false)

watch(open, (v) => {
  if (!v)
    return
  const r = props.rule
  if (r) {
    tree.value = matchToTree(r.match)
    outbound.value = r.outbound
    note.value = r.note
    enabled.value = r.enabled
  }
  else {
    tree.value = props.initialMatch ? matchToTree(props.initialMatch) : newGroup([newRow('domainSuffix')])
    outbound.value = props.initialOutbound ?? props.defaultOutbound ?? smartInitialOutbound(props.context, props.defaultOutbound, nodesStore.preferredRef)
    note.value = ''
    enabled.value = true
  }
  tab.value = 'visual'
  submitted.value = false
  void ruleSetsStore.ensure()
}, { immediate: true })

const known = computed(() => (ruleSetsStore.loaded ? ruleSetsStore.ruleSets.map(s => s.name) : undefined))
const checked = computed(() => treeToMatch(tree.value, { ruleSets: known.value }))
const sentence = computed(() => checked.value.match && outbound.value
  ? describeRule({ match: checked.value.match, outbound: outbound.value }, nodesStore.label, ruleSetsStore.label)
  : '')
const warnings = computed(() => checked.value.match
  ? ruleWarnings(checked.value.match, { context: props.context, gateway: props.gateway, proxy: props.proxy })
  : [])
const blocking = computed(() => warnings.value.filter(w => w.level === 'error'))
const usesSets = computed(() => (checked.value.match ? ruleSetNames(checked.value.match).length > 0 : false))

const current = computed<Rule | null>(() => checked.value.match && outbound.value
  ? { id: props.rule?.id ?? 0, enabled: enabled.value, match: checked.value.match, outbound: outbound.value, note: note.value.trim() }
  : null)

// ---- JSON (experts) ----
const jsonKey = ref(0)
const jsonRules = ref<Rule[]>([])
const jsonProblems = ref<string[]>([])
const nodeIds = computed(() => new Set(nodesStore.nodes.map(n => n.id)))
const tabOptions = [
  { label: '可视化', value: 'visual' },
  { label: 'JSON（专家）', value: 'json' },
]
function setTab(t: 'visual' | 'json') {
  if (t === tab.value)
    return
  if (t === 'json') {
    jsonRules.value = current.value ? [current.value] : props.rule ? [props.rule] : []
    jsonProblems.value = []
    jsonKey.value++
    tab.value = 'json'
    return
  }
  if (jsonProblems.value.length)
    return
  tab.value = 'visual'
}
function onJson(rules: Rule[] | null, problems: string[]) {
  if (rules && rules.length !== 1)
    problems = [...problems, rules.length ? '这里一次只编辑一条规则' : '请写一条规则']
  jsonProblems.value = problems
  if (!rules || rules.length !== 1)
    return
  const r = rules[0]!
  tree.value = matchToTree(r.match)
  outbound.value = r.outbound
  note.value = r.note
  enabled.value = r.enabled
}

/** empty groups, marked after a failed save */
const errorIds = computed(() => (submitted.value && checked.value.problems.length ? emptyGroupIds(tree.value) : []))
const bodyRef = useTemplateRef<HTMLElement>('body')

/** bring the first problem into view (the problem list sits below the builder) */
function revealProblem() {
  void nextTick(() => {
    const root = bodyRef.value
    const el = root?.querySelector('.sy-cge-card.is-error') ?? root?.querySelector('.sy-rem-problems')
    el?.scrollIntoView({ block: 'center', behavior: 'smooth' })
  })
}

function submit() {
  submitted.value = true
  if (tab.value === 'json' && jsonProblems.value.length)
    return
  if (!current.value || blocking.value.length) {
    revealProblem()
    return
  }
  emit('save', current.value)
  open.value = false
}
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="rule ? '编辑规则' : '高级规则'" :width="760" top>
    <div ref="body" class="sy-rem">
      <div v-if="advanced" class="flex justify-end">
        <a-segmented size="small" :value="tab" :options="tabOptions" aria-label="编辑方式" @change="(v: unknown) => setTab(v as 'visual' | 'json')" />
      </div>

      <template v-if="tab === 'visual'">
        <RuleBuilder v-model:tree="tree" :error-ids="errorIds" />

        <section class="sy-rem-then">
          <div class="text-body-sm font-500">
            然后
          </div>
          <ActionPicker v-model:value="outbound" :context="context" :default-outbound="defaultOutbound" allow-drop />
        </section>

        <a-form layout="vertical" class="sy-rem-meta" @submit.prevent>
          <a-form-item label="备注" class="mb-0!">
            <a-input v-model:value="note" placeholder="可选，例如「AI 服务」" :maxlength="100" />
          </a-form-item>
          <a-form-item label="启用" class="mb-0!">
            <a-switch v-model:checked="enabled" />
          </a-form-item>
        </a-form>

        <div v-if="sentence" class="sy-rem-sentence text-body-sm" aria-live="polite">
          <span class="color-ant-text-tertiary">这条规则的意思：</span>{{ sentence }}
        </div>
        <a-alert v-for="w in warnings" :key="w.text" :type="w.level" show-icon :title="w.text" />
        <div v-if="usesSets" class="text-caption color-ant-text-tertiary">
          规则集在「分流规则 → 我的规则集」里管理。
        </div>
        <a-alert v-if="submitted && checked.problems.length" class="sy-rem-problems" type="error" show-icon title="请修正以下问题">
          <template #description>
            <ul class="m-0 pl-4">
              <li v-for="p in checked.problems" :key="p">
                {{ p }}
              </li>
            </ul>
          </template>
        </a-alert>
        <a-alert v-else-if="submitted && !outbound" class="sy-rem-problems" type="error" show-icon title="请选择命中后走哪里" />
      </template>

      <RuleJsonEditor v-else :key="jsonKey" :rules="jsonRules" :node-ids="nodeIds" @change="onJson" />
    </div>
    <template #footer>
      <a-button @click="open = false">
        取消
      </a-button>
      <a-button type="primary" :disabled="tab === 'json' && jsonProblems.length > 0" @click="submit">
        {{ rule ? '确定' : '添加规则' }}
      </a-button>
    </template>
  </ResponsiveDialog>
</template>

<style scoped>
.sy-rem { display: grid; gap: 16px; min-width: 0; }
.sy-rem-then { display: grid; gap: 8px; }
.sy-rem-meta {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  gap: 12px;
  align-items: end;
}
.sy-rem-sentence {
  padding: 10px 12px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-accent-soft);
  color: var(--sy-fg);
  overflow-wrap: anywhere;
}
</style>
