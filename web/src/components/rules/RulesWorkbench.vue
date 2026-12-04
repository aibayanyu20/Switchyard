<script lang="ts">
export type { RulesView } from '@/composables/useRuleEditorPrefs'
export type { CodeLang, RuleScope } from '@/utils/ruleDocs'
</script>

<script setup lang="ts">
import type { RowAction } from './RuleListRow.vue'
import type { OutboundRef, Rule, RuleMatch } from '@/api/types'
import type { RulesView } from '@/composables/useRuleEditorPrefs'
import type { RulePack } from '@/utils/presets'
import type { DocParse, DocProblem, SerializeOptions } from '@/utils/ruleDoc'
import type { CodeLang, RuleScope } from '@/utils/ruleDocs'
import type { RuleItem, Stage, StageLists } from '@/utils/ruleItems'
import type { CondGroup } from '@/utils/ruleTree'
import type { AssistCtx } from '@/utils/yamlAssist'
import { ArrowRightOutlined } from '@antdv-next/icons'
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, useSlots, useTemplateRef, watch } from 'vue'
import FailoverTags from '@/components/common/FailoverTags.vue'
import OutboundTag from '@/components/common/OutboundTag.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import UnsavedBar from '@/components/ui/UnsavedBar.vue'
import { useRuleEditorPrefs } from '@/composables/useRuleEditorPrefs'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { closeProblemsNotice, feedback } from '@/utils/feedback'
import { buildRulesSchema } from '@/utils/jsonSchemas'
import { addPack } from '@/utils/presets'
import { exampleById, exampleRules } from '@/utils/ruleExamples'
import { usesLegacySets } from '@/utils/ruleLibrary'
import {
  collectLists,
  countRuleChanges,
  duplicateRule,
  firstInvalid,
  globalSaveBody,
  mapServerProblem,
  moveItem,
  newItem,
  newRuleOutbound,
  rebuildLists,
  ruleSig,
  savedOrder,
  serverProblemRuleIndex,
  syncStages,
  toLists,
  withKeptIds,
} from '@/utils/ruleItems'
import { matchToTree, newGroup, newRow } from '@/utils/ruleTree'
import LibrarySwitch from './LibrarySwitch.vue'
import RuleListVisual from './RuleListVisual.vue'
import RuleQuickAdd from './RuleQuickAdd.vue'

/**
 * v0.16 the page rules editor shared by device, node and global rules (replaces the old
 * RuleEditor + 编辑规则 dialog). 可视化: the list with inline editing right under each row.
 * 代码: the same list as a YAML / JSON document (RuleCodePane, lazy) with completion, hover,
 * examples and a field reference. Switching converts losslessly; invalid code blocks it.
 */
const props = withDefaults(defineProps<{
  scope: RuleScope
  /** saved list from the server. global: the full list with `stage` (any order) */
  rules: Rule[]
  saving: boolean
  /** device: its default outbound; node: `node:<id>` of this node; global: undefined */
  defaultOutbound?: OutboundRef
  /** device: device.backupOutbounds (兜底 row) */
  defaultBackups?: OutboundRef[]
  /** explain highlight: matched = index in the saved list (-1 = default), uncertain indices */
  highlight?: { matched: number | null, uncertain: number[] } | null
  /** device: reached through 旁路由 / has a proxy account */
  gateway?: boolean
  proxy?: boolean
  /** device: enabled global rules that also apply (empty-state wording) */
  inheritedCount?: number
  /** name in the YAML header comment (device / node name) */
  label?: string
  title?: string
  subtitle?: string
  /** global: 前置 / 后置 sections (always on for global) */
  stages?: boolean
  /** problems of the last failed save (ApiError.problems) */
  serverProblems?: string[]
  /** the parent renders its own UnsavedBar (exposed save / undo / count) */
  hideSaveBar?: boolean
  /** without the SectionCard chrome */
  bare?: boolean
}>(), {
  defaultOutbound: undefined,
  defaultBackups: undefined,
  highlight: null,
  gateway: undefined,
  proxy: undefined,
  inheritedCount: 0,
  label: undefined,
  title: undefined,
  subtitle: undefined,
  stages: false,
  serverProblems: () => [],
  hideSaveBar: false,
  bare: false,
})
/** optional: bind to keep the view in the URL; unbound = the stored preference */
const viewModel = defineModel<RulesView>('view')
const langModel = defineModel<CodeLang>('lang')
const emit = defineEmits<{
  /**
   * list to PUT (global: 前置 first with stage 'pre', ids kept) and the saved list it was made from:
   * the parent asks before it replaces a list that changed in between, and calls adopt() once saved
   */
  save: [rules: Rule[], base: readonly Rule[]]
  dirtyChange: [dirty: boolean]
  /** device: the 兜底 row's 「去上网方式改」 */
  editDefault: []
}>()
const slots = useSlots()

