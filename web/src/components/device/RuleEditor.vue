<script setup lang="ts">
import type { OutboundRef, Rule, RuleMatch } from '@/api/types'
import type { RuleContext } from '@/utils/layers'
import type { RulePack } from '@/utils/presets'
import { ArrowRightOutlined } from '@antdv-next/icons'
import { computed, nextTick, ref, useTemplateRef, watch } from 'vue'
import { VueDraggable } from 'vue-draggable-plus'
import OutboundTag from '@/components/common/OutboundTag.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import UnsavedBar from '@/components/ui/UnsavedBar.vue'
import { countChanges } from '@/composables/useDraft'
import { useNodesStore } from '@/stores/nodes'
import { useAdvanced } from '@/stores/prefs'
import { closeProblemsNotice, feedback } from '@/utils/feedback'
import { rulesSnapshot } from '@/utils/layers'
import { addPack } from '@/utils/presets'
import { cloneRules } from '@/utils/rules'
import { keepRuleIds } from '@/utils/ruleStages'
import QuickPacks from './QuickPacks.vue'
import RuleEditModal from './RuleEditModal.vue'
import RuleJsonEditor from './RuleJsonEditor.vue'
import RuleRow from './RuleRow.vue'
import SmartRuleInput from './SmartRuleInput.vue'

/**
 * Ordered rule list editor shared by device rules, node rules and global rules.
 * device: `defaultOutbound` is the device's fallback.
 * node:   `defaultOutbound` is this node's ref; quick packs' "走代理" means this node.
 * global: no fallback of its own (each device's default outbound applies).
 */
const props = withDefaults(defineProps<{
  /** saved rule list from the server */
  rules: Rule[]
  defaultOutbound?: OutboundRef
  context?: RuleContext
  saving: boolean
  /** explain result to highlight: matched index (-1 = default outbound, null = decided elsewhere) and uncertain indices */
  highlight?: { matched: number | null, uncertain: number[] } | null
  /** card title (defaults per context) */
  title?: string
  subtitle?: string
  /** render without the card chrome (inside a drawer) */
  bare?: boolean
  /** v0.8 novice mode: no JSON, no layer explanation, no 高级添加 */
  simple?: boolean
  /** v0.8: show the 表单 / JSON switch in the header (only when advanced features are on) */
  modeToggle?: boolean
  /** v0.8: the parent renders its own UnsavedBar (use the exposed save / undo / count) */
  hideSaveBar?: boolean
  /** v0.9 device rules: reached through 旁路由 (ICMP / source conditions apply) */
  gateway?: boolean
  /** v0.9 device rules: has a proxy account */
  proxy?: boolean
  /** device rules: enabled global rules that also apply to this device (empty-state wording) */
  inheritedCount?: number
  /** v0.11 global rules: row menu item that hands the rule to the parent (「移到前置」) */
  moveLabel?: string
  /** v0.11: replaces the 「之后」 text under the list (global context) */
  afterText?: string
  /** v0.11: empty-list text (global context) */
  emptyText?: string
}>(), { defaultOutbound: undefined, context: 'device', highlight: null, title: undefined, subtitle: undefined, bare: false, simple: false, modeToggle: true, hideSaveBar: false, gateway: undefined, proxy: undefined, inheritedCount: 0, moveLabel: undefined, afterText: undefined, emptyText: undefined })
const emit = defineEmits<{ save: [rules: Rule[]], dirtyChange: [dirty: boolean], move: [rule: Rule] }>()

const nodesStore = useNodesStore()
const advanced = useAdvanced()
/** JSON editing is available (header switch or the exposed setMode) */
const jsonAllowed = computed(() => !props.simple && advanced.value)

interface Item { uid: number, rule: Rule }
let uidSeq = 0
const toItems = (rs: Rule[]): Item[] => cloneRules(rs).map(rule => ({ uid: ++uidSeq, rule }))

const items = ref<Item[]>(toItems(props.rules))
const mode = ref<'form' | 'json'>('form')
/** JSON mode: last parse problems (rules list keeps the last valid state) */
const jsonProblems = ref<string[]>([])