const RuleCodePane = defineAsyncComponent(() => import('./RuleCodePane.vue'))

const nodesStore = useNodesStore()
const relaysStore = useRelaysStore()
const ruleSetsStore = useRuleSetsStore()
onMounted(() => {
  void nodesStore.ensure()
  void relaysStore.ensure()
  void ruleSetsStore.ensure()
})
const prefs = useRuleEditorPrefs()

const staged = computed(() => props.scope === 'global')

const LABELS: Record<RuleScope, { title: string, subtitle: string }> = {
  device: { title: '分流规则', subtitle: '哪些网站不按默认方式走。从上往下检查，命中第一条就停' },
  node: { title: '节点规则', subtitle: '默认出口是这个节点的设备都会用到。从上往下检查，命中第一条就停' },
  global: { title: '全局规则', subtitle: '对所有设备生效。前置规则比设备自己的规则先检查，后置规则最后检查' },
}

// ---------------------------------------------------------------------------
// Items (visual mode state; code mode keeps them in sync with the last valid text)
// ---------------------------------------------------------------------------

const lists = ref<StageLists>(toLists(props.rules, props.scope))
/** the saved list the edits started from; props.rules may be newer while there are unsaved edits */
const base = shallowRef<readonly Rule[]>(props.rules)
const expandedUid = ref<number | null>(null)
const submitted = ref(false)
const flashUid = ref<number | null>(null)
/** global: where 新建 / 快速添加 put new rules */
const addStage = ref<Stage>('pre')
const rootEl = useTemplateRef<HTMLElement>('root')

const allItems = computed(() => [...lists.value.pre, ...lists.value.post])
const current = computed(() => collectLists(lists.value, props.scope))
const saved = computed(() => savedOrder(base.value, props.scope))
const invalidItems = computed(() => allItems.value.filter(i => i.problems.length > 0).length)
/** errors of the code text (code mode) */
const codeErrors = ref(0)
const changes = computed(() => countRuleChanges(current.value, saved.value))
const dirty = computed(() => invalidItems.value > 0 || codeErrors.value > 0 || changes.value > 0)
/** changed rules for the UnsavedBar; invalid drafts / code errors count as at least one */
const count = computed(() => (dirty.value ? Math.max(1, changes.value) : 0))
watch(dirty, d => emit('dirtyChange', d))
// another device / node on the same page: its editor is a new one, without these edits
onBeforeUnmount(() => emit('dirtyChange', false))

// follow the saved list only when it really changed (stage and ids count: after a save, new rules
// come back with server ids that later saves must send back), and never over unsaved edits
const listKey = (rules: readonly Rule[]) => `${rules.map(ruleSig).join('\n')}|${rules.map(r => r.id).join(',')}`
const outdated = computed(() => listKey(props.rules) !== listKey(base.value))
watch(() => outdated.value && !dirty.value, (v) => {
  if (v)
    resetFromProps()
})

/** the parent saved the edits: start again from the list the server answered */
async function adopt() {
  await nextTick()
  resetFromProps()
}

function resetFromProps() {
  base.value = props.rules
  lists.value = toLists(props.rules, props.scope)
  expandedUid.value = null
  submitted.value = false
  codeErrors.value = 0
  applyServerProblems()
  if (activeView.value === 'code')
    void regenerateText()
}

interface Found { item: RuleItem, stage: Stage, index: number, list: RuleItem[] }
function find(uid: number): Found | null {
  for (const stage of ['pre', ''] as const) {
    const list = stage === 'pre' ? lists.value.pre : lists.value.post
    const index = list.findIndex(i => i.uid === uid)
    if (index >= 0)
      return { item: list[index]!, stage, index, list }
  }
  return null
}
const targetListOf = (stage: Stage) => (stage === 'pre' ? lists.value.pre : lists.value.post)
const targetList = (stage: Stage = staged.value ? addStage.value : '') => (stage === 'pre' && staged.value ? lists.value.pre : lists.value.post)
/** "第 3 条" / "前置第 1 条" */
function where(f: Pick<Found, 'stage' | 'index'>): string {
  if (!staged.value)
    return `第 ${f.index + 1} 条`
  return `${f.stage === 'pre' ? '前置' : '后置'}第 ${f.index + 1} 条`
}

function treeEmpty(t: CondGroup | null): boolean {
  return !t || (!t.groups.length && t.rows.every(r => !r.values.some(v => String(v).trim())))
}

function onChange(uid: number, rule: Rule | null, tree: CondGroup, problems: string[]) {
  const f = find(uid)
  if (!f)
    return
  f.item.tree = tree
  f.item.problems = problems
  if (!rule)
    return
  const next: Rule = { ...rule }
  if (f.stage === 'pre' && staged.value)
    next.stage = 'pre'
  else delete next.stage
  if (ruleSig(next) !== ruleSig(f.item.rule) || next.note !== f.item.rule.note) {
    f.item.rule = next
    f.item.serverProblems = []
  }
  f.item.isNew = false
}

async function scrollTo(uid: number, block: ScrollLogicalPosition = 'nearest') {
  await nextTick()
  rootEl.value?.querySelector(`[data-uid="${uid}"]`)?.scrollIntoView({ behavior: 'smooth', block })
}

function collapse(uid: number) {
  if (expandedUid.value === uid)
    expandedUid.value = null
  const f = find(uid)
  if (!f)
    return
  if (f.item.isNew && f.item.problems.length && treeEmpty(f.item.tree)) {
    f.list.splice(f.index, 1)
    feedback.message.info('空规则已丢弃')
    return
  }
  if (!f.item.problems.length)
    f.item.tree = null
}

function expand(uid: number) {
  if (expandedUid.value !== null && expandedUid.value !== uid)
    collapse(expandedUid.value)
  if (!find(uid))
    return
  expandedUid.value = uid
  void scrollTo(uid)
}

function toggle(uid: number) {
  if (expandedUid.value === uid)
    collapse(uid)
  else expand(uid)
}

function onAction(uid: number, key: RowAction) {
  const f = find(uid)
  if (!f)
    return
  switch (key) {
    case 'edit':
      toggle(uid)
      return
    case 'duplicate': {
      const copy = newItem(duplicateRule(f.item.rule), f.stage)
      f.list.splice(f.index + 1, 0, copy)
      feedback.message.success(`已复制到${where({ stage: f.stage, index: f.index + 1 })}`)
      expand(copy.uid)
      return
    }
    case 'up':
    case 'down': {
      const to = key === 'up' ? f.index - 1 : f.index + 1
      const next = moveItem(f.list, f.index, to)
      if (f.stage === 'pre')
        lists.value.pre = next
      else lists.value.post = next
      return
    }
    case 'stage': {
      // 移到前置 goes to the end of 前置, 移到后置 to the top of 后置: its place among the global rules stays
      f.list.splice(f.index, 1)
      if (f.stage === 'pre')
        lists.value.post.unshift(f.item)
      else lists.value.pre.push(f.item)
      syncStages(lists.value)
      feedback.message.success(f.stage === 'pre' ? '已移到后置全局规则第 1 条' : '已移到前置全局规则最后一条')
      return
    }
    case 'toggle':
      f.item.rule = { ...f.item.rule, enabled: !f.item.rule.enabled }
      return
    case 'remove':
      if (expandedUid.value === uid)
        expandedUid.value = null
      f.list.splice(f.index, 1)
      feedback.message.info(`已删除${where(f)}，点「撤销修改」可以恢复`)
  }
}

// drag between 前置 / 后置 changes the stage
watch(() => [lists.value.pre.map(i => i.uid).join(), lists.value.post.map(i => i.uid).join()], () => {
  if (staged.value)
    syncStages(lists.value)
})

// ---- adding ----
const addedMsg = (stage: Stage) => (staged.value ? `已添加到${stage === 'pre' ? '前置' : '后置'}第 1 条` : '已添加到第 1 条')

function onSmartAdd(r: Rule) {
  const stage: Stage = staged.value ? addStage.value : ''
  targetList(stage).unshift(newItem(stage === 'pre' ? { ...r, stage } : r, stage))
  feedback.message.success(`${addedMsg(stage)}，点「保存并生效」后生效`)
}

function addNew(match: RuleMatch | null, outbound: OutboundRef) {
  const stage: Stage = staged.value ? addStage.value : ''
  const tree = match ? matchToTree(match) : newGroup([newRow('domainSuffix')])
  const rule: Rule = { id: 0, enabled: true, note: '', match: match ?? {}, outbound, ...(stage === 'pre' ? { stage } : {}) }
  const it = newItem(rule, stage, { isNew: true, tree, problems: ['至少填写一个匹配条件'] })
  targetList(stage).unshift(it)
  expand(it.uid)
}

function onCreate() {
  addNew(null, newRuleOutbound(props.scope, props.defaultOutbound))
}

/** v0.22 切换到新规则库: the stage whose rules still use the old built-in sets (前置 first) */
const legacyStage = computed<Stage>(() => (staged.value && usesLegacySets(lists.value.pre.map(i => i.rule)) ? 'pre' : ''))
const legacyRules = computed(() => targetListOf(legacyStage.value).map(i => i.rule))
function onLibrarySwitch(next: Rule[]) {
  const stage = legacyStage.value
  const byRule = new Map(targetListOf(stage).map(it => [it.rule, it]))
  const items = next.map(rule => byRule.get(rule) ?? newItem(rule, stage))
  expandedUid.value = null
  if (stage === 'pre')
    lists.value.pre = items
  else lists.value.post = items
  feedback.message.success('已换成新规则库，检查后点「保存并生效」')
}