// reset only when the saved list really changed (an update that leaves
// the rules untouched must not discard unsaved edits). Ids count too: after a
// save, new rules come back with server ids that later saves must send back.
watch(() => `${rulesSnapshot(props.rules)}|${props.rules.map(r => r.id).join(',')}`, () => {
  items.value = toItems(props.rules)
  jsonProblems.value = []
  jsonKey.value++
})
const dirty = computed(() => jsonProblems.value.length > 0 || rulesSnapshot(items.value.map(i => i.rule)) !== rulesSnapshot(props.rules))
watch(dirty, d => emit('dirtyChange', d))
/** changed rules (UnsavedBar count); JSON errors count as at least one */
const count = computed(() => {
  const n = countChanges(items.value.map(i => i.rule), props.rules)
  return dirty.value ? Math.max(1, n) : 0
})

const LABELS: Record<RuleContext, { title: string, subtitle: string }> = {
  device: { title: '例外规则', subtitle: '哪些网站不按默认方式走' },
  node: { title: '节点规则', subtitle: '默认出口是这个节点的设备都会用到' },
  global: { title: '分流规则', subtitle: '对所有设备生效的例外' },
}
const labels = computed(() => LABELS[props.context])

const editOpen = ref(false)
const editingUid = ref<number | null>(null)
const editingRule = computed(() => items.value.find(i => i.uid === editingUid.value)?.rule ?? null)
/** v0.9: conditions handed over from the simple input (「用高级编辑」) */
const startMatch = ref<RuleMatch | null>(null)
const startOutbound = ref<OutboundRef>()

/** 高级编辑 from the simple input: a new rule starting from what was typed */
function openAdvanced(match: RuleMatch | null, outbound: OutboundRef) {
  editingUid.value = null
  startMatch.value = match
  startOutbound.value = outbound
  editOpen.value = true
}
function openEdit(uid: number) {
  editingUid.value = uid
  startMatch.value = null
  editOpen.value = true
}
function onSaveRule(r: Rule) {
  const i = items.value.findIndex(x => x.uid === editingUid.value)
  if (i >= 0) {
    items.value[i] = { uid: items.value[i]!.uid, rule: r }
    return
  }
  // new rules go first, like the simple input, so they win over broader ones below
  items.value.unshift({ uid: ++uidSeq, rule: r })
  feedback.message.success('已添加到第 1 条，点「保存并生效」后生效')
}
/** 智能输入: new rules go first so they win over broader ones below */
function onSmartAdd(r: Rule) {
  items.value.unshift({ uid: ++uidSeq, rule: r })
  feedback.message.success('已添加到第 1 条，点「保存并生效」后生效')
}

/** 快捷添加: addPack decides placement; keep uids of untouched rules for stable drag keys */
function onPackAdd(pack: RulePack, outbound: OutboundRef) {
  const byRule = new Map(items.value.map(it => [it.rule, it.uid]))
  const next = addPack(items.value.map(it => it.rule), pack, outbound)
  items.value = next.map(rule => ({ uid: byRule.get(rule) ?? ++uidSeq, rule }))
  feedback.message.success(`已添加「${pack.label}」，点「保存并生效」后生效`)
}

function removeAt(i: number) {
  items.value.splice(i, 1)
}
function toggleAt(i: number, enabled: boolean) {
  items.value[i]!.rule.enabled = enabled
}
function undo() {
  closeProblemsNotice()
  items.value = toItems(props.rules)
  jsonProblems.value = []
  jsonKey.value++
}
/** the edited list, or null (with a message) while the JSON has errors */
function collect(): Rule[] | null {
  if (jsonProblems.value.length) {
    feedback.message.error('JSON 里还有错误，改好后再保存')
    return null
  }
  return items.value.map(i => i.rule)
}
function save() {
  const rules = collect()
  if (rules)
    emit('save', rules)
}
/** v0.11: hand a row to the parent (moved to another list) */
function moveAt(i: number) {
  const [it] = items.value.splice(i, 1)
  if (it)
    emit('move', it.rule)
}
/** v0.11: take a rule from another list (top or bottom), keeping its id */
function insert(rule: Rule, at: 'top' | 'bottom') {
  const it = { uid: ++uidSeq, rule }
  if (at === 'top')
    items.value.unshift(it)
  else items.value.push(it)
}