/** 快捷添加: addPack decides placement; keep uids of untouched rules */
function onPack(pack: RulePack, outbound: OutboundRef) {
  const stage: Stage = staged.value ? addStage.value : ''
  const list = targetList(stage)
  const byRule = new Map(list.map(it => [it.rule, it]))
  const next = addPack(list.map(it => it.rule), pack, outbound)
  const items = next.map(rule => byRule.get(rule) ?? newItem(stage === 'pre' ? { ...rule, stage } : rule, stage))
  if (stage === 'pre')
    lists.value.pre = items
  else lists.value.post = items
  feedback.message.success(`已添加「${pack.label}」，点「保存并生效」后生效`)
}

const nodeIdList = computed(() => nodesStore.nodes.map(n => n.id))
const relayIdList = computed(() => relaysStore.relays.map(r => r.id))

/** insert an example's rules at the top (global: 前置 examples into 前置), the first one opened */
function addFromExample(id: string) {
  const ex = exampleById(id)
  if (!ex)
    return
  const rules = exampleRules(ex, { nodeIds: nodeIdList.value, relayIds: relayIdList.value, scope: props.scope })
  const added: RuleItem[] = []
  for (const r of [...rules].reverse()) {
    const stage: Stage = staged.value ? (r.stage === 'pre' ? 'pre' : rules.some(x => x.stage === 'pre') ? '' : addStage.value) : ''
    const it = newItem(stage === 'pre' ? { ...r, stage } : { ...r, stage: undefined }, stage)
    targetList(stage).unshift(it)
    added.unshift(it)
  }
  if (activeView.value === 'code') {
    void regenerateText()
  }
  else if (added[0]) {
    expand(added[0].uid)
  }
  feedback.message.success(`已添加例子「${ex.title}」，按需修改后保存`)
}

// ---- highlight / flash ----
/** highlight applies to the saved order of device rules only */
function markOf(i: number): 'matched' | 'uncertain' | null {
  if (!props.highlight || dirty.value || staged.value)
    return null
  if (props.highlight.matched === i)
    return 'matched'
  return props.highlight.uncertain.includes(i) ? 'uncertain' : null
}
const fallbackMatched = computed(() => !!props.highlight && !dirty.value && props.highlight.matched === -1)
const thisNode = computed(() => props.defaultOutbound ? nodesStore.label(props.defaultOutbound) : '')

let flashTimer: ReturnType<typeof setTimeout> | undefined
onBeforeUnmount(() => {
  clearTimeout(flashTimer)
  clearTimeout(parseTimer)
})
/** scroll to and briefly highlight a rule (by id, else by saved index within its stage); false when it is not here */
async function flashRule(id: number | null, index: number, stage?: Stage): Promise<boolean> {
  if (activeView.value === 'code' && !(await setView('visual')))
    return true
  let it: RuleItem | undefined = id && id > 0 ? allItems.value.find(x => x.rule.id === id) : undefined
  if (!it && !dirty.value)
    it = (stage === 'pre' && staged.value ? lists.value.pre : lists.value.post)[index]
  if (!it)
    return false
  flashUid.value = it.uid
  clearTimeout(flashTimer)
  flashTimer = setTimeout(() => (flashUid.value = null), 2400)
  await scrollTo(it.uid, 'center')
  return true
}

// ---- server problems (last failed save) ----
/**
 * 撤销修改 dismisses the problems of the failed save it undoes: they were about the edited
 * list, and must not be re-attached (by index) to the saved rules. A later failed save
 * passes a new array, which shows again.
 */
const dismissedServerProblems = shallowRef<readonly string[] | null>(null)
const activeServerProblems = computed<readonly string[]>(() =>
  props.serverProblems && props.serverProblems !== dismissedServerProblems.value ? props.serverProblems : [])
const serverNotes = ref<string[]>([])
function applyServerProblems() {
  for (const it of allItems.value)
    it.serverProblems = []
  const notes: string[] = []
  for (const msg of activeServerProblems.value) {
    const m = mapServerProblem(msg, props.scope)
    const list = m ? (m.stage === 'pre' ? lists.value.pre : lists.value.post) : null
    const it = m && list ? list[m.index] : undefined
    if (it)
      it.serverProblems.push(m!.rest)
    else notes.push(msg)
  }
  serverNotes.value = notes
}
watch(activeServerProblems, applyServerProblems, { immediate: true, deep: true })

// ---------------------------------------------------------------------------
// View: 可视化 / 代码
// ---------------------------------------------------------------------------

const activeView = ref<RulesView>(viewModel.value ?? prefs.view.value)
const activeLang = ref<CodeLang>(langModel.value ?? prefs.lang.value)
const codeText = ref('')
const codeReady = ref(false)
const codeParse = shallowRef<DocParse | null>(null)
let docMod: typeof import('@/utils/ruleDoc') | null = null
async function loadDoc() {
  docMod ??= await import('@/utils/ruleDoc')
  return docMod
}
const pane = useTemplateRef<{ revealLine: (line: number, col?: number) => void, focus: () => void }>('pane')

const loadedRefs = computed(() => nodesStore.loaded && relaysStore.loaded)
const refName = computed<SerializeOptions['refName']>(() => {
  if (!loadedRefs.value)
    return undefined
  return (ref: string) => {
    const m = /^(node|relay):(\d+)$/.exec(ref)
    if (!m)
      return undefined
    const id = Number(m[2])
    return m[1] === 'node' ? nodesStore.nodes.find(n => n.id === id)?.name : relaysStore.relays.find(r => r.id === id)?.name
  }
})
const defaultLine = computed(() => {
  if (props.scope !== 'device' || !props.defaultOutbound)
    return ''
  const b = props.defaultBackups ?? []
  return `${nodesStore.label(props.defaultOutbound)}${b.length ? `（备用：${b.map(x => nodesStore.label(x)).join('、')}）` : ''}`
})
const serializeOpts = computed<SerializeOptions>(() => ({
  scope: props.scope,
  label: props.label,
  defaultLine: defaultLine.value,
  refName: refName.value,
  setLabel: ruleSetsStore.label,
}))
const parseCtx = computed(() => ({
  scope: props.scope,
  nodeIds: nodesStore.loaded ? new Set(nodeIdList.value) : undefined,
  relayIds: relaysStore.loaded ? new Set(relayIdList.value) : undefined,
  ruleSetNames: ruleSetsStore.loaded ? ruleSetsStore.names : undefined,
  gateway: props.gateway,
  proxy: props.proxy,
}))
const assist = computed<AssistCtx>(() => ({
  scope: props.scope,
  nodes: nodesStore.nodes.map(n => ({ id: n.id, name: n.name })),
  relays: relaysStore.relays.map(r => ({ id: r.id, name: r.name })),
  ruleSets: ruleSetsStore.names,
}))
const schema = computed(() => buildRulesSchema(nodesStore.nodes, relaysStore.relays, { scope: props.scope }))

/** code mode: server problems as markers on their rule's first line; the rest as notes */
const serverInCode = computed(() => {
  const markers: DocProblem[] = []
  const notes: string[] = []
  const p = codeParse.value
  for (const msg of activeServerProblems.value) {
    const m = mapServerProblem(msg, props.scope)
    const idx = m && p?.rules ? serverProblemRuleIndex(p.rules, m) : null
    const line = docMod && idx !== null ? docMod.ruleLine(codeText.value, activeLang.value, idx) : null
    if (m && idx !== null && line)
      markers.push({ severity: 'error', message: `服务器：${m.rest}`, path: [], ruleIndex: idx, line, col: 1, endLine: line, endCol: 1000 })
    else notes.push(msg)
  }
  return { markers, notes }
})
const paneProblems = computed(() => [...(codeParse.value?.problems ?? []), ...serverInCode.value.markers])

/** parse the code now (code utils must be loaded); valid text replaces the items */
function runParse(): DocParse {
  const p = docMod!.parseRulesDoc(codeText.value, activeLang.value, parseCtx.value)
  codeParse.value = p
  codeErrors.value = p.problems.filter(x => x.severity === 'error').length
  if (p.rules) {
    const pool = [...allItems.value.map(i => i.rule), ...props.rules]
    const next = withKeptIds(p.rules, pool, props.scope)
    const sigs = (rs: readonly Rule[]) => rs.map(r => `${ruleSig(r)}#${r.id}`).join('\n')
    if (sigs(next) !== sigs(current.value)) {
      lists.value = rebuildLists(next, lists.value, props.scope)
      applyServerProblems()
    }
  }
  return p
}

let parseTimer: ReturnType<typeof setTimeout> | undefined
watch(codeText, () => {
  if (activeView.value !== 'code' || !codeReady.value || !docMod)
    return
  clearTimeout(parseTimer)
  parseTimer = setTimeout(runParse, 200)
})
// node / relay / rule-set lists arriving later make the existence checks possible
watch(parseCtx, () => {
  if (activeView.value === 'code' && codeReady.value && docMod)
    runParse()
})

async function regenerateText() {
  const d = await loadDoc()
  codeText.value = d.serializeRules(current.value, activeLang.value, serializeOpts.value)
  clearTimeout(parseTimer)
  runParse()
}