// ---- v0.11 jump to a row (规则体检) ----
const flashUid = ref<number | null>(null)
let flashTimer: ReturnType<typeof setTimeout> | undefined
const rowsEl = useTemplateRef<HTMLElement>('rows')
/** scroll to and briefly highlight the rule with this id (else the saved index); false when it is not here */
async function flashRule(id: number, savedIndex?: number): Promise<boolean> {
  let it = id > 0 ? items.value.find(x => x.rule.id === id) : undefined
  if (!it && savedIndex !== undefined && !dirty.value)
    it = items.value[savedIndex]
  if (!it)
    return false
  if (mode.value === 'json')
    setMode('form')
  if (mode.value === 'json')
    return true
  flashUid.value = it.uid
  clearTimeout(flashTimer)
  flashTimer = setTimeout(() => (flashUid.value = null), 2400)
  await nextTick()
  rowsEl.value?.querySelector(`[data-uid="${it.uid}"]`)?.scrollIntoView({ behavior: 'smooth', block: 'center' })
  return true
}

// ---- JSON mode ----
/** bump to make the JSON editor re-read the list (undo / saved list changed) */
const jsonKey = ref(0)
const nodeIds = computed(() => new Set(nodesStore.nodes.map(n => n.id)))
function onJsonChange(rules: Rule[] | null, problems: string[]) {
  jsonProblems.value = problems
  if (rules) {
    // JSON has no ids: give unchanged rules theirs back (exclusions refer to them)
    const pool = [...items.value.map(i => i.rule), ...props.rules]
    items.value = keepRuleIds(rules, pool).map(rule => ({ uid: ++uidSeq, rule }))
  }
}
function setMode(m: 'form' | 'json') {
  if (m === 'json' && !jsonAllowed.value)
    return
  if (m === 'form' && jsonProblems.value.length) {
    feedback.message.error('JSON 里还有错误：改好，或点「撤销」放弃修改后再切回表单')
    return
  }
  if (m === 'json')
    jsonKey.value++
  mode.value = m
}
const modeOptions = [
  { label: '表单', value: 'form' },
  { label: 'JSON', value: 'json' },
]
watch(jsonAllowed, (ok) => {
  if (!ok && mode.value === 'json' && !jsonProblems.value.length)
    mode.value = 'form'
})

const smartRef = useTemplateRef<{ focus: () => void }>('smart')
/** focus the 「输入网址或关键词」 box (page 「添加规则」 buttons) */
function focusInput() {
  if (mode.value === 'json')
    setMode('form')
  smartRef.value?.focus()
}
defineExpose({ save, undo, dirty, count, setMode, mode, focusInput, jsonAllowed, collect, insert, flashRule })

/** highlight only applies to the saved order */
function markOf(i: number): 'matched' | 'uncertain' | null {
  if (!props.highlight || dirty.value)
    return null
  if (props.highlight.matched === i)
    return 'matched'
  return props.highlight.uncertain.includes(i) ? 'uncertain' : null
}
const fallbackMatched = computed(() => !!props.highlight && !dirty.value && props.highlight.matched === -1)
const thisNode = computed(() => props.defaultOutbound ? nodesStore.label(props.defaultOutbound) : '')
const canDrag = computed(() => items.value.length >= 2)
</script>