function blockedByCode(p: DocParse, what: string): void {
  const errs = p.problems.filter(x => x.severity === 'error')
  const first = errs[0]
  feedback.message.error(`代码里还有 ${errs.length} 个错误，先改好再${what}${first ? `：${docMod!.formatProblem(first)}` : ''}`)
  if (first)
    pane.value?.revealLine(first.line, first.col)
}

function blockedByItem(what: string): boolean {
  const inv = firstInvalid(lists.value)
  if (!inv)
    return false
  feedback.message.error(`${where(inv)}还没填完，先改好再${what}：${inv.item.problems[0] ?? ''}`)
  expand(inv.item.uid)
  return true
}

let switching = false
/** switch view; false = blocked (a message explains why) */
async function setView(v: RulesView): Promise<boolean> {
  if (v === activeView.value && (v === 'visual' || codeReady.value))
    return true
  if (switching)
    return false
  switching = true
  try {
    if (v === 'code') {
      // collapse first: it discards a fresh, still empty 新建规则 (「空规则已丢弃」), which
      // must not block the switch
      if (expandedUid.value !== null)
        collapse(expandedUid.value)
      if (blockedByItem('切换'))
        return revertView()
      await regenerateText()
      codeReady.value = true
    }
    else {
      await loadDoc()
      clearTimeout(parseTimer)
      const p = runParse()
      if (!p.rules) {
        blockedByCode(p, '切换')
        return revertView()
      }
      codeReady.value = false
    }
    activeView.value = v
    prefs.view.value = v
    if (viewModel.value !== v)
      viewModel.value = v
    return true
  }
  finally {
    switching = false
  }
}
function revertView(): false {
  if (viewModel.value !== undefined && viewModel.value !== activeView.value)
    viewModel.value = activeView.value
  return false
}
watch(() => viewModel.value, (v) => {
  if (v && v !== activeView.value)
    void setView(v)
})

/** YAML ↔ JSON (code mode converts the current text; blocked while it has errors) */
async function setLang(l: CodeLang): Promise<boolean> {
  if (l === activeLang.value)
    return true
  if (activeView.value === 'code' && codeReady.value) {
    const d = await loadDoc()
    clearTimeout(parseTimer)
    const p = runParse()
    if (!p.rules) {
      blockedByCode(p, '切换格式')
      if (langModel.value !== undefined && langModel.value !== activeLang.value)
        langModel.value = activeLang.value
      return false
    }
    codeText.value = d.serializeRules(current.value, l, serializeOpts.value)
  }
  activeLang.value = l
  prefs.lang.value = l
  if (langModel.value !== l)
    langModel.value = l
  if (activeView.value === 'code' && docMod)
    runParse()
  return true
}
watch(() => langModel.value, (l) => {
  if (l && l !== activeLang.value)
    void setLang(l)
})

/** 格式化 (Ctrl/Cmd+S): re-serialize valid text; reveal the first error otherwise */
async function formatCode() {
  const d = await loadDoc()
  clearTimeout(parseTimer)
  const p = runParse()
  if (!p.rules) {
    blockedByCode(p, '格式化')
    return
  }
  codeText.value = d.serializeRules(current.value, activeLang.value, serializeOpts.value)
}

onMounted(() => {
  if (activeView.value === 'code') {
    void (async () => {
      await regenerateText()
      codeReady.value = true
    })()
  }
})

// ---------------------------------------------------------------------------
// Save / undo (UnsavedBar or the parent through the exposed API)
// ---------------------------------------------------------------------------

/** the list to save, or null (with a message) while something is invalid */
async function collect(): Promise<Rule[] | null> {
  if (activeView.value === 'code' && codeReady.value) {
    await loadDoc()
    clearTimeout(parseTimer)
    const p = runParse()
    if (!p.rules) {
      blockedByCode(p, '保存')
      return null
    }
  }
  else {
    submitted.value = true
    if (blockedByItem('保存'))
      return null
  }
  const rules = current.value
  return props.scope === 'global' ? globalSaveBody(rules, props.rules) : rules.map(r => ({ ...r }))
}

async function save() {
  const rules = await collect()
  if (rules)
    emit('save', rules, base.value)
}

function undo() {
  closeProblemsNotice()
  dismissedServerProblems.value = props.serverProblems?.length ? props.serverProblems : null
  resetFromProps()
}

const quick = useTemplateRef<{ focus: () => void }>('quick')
/** focus the quick-add input (visual) or the editor (code) */
function focusInput() {
  if (activeView.value === 'code')
    pane.value?.focus()
  else quick.value?.focus()
}

const view = computed(() => activeView.value)
defineExpose({ save, undo, adopt, dirty, count, view, setView, setLang, focusInput, flashRule, collect, addFromExample })

const segOptions = [
  { label: '可视化', value: 'visual' },
  { label: '代码', value: 'code' },
]
const hasSide = computed(() => !!slots.side)
const quickRules = computed(() => targetList().map(i => i.rule))
const emptyPre = '还没有前置规则，设备自己的规则会先检查。'
</script>

<template>
  <div ref="root" class="sy-rw" :class="{ 'has-side': hasSide, 'is-code': activeView === 'code' }">
    <div class="sy-rw-main">
      <SectionCard :variant="bare ? 'plain' : 'default'" :title="bare ? undefined : (title ?? LABELS[scope].title)" :description="bare ? undefined : (subtitle ?? LABELS[scope].subtitle)">
        <template #extra>
          <span class="sy-rw-extra">
            <slot name="header-extra" />
            <a-tooltip title="可视化：点一条规则直接在下面修改；代码：用 YAML / JSON 一次写很多条">
              <a-segmented size="small" :value="activeView" :options="segOptions" aria-label="编辑方式" @change="(v: unknown) => setView(v as RulesView)" />
            </a-tooltip>
          </span>
        </template>

        <a-alert v-if="serverNotes.length && activeView === 'visual'" type="error" show-icon title="保存没有成功" class="mb-3">
          <template #description>
            <ul class="m-0 pl-4">
              <li v-for="n in serverNotes" :key="n">
                {{ n }}
              </li>
            </ul>
          </template>
        </a-alert>

        <!-- 可视化 -->
        <div v-if="activeView === 'visual'" class="sy-stack">
          <LibrarySwitch
            :rules="legacyRules"
            :final="scope === 'device' ? defaultOutbound ?? '' : ''"
            :label="t => nodesStore.label(t as OutboundRef)"
            @apply="onLibrarySwitch"
          />
          <RuleQuickAdd
            ref="quick"
            v-model:target="addStage"
            :scope="scope"
            :rules="quickRules"
            :default-outbound="defaultOutbound"
            :stages="staged"
            @add="onSmartAdd"
            @advanced="addNew"
            @pack="onPack"
            @create="onCreate"
            @example="addFromExample"
          />

          <div v-if="current.length >= 2" class="text-caption sy-rw-hint">
            越靠上越优先。点一条规则直接在下面修改，拖动左侧把手调整顺序
          </div>

          <template v-if="staged">
            <section class="sy-rw-stage">
              <div class="sy-rw-stage-head">
                <span class="sy-rw-stage-title">前置全局规则</span>
                <span class="text-caption color-ant-text-tertiary">比每台设备自己的规则、订阅方案都先检查。放所有设备都必须遵守的，比如拦广告、局域网直连</span>
              </div>
              <RuleListVisual
                v-model:list="lists.pre"
                scope="global"
                stage="pre"
                group="sy-global-stage"
                stages
                :expanded-uid="expandedUid"
                :flash-uid="flashUid"
                :submitted="submitted"
                @toggle="toggle"
                @change="onChange"
                @action="onAction"
                @collapse="collapse"
              />
              <div v-if="!lists.pre.length" class="sy-rw-empty sy-rw-empty-sm text-body-sm">
                {{ emptyPre }}可以把后置规则拖到这里。
              </div>
              <div class="sy-fallback sy-fallback-text">
                <span class="text-caption color-ant-text-tertiary">之后</span>
                <span class="text-body-sm color-ant-text-secondary">都没命中时，接着看设备自己的规则、节点规则和后置全局规则</span>
              </div>
            </section>
            <section class="sy-rw-stage">
              <div class="sy-rw-stage-head">
                <span class="sy-rw-stage-title">后置全局规则</span>
                <span class="text-caption color-ant-text-tertiary">设备自己的规则和节点规则都没命中时才检查，设备可以用自己的规则覆盖它</span>
              </div>
              <RuleListVisual
                v-model:list="lists.post"
                scope="global"
                stage=""
                group="sy-global-stage"
                stages
                :expanded-uid="expandedUid"
                :flash-uid="flashUid"
                :submitted="submitted"
                @toggle="toggle"
                @change="onChange"
                @action="onAction"
                @collapse="collapse"
              />
              <div v-if="!lists.post.length" class="sy-rw-empty sy-rw-empty-sm text-body-sm">
                还没有后置规则。
              </div>
              <div class="sy-fallback sy-fallback-text">
                <span class="text-caption color-ant-text-tertiary">之后</span>
                <span class="text-body-sm color-ant-text-secondary">都没命中时，用外部订阅自带的规则（如有），最后走每台设备自己的默认出口</span>
              </div>
            </section>
          </template>

          <template v-else>
            <RuleListVisual
              v-model:list="lists.post"
              :scope="scope"
              stage=""
              :expanded-uid="expandedUid"
              :flash-uid="flashUid"
              :mark-of="markOf"
              :submitted="submitted"
              :gateway="gateway"
              :proxy="proxy"
              :default-outbound="defaultOutbound"
              @toggle="toggle"
              @change="onChange"
              @action="onAction"
              @collapse="collapse"
            />
            <div v-if="!lists.post.length" class="sy-rw-empty text-body-sm">
              <template v-if="scope === 'device' && inheritedCount > 0">
                这台设备还没有自己的分流规则，网站会先按 {{ inheritedCount }} 条全局规则走，其余按默认方式走。
              </template>
              <template v-else-if="scope === 'device'">
                还没有分流规则，所有网站都按默认方式走。
              </template>
              <template v-else>
                还没有规则。
              </template>
              在上面粘贴网址、点「常用」里的一项，或「新建规则」「从示例添加」。
            </div>

            <div v-if="scope === 'device' && defaultOutbound" class="sy-fallback" :class="{ 'is-matched': fallbackMatched }">
              <span class="text-caption color-ant-text-tertiary">兜底</span>
              <span class="text-body-sm color-ant-text-secondary">以上都没命中时（默认出口）</span>
              <ArrowRightOutlined class="text-caption color-ant-text-tertiary" />
              <OutboundTag :value="defaultOutbound" />
              <FailoverTags v-if="defaultBackups?.length" :primary="defaultOutbound" :backups="defaultBackups" class="sy-fallback-fo" />
              <a class="text-caption sy-fallback-link" @click.prevent="emit('editDefault')">去「上网方式」改</a>
            </div>
            <div v-else-if="scope === 'node'" class="sy-fallback sy-fallback-text">
              <span class="text-caption color-ant-text-tertiary">之后</span>
              <span class="text-body-sm color-ant-text-secondary">都没命中时，继续检查后置全局规则，最后走设备的默认出口（也就是「{{ thisNode }}」）</span>
            </div>
          </template>
        </div>

        <!-- 代码 -->
        <template v-else>
          <RuleCodePane
            v-if="codeReady"
            ref="pane"
            v-model="codeText"
            :lang="activeLang"
            :scope="scope"
            :problems="paneProblems"
            :rule-count="codeParse?.rules ? codeParse.rules.length : null"
            :server-notes="serverInCode.notes"
            :assist="assist"
            :schema="schema"
            :node-ids="nodeIdList"
            :relay-ids="relayIdList"
            :ref-name="refName"
            @switch-lang="setLang"
            @format="formatCode"
          />
          <a-skeleton v-else active :paragraph="{ rows: 8 }" />
        </template>

        <slot name="after" />
      </SectionCard>

      <UnsavedBar v-if="!hideSaveBar" :count="count" :saving="saving" @undo="undo" @save="save" />
    </div>

    <aside v-if="hasSide" class="sy-rw-side">
      <slot name="side" />
    </aside>
  </div>