<template>
  <div class="sy-re">
    <SectionCard :variant="bare ? 'plain' : 'default'" :title="bare ? undefined : (title ?? labels.title)" :description="bare ? undefined : (subtitle ?? labels.subtitle)">
      <template v-if="modeToggle && jsonAllowed" #extra>
        <a-segmented size="small" :value="mode" :options="modeOptions" aria-label="编辑方式" @change="(v: unknown) => setMode(v as 'form' | 'json')" />
      </template>

      <RuleJsonEditor
        v-if="mode === 'json'"
        :key="jsonKey"
        :rules="items.map(i => i.rule)"
        :node-ids="nodeIds"
        @change="onJsonChange"
      />

      <div v-else class="sy-stack">
        <SmartRuleInput ref="smart" :default-outbound="defaultOutbound" :context="context" @add="onSmartAdd" @advanced="openAdvanced" />
        <div class="sy-re-packs">
          <QuickPacks :rules="items.map(i => i.rule)" :default-outbound="defaultOutbound" :context="context" @add="onPackAdd" />
        </div>

        <div>
          <div v-if="canDrag" class="text-caption sy-re-hint">
            越靠上越优先，拖动左侧把手调整顺序
          </div>
          <div ref="rows">
            <VueDraggable v-model="items" handle=".sy-grip" :animation="150" :disabled="!canDrag" class="grid gap-2">
              <RuleRow
                v-for="(it, i) in items"
                :key="it.uid"
                :rule="it.rule"
                :index="i"
                :mark="markOf(i)"
                :draggable="canDrag"
                :move-label="moveLabel"
                :data-uid="it.uid"
                :class="{ 'sy-re-flash': flashUid === it.uid }"
                @edit="openEdit(it.uid)"
                @remove="removeAt(i)"
                @toggle="v => toggleAt(i, v)"
                @move="moveAt(i)"
              />
            </VueDraggable>
          </div>
          <div v-if="!items.length" class="sy-re-empty text-body-sm">
            <template v-if="context === 'device' && inheritedCount > 0">
              这台设备还没有自己的例外，网站会先按 {{ inheritedCount }} 条全局规则走，其余按默认方式走。
            </template>
            <template v-else-if="context === 'device'">
              还没有例外，所有网站都按默认方式走。
            </template>
            <template v-else>
              {{ emptyText ?? '还没有规则。' }}
            </template>
            在上面输入网址，或点「常用」里的一项就能添加。
          </div>
        </div>
      </div>

      <template v-if="!simple">
        <div v-if="context === 'device' && defaultOutbound" class="sy-fallback" :class="{ 'is-matched': fallbackMatched }">
          <span class="text-caption color-ant-text-tertiary">兜底</span>
          <span class="text-body-sm color-ant-text-secondary">以上都没命中时（默认出口）</span>
          <ArrowRightOutlined class="text-caption color-ant-text-tertiary" />
          <OutboundTag :value="defaultOutbound" />
        </div>
        <div v-else-if="context === 'node'" class="sy-fallback sy-fallback-text">
          <span class="text-caption color-ant-text-tertiary">之后</span>
          <span class="text-body-sm color-ant-text-secondary">都没命中时，继续检查后置全局规则，最后走设备的默认出口（也就是「{{ thisNode }}」）</span>
        </div>
        <div v-else-if="context === 'global'" class="sy-fallback sy-fallback-text">
          <span class="text-caption color-ant-text-tertiary">之后</span>
          <span class="text-body-sm color-ant-text-secondary">{{ afterText ?? '都没命中时，每台设备走自己的默认出口' }}</span>
        </div>
      </template>
    </SectionCard>

    <UnsavedBar v-if="!hideSaveBar" :count="count" :saving="saving" @undo="undo" @save="save" />

    <RuleEditModal
      v-model:open="editOpen"
      :rule="editingRule"
      :default-outbound="context === 'node' ? defaultOutbound : undefined"
      :context="context"
      :gateway="gateway"
      :proxy="proxy"
      :initial-match="startMatch"
      :initial-outbound="startOutbound"
      @save="onSaveRule"
    />
  </div>
</template>

<style scoped>
.sy-re {
  min-width: 0;
}
.sy-re-packs {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.sy-re-hint {
  margin-bottom: 8px;
  color: var(--sy-faint);
}
.sy-re-empty {
  padding: 24px 16px;
  text-align: center;
  color: var(--sy-faint);
  border: 1px dashed var(--sy-line-strong);
  border-radius: var(--sy-radius-lg);
}
.sy-fallback {
  display: grid;
  grid-template-columns: auto 1fr auto auto;
  align-items: center;
  gap: 10px;
  margin-top: 8px;
  padding: 8px 12px;
  border: 1px dashed var(--sy-line);
  border-radius: var(--sy-radius-md);
}
.sy-fallback-text { grid-template-columns: auto 1fr; }
.sy-re-flash.sy-re-flash {
  border-color: var(--sy-warn);
  box-shadow: 0 0 0 2px var(--sy-warn-soft);
}
.sy-fallback.is-matched {
  border-style: solid;
  border-color: var(--sy-accent);
  background: var(--sy-accent-soft);
}
</style>