</template>

<style scoped>
.sy-rw {
  display: grid;
  gap: 16px;
  min-width: 0;
}
@media (min-width: 1100px) {
  .sy-rw.has-side:not(.is-code) {
    grid-template-columns: minmax(0, 1fr) minmax(280px, 340px);
    align-items: start;
  }
  .sy-rw.has-side:not(.is-code) .sy-rw-side {
    position: sticky;
    top: 72px;
  }
}
.sy-rw-main { display: grid; gap: 16px; min-width: 0; align-content: start; }
.sy-rw-side { display: grid; gap: 16px; min-width: 0; align-content: start; }
.sy-rw-extra { display: inline-flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.sy-rw-hint { color: var(--sy-faint); }
.sy-rw-stage { display: grid; gap: 8px; }
.sy-rw-stage + .sy-rw-stage { margin-top: 8px; }
.sy-rw-stage-head { display: grid; gap: 2px; }
.sy-rw-stage-title { font-size: 14px; font-weight: 500; color: var(--sy-fg); }
.sy-rw-empty {
  padding: 24px 16px;
  text-align: center;
  color: var(--sy-faint);
  border: 1px dashed var(--sy-line-strong);
  border-radius: var(--sy-radius-lg);
}
.sy-rw-empty-sm { padding: 12px 16px; }
.sy-fallback {
  display: grid;
  grid-template-columns: auto 1fr auto auto auto auto;
  align-items: center;
  gap: 10px;
  padding: 8px 12px;
  border: 1px dashed var(--sy-line);
  border-radius: var(--sy-radius-md);
}
.sy-fallback-text { grid-template-columns: auto 1fr; }
.sy-fallback.is-matched {
  border-style: solid;
  border-color: var(--sy-accent);
  background: var(--sy-accent-soft);
}
.sy-fallback-link { white-space: nowrap; }
@media (max-width: 640px) {
  .sy-fallback { grid-template-columns: auto 1fr auto auto; }
  .sy-fallback-fo, .sy-fallback-link { grid-column: 1 / -1; }
}
</style>
