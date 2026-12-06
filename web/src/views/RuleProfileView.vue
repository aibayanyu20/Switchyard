<script setup lang="ts">
import type { OutboundRef, ProfileGroup, Rule, RuleCheckFinding, RuleCheckRef, RuleMatch, RuleProfile, SelectPick, SubTarget } from '@/api/types'
import type { BoardCardView, BoardRow } from '@/components/subscriptions/profile/ProfileExitBoard.vue'
import type { RowAction } from '@/components/rules/RuleListRow.vue'
import type { GroupRequester, PendingGroup, RuleWip } from '@/utils/ruleExit'
import type { RuleItem } from '@/utils/ruleItems'
import type { CondGroup } from '@/utils/ruleTree'
import { ArrowRightOutlined, PlusOutlined } from '@antdv-next/icons'
import { computed, defineComponent, h, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ApiError, ruleProfilesApi } from '@/api'
import LibrarySwitch from '@/components/rules/LibrarySwitch.vue'
import RuleCheckPanel from '@/components/rules/RuleCheckPanel.vue'
import RuleListVisual from '@/components/rules/RuleListVisual.vue'
import SmartRuleInput from '@/components/rules/SmartRuleInput.vue'
import GlobalRuleRow from '@/components/subscriptions/profile/GlobalRuleRow.vue'
import ProfileExitBoard from '@/components/subscriptions/profile/ProfileExitBoard.vue'
import ProfileGroupList from '@/components/subscriptions/profile/ProfileGroupList.vue'
import SubTargetSelect from '@/components/subscriptions/SubTargetSelect.vue'
import ListSkeleton from '@/components/ui/ListSkeleton.vue'
import LoadError from '@/components/ui/LoadError.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import UnsavedBar from '@/components/ui/UnsavedBar.vue'
import { useLeaveGuard } from '@/composables/useLeaveGuard'
import { useDevicesStore } from '@/stores/devices'
import { useGlobalRulesStore } from '@/stores/globalRules'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { privateBanner, privateCaption, sourceName } from '@/utils/deviceProfile'
import { confirm, confirmOverwrite, feedback } from '@/utils/feedback'
import { buildTemplate, groupUsers, hasCycle, kindInfo, MAX_GROUPS, memberSummary, nextGroupId, removeGroup, validateGroup } from '@/utils/profileGroups'
import {
  exitBoard,
  exitKey,
  mapProfileProblem,
  mergeRuleWip,
  orderRules,
  pageProblemText,
  profileBody,
  profileChanges,
  profileDraft,
  profileMoved,
  profileReplaced,
  profileRuleToRule,
  provideExitAdapter,
  relabelFindings,
  ruleQueryIndex,
  ruleToProfileRule,
  settlePendingGroup,
  subTargetTone,
} from '@/utils/ruleExit'
import { duplicateRule, moveItem, newItem } from '@/utils/ruleItems'
import { libraryRules } from '@/utils/ruleLibrary'
import { describeCondition } from '@/utils/rules'
import { matchToTree, newGroup, newRow } from '@/utils/ruleTree'
import { isExitServer } from '@/utils/servers'
import { globalRuleTarget, splitGlobalRules, subTargetLabel } from '@/utils/subscriptions'

/**
 * v0.18 新建 / 编辑规则方案 as a page (was a dialog with more dialogs on top):
 * 基本 → 分组 (inline group editor) → 规则 (按顺序 | 按分组) → one 保存 for everything.
 */
const props = defineProps<{ id?: number }>()

const route = useRoute()
const router = useRouter()
const subs = useSubscriptionsStore()
const relays = useRelaysStore()
const ruleSets = useRuleSetsStore()
const globalRules = useGlobalRulesStore()
const nodes = useNodesStore()
const devicesStore = useDevicesStore()

onMounted(() => {
  void subs.ensureExternals()
  if (!subs.loaded.subscribers)
    void subs.loadSubscribers().catch(() => {})
  void relays.ensure()
  void ruleSets.ensure()
  void nodes.ensure()
  void devicesStore.load()
})

const isNew = computed(() => props.id === undefined)
const profile = computed<RuleProfile | null>(() => (props.id === undefined ? null : subs.profiles.find(p => p.id === props.id) ?? null))

// ---------------------------------------------------------------------------
// draft
// ---------------------------------------------------------------------------

const name = ref('')
const inheritGlobal = ref(true)
/** v0.19 防 DNS 泄露 (GEOIP no-resolve); profileDraft(null) = on */
const geoipNoResolve = ref(true)
const finalTarget = ref('')
const excluded = ref<number[]>([])
const groups = ref<ProfileGroup[]>([])
const items = ref<RuleItem[]>([])
const saved = ref(profileDraft(null))
/** the saved profile the draft was built on (null = new); the store may hold a newer one */
const base = shallowRef<RuleProfile | null>(null)
/**
 * v0.32 a device's private copy (设备专用): only its device uses it, so the subscription-only
 * settings (兜底, 接上全局规则, 防 DNS 泄露) are hidden (sent back unchanged) and every 手动选择
 * group gets 「这台设备用哪个」.
 */
const priv = computed(() => base.value?.ownerDeviceId != null)
/** the 兜底 as this page shows it: a private copy's is hidden and never used (the server keeps it as stored) */
const visibleFinal = computed(() => (priv.value ? '' : finalTarget.value))
/** saved picks of the private copy by group id (undefined until loaded / for a shared profile) */
const picks = shallowRef<Record<number, SelectPick> | undefined>(undefined)
/** the picks request failed (the pickers say so and offer 重试) */
const picksFailed = ref(false)
let picksSeq = 0
async function loadPicks(id: number) {
  const my = ++picksSeq
  picksFailed.value = false
  try {
    const res = await ruleProfilesApi.picks(id)
    if (my === picksSeq && props.id === id)
      picks.value = Object.fromEntries((res.groups ?? []).map(g => [g.groupId, g]))
  }
  catch {
    if (my === picksSeq && props.id === id)
      picksFailed.value = true
  }
}
const ready = ref(false)
const notFound = ref(false)
const openError = ref<string | null>(null)
let loadedFor: number | 'new' | null = null
let openSeq = 0

const expandedUid = ref<number | null>(null)
const submitted = ref(false)
const flashUid = ref<number | null>(null)
const flashGlobal = ref('')
const expandedGroup = ref<number | null>(null)
const newGroupIds = ref<number[]>([])
const groupSubmitted = ref<number[]>([])
const flashGroup = ref<number | null>(null)
const groupServer = ref<Record<number, string[]>>({})
const serverNotes = ref<string[]>([])
const nameTouched = ref(false)
let pending: PendingGroup | null = null
// 规则体检 state (declared before the load watcher, which resets it)
const findings = ref<RuleCheckFinding[] | null>(null)
const checking = ref(false)
const checkError = ref('')
let quickUpdate: ((v: OutboundRef | undefined) => void) | null = null

function reset(p: RuleProfile | null) {
  const d = profileDraft(p)
  base.value = p
  saved.value = d
  const copy = profileDraft(p)
  name.value = copy.name
  inheritGlobal.value = copy.inheritGlobal
  geoipNoResolve.value = copy.geoipNoResolve
  finalTarget.value = copy.finalTarget
  excluded.value = copy.excludeGlobal
  groups.value = copy.groups
  items.value = copy.rules.map(r => newItem(profileRuleToRule(r)))
  expandedUid.value = null
  expandedGroup.value = null
  submitted.value = false
  newGroupIds.value = []
  groupSubmitted.value = []
  groupServer.value = {}
  serverNotes.value = []
  nameTouched.value = false
  pending = null
  ready.value = true
}

/**
 * A save replaces the whole profile, so the draft is never built on a cached copy: rules may have
 * been added to it since (待处理请求, another tab).
 */
async function open() {
  const id = props.id
  const my = ++openSeq
  findings.value = null
  picks.value = undefined
  notFound.value = false
  openError.value = null
  const globals = globalRules.load()
  if (id === undefined) {
    void subs.ensureProfiles()
    reset(null)
    return
  }
  ready.value = false
  try {
    const [list] = await Promise.all([subs.loadProfiles(), globals])
    if (my !== openSeq)
      return
    const p = list.find(x => x.id === id)
    if (!p) {
      notFound.value = true
      return
    }
    reset(p)
    void runCheck(id)
    if (p.ownerDeviceId != null)
      void loadPicks(id)
  }
  catch (e) {
    if (my === openSeq)
      openError.value = e instanceof Error ? e.message : String(e)
  }
}
watch(() => props.id, (id) => {
  if (loadedFor === (id ?? 'new'))
    return
  loadedFor = id ?? 'new'
  void open()
}, { immediate: true })

const current = computed(() => ({
  name: name.value,
  inheritGlobal: inheritGlobal.value,
  finalTarget: finalTarget.value,
  excludeGlobal: excluded.value,
  rules: items.value.map(i => ruleToProfileRule(i.rule)),
  groups: groups.value,
  geoipNoResolve: geoipNoResolve.value,
}))
const groupInvalid = computed<Record<number, boolean>>(() => Object.fromEntries(groups.value.map(g => [g.id, Object.keys(validateGroup(g, groups.value)).length > 0])))
const invalidCount = computed(() => items.value.filter(i => i.problems.length).length + Object.values(groupInvalid.value).filter(Boolean).length)
const changes = computed(() => (ready.value ? profileChanges(current.value, saved.value) : 0))
const dirty = computed(() => ready.value && (changes.value > 0 || invalidCount.value > 0))
/** a new profile always offers 保存 */
const barCount = computed(() => (dirty.value ? Math.max(1, changes.value) : isNew.value && ready.value ? 1 : 0))
// the router reuses this page when 新建 becomes /:id after the first save, so a component
// leave guard would stay on the 新建 route; guard every navigation away from this page instead
const { confirmDiscard } = useLeaveGuard(dirty, { route: false })
const PAGE_ROUTES = ['rule-profile', 'rule-profile-new']
const offGuard = router.beforeEach((to, from) => {
  if (!PAGE_ROUTES.includes(String(from.name)) || to.path === from.path)
    return true
  return confirmDiscard()
})
onBeforeUnmount(offGuard)

// ---------------------------------------------------------------------------
// names / labels
// ---------------------------------------------------------------------------

const names = {
  server: (id: number) => relays.byId(id)?.name,
  ext: subs.extName,
  group: (id: number) => groups.value.find(g => g.id === id)?.name,
}
const label = (t: string) => subTargetLabel(t, names)
const groupOptions = computed(() => groups.value.map(g => ({ id: g.id, name: g.name || '未命名分组' })))

const dupName = computed(() => !!name.value.trim() && subs.profiles.some(p => p.id !== props.id && p.name.trim() === name.value.trim()))
const nameError = computed(() => {
  if (!name.value.trim())
    return submitted.value || nameTouched.value ? '请填写方案名字' : undefined
  return dupName.value ? '已经有同名的规则方案' : undefined
})

// ---------------------------------------------------------------------------
// global rules (前置 before the profile's rules, 后置 after)
// ---------------------------------------------------------------------------

const globalSplit = computed(() => splitGlobalRules(globalRules.rules))
const nodeById = (id: number) => nodes.nodes.find(n => n.id === id)
const gTarget = (r: Rule) => globalRuleTarget(r.outbound, nodeById)
const useGlobal = (id: number) => !excluded.value.includes(id)
function setUseGlobal(id: number, on: boolean) {
  excluded.value = on ? excluded.value.filter(x => x !== id) : [...excluded.value, id].sort((a, b) => a - b)
}
const skippedCount = computed(() => globalRules.rules.filter(r => excluded.value.includes(r.id)).length)
// a private copy is checked through its device: no global layers around its rules on this page
const preCount = computed(() => (inheritGlobal.value && !priv.value ? globalSplit.value.pre.length : 0))

const ordered = computed(() => orderRules({
  pre: globalSplit.value.pre.map(g => ({ target: gTarget(g.rule), off: !g.rule.enabled || !useGlobal(g.rule.id) })),
  profile: items.value.map(i => ({ target: i.rule.outbound as string, off: !i.rule.enabled })),
  post: globalSplit.value.post.map(g => ({ target: gTarget(g.rule), off: !g.rule.enabled || !useGlobal(g.rule.id) })),
  inheritGlobal: inheritGlobal.value && !priv.value,
}))
const postStart = computed(() => preCount.value + items.value.length)

const extCount = computed(() => subs.externals.filter(e => e.enabled && e.importRules).length)
const extRuleCount = computed(() => subs.externals.filter(e => e.enabled && e.importRules).reduce((n, e) => n + e.ruleCount, 0))

// ---------------------------------------------------------------------------
// exit adapter (rules list / inline editor / quick add use subscription targets)
// ---------------------------------------------------------------------------

function requestGroup(forWho: GroupRequester) {
  const id = addGroup()
  if (id === null)
    return
  pending = { groupId: id, for: forWho }
  feedback.message.info('先把新分组填好，点「完成」后会自动选上它')
}

const ExitPicker = defineComponent({
  name: 'ProfileExitPicker',
  props: { value: { type: String, default: undefined } },
  emits: ['update:value'],
  setup(p, { emit }) {
    return () => h(SubTargetSelect, {
      'value': p.value ?? '',
      'onUpdate:value': (v: string) => emit('update:value', v),
      'groups': groupOptions.value,
      'allowNewGroup': true,
      'onCreateGroup': () => {
        if (expandedUid.value !== null)
          requestGroup({ kind: 'rule', uid: expandedUid.value })
      },
    })
  },
})

provideExitAdapter({
  label,
  tone: subTargetTone,
  describe: (m: RuleMatch, v: string) => `${describeCondition(m, ruleSets.label)} → ${label(v)}`,
  picker: ExitPicker,
  required: '请选择然后走哪里',
  backups: false,
  warnContext: 'global',
  initial: 'proxy',
  get offset() {
    return preCount.value
  },
})

// ---------------------------------------------------------------------------
// rules (same mechanics as the rules pages)
// ---------------------------------------------------------------------------

function find(uid: number) {
  const index = items.value.findIndex(i => i.uid === uid)
  return index >= 0 ? { item: items.value[index]!, index } : null
}
const where = (index: number) => `第 ${preCount.value + index + 1} 条`

function treeEmpty(t: CondGroup | null): boolean {
  return !t || (!t.groups.length && t.rows.every(r => !r.values.some(v => String(v).trim())))
}

function onChange(uid: number, rule: Rule | null, tree: CondGroup, problems: string[], wip?: RuleWip) {
  const f = find(uid)
  if (!f)
    return
  const before = f.item.rule.outbound as string
  f.item.tree = tree
  f.item.problems = problems
  if (!rule) {
    // keep the unfinished exit / note / enabled too, so a remounted editor starts from them
    if (wip) {
      const next = mergeRuleWip(f.item.rule, wip)
      if (JSON.stringify(next) !== JSON.stringify(f.item.rule))
        f.item.rule = next
    }
    followMoved(uid, before)
    return
  }
  const next: Rule = { ...rule }
  delete next.stage
  delete next.backups
  if (JSON.stringify(next) !== JSON.stringify(f.item.rule)) {
    f.item.rule = next
    f.item.serverProblems = []
  }
  f.item.isNew = false
  followMoved(uid, before)
}

/** 按分组: a new exit moves the open rule (and its editor) to another card: follow it there */
function followMoved(uid: number, before: string) {
  const f = find(uid)
  const after = f?.item.rule.outbound as string | undefined
  if (view.value !== 'groups' || expandedUid.value !== uid || !after || exitKey(after) === exitKey(before))
    return
  const card = boardCards.value.find(c => c.key === exitKey(after))
  if (card)
    feedback.message.info(`已移到「${card.title}」`)
  void nextTick(() => {
    const el = document.querySelector<HTMLElement>(`[data-uid="${uid}"]`)
    if (!el)
      return
    el.scrollIntoView({ behavior: 'smooth', block: 'center' })
    el.querySelector<HTMLElement>('.sy-rie-then input, .sy-rie-then [tabindex="0"]')?.focus({ preventScroll: true })
    flashUid.value = uid
    flashFor(() => (flashUid.value = null))
  })
}

async function scrollToSel(sel: string, block: ScrollLogicalPosition = 'nearest') {
  await nextTick()
  document.querySelector(sel)?.scrollIntoView({ behavior: 'smooth', block })
}

function collapse(uid: number) {
  if (expandedUid.value === uid)
    expandedUid.value = null
  const f = find(uid)
  if (!f)
    return
  if (f.item.isNew && f.item.problems.length && treeEmpty(f.item.tree)) {
    items.value.splice(f.index, 1)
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
  void scrollToSel(`[data-uid="${uid}"]`)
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
      const copy = newItem(duplicateRule(f.item.rule))
      items.value.splice(f.index + 1, 0, copy)
      feedback.message.success(`已复制到${where(f.index + 1)}`)
      expand(copy.uid)
      return
    }
    case 'up':
    case 'down':
      items.value = moveItem(items.value, f.index, key === 'up' ? f.index - 1 : f.index + 1)
      return
    case 'toggle':
      f.item.rule = { ...f.item.rule, enabled: !f.item.rule.enabled }
      return
    case 'remove':
      if (expandedUid.value === uid)
        expandedUid.value = null
      items.value.splice(f.index, 1)
      feedback.message.info(`已删除${where(f.index)}，点「撤销修改」可以恢复`)
  }
}

/** v0.22 切换到新规则库 (an unsaved change like any other) */
function onLibrarySwitch(next: Rule[]) {
  const byRule = new Map(items.value.map(it => [it.rule, it]))
  expandedUid.value = null
  items.value = next.map(rule => byRule.get(rule) ?? newItem(rule))
  feedback.message.success('已换成新规则库，检查后点「保存并生效」')
}
/** an empty profile: every built-in category with its usual exit (AI and Google: the profile's AI group, if it has one) */
function fillFromLibrary() {
  const g = groups.value.find(x => /\bAI\b/i.test(x.name))
  const ai = (g ? `group:${g.id}` : 'proxy') as OutboundRef
  items.value = libraryRules(ruleSets.library, s => s === 'direct' || s === 'block' ? s : s === 'ai' ? ai : 'proxy' as OutboundRef).map(r => newItem(r))
  feedback.message.success('已填入，每一类的出口都可以改。广告、苹果推送、BT 和测速默认停用，需要时再打开')
}

/** a new rule at the top of 本方案规则, opened */
function addNew(match: RuleMatch | null, target: string) {
  const tree = match ? matchToTree(match) : newGroup([newRow('domainSuffix')])
  const rule = profileRuleToRule({ enabled: true, match: match ?? {}, target: target as SubTarget, note: '' })
  const it = newItem(rule, '', { isNew: true, tree, problems: ['至少填写一个匹配条件'] })
  items.value.unshift(it)
  expand(it.uid)
}
function onSmartAdd(r: Rule) {
  items.value.unshift(newItem(r))
  feedback.message.success(`已添加到${where(0)}，点「保存并生效」后生效`)
}

// ---------------------------------------------------------------------------
// groups (inline editor)
// ---------------------------------------------------------------------------

function addGroup(template?: string): number | null {
  if (groups.value.length >= MAX_GROUPS) {
    feedback.message.warning(`一个方案最多 ${MAX_GROUPS} 个分组`)
    return null
  }
  const id = nextGroupId(groups.value, [...items.value.map(i => i.rule.outbound as string), finalTarget.value])
  const d = template
    ? buildTemplate(template, relays.relays.filter(isExitServer).map(r => r.id), groups.value.map(g => g.name))
    : null
  groups.value.push({ id, ...(d ?? { name: '', kind: 'select', members: [], include: [], exclude: [] }) })
  newGroupIds.value.push(id)
  openGroup(id)
  void scrollToSel(`#rpg-${id}`, 'start')
  return id
}

function openGroup(id: number | null) {
  if (id === null) {
    if (expandedGroup.value !== null)
      doneGroup(expandedGroup.value)
    return
  }
  if (expandedGroup.value !== null && expandedGroup.value !== id)
    doneGroup(expandedGroup.value)
  expandedGroup.value = id
}

function assign(who: GroupRequester, target: string) {
  if (who.kind === 'rule') {
    const f = find(who.uid)
    if (f)
      f.item.rule = { ...f.item.rule, outbound: target as OutboundRef }
  }
  else if (who.kind === 'final') {
    finalTarget.value = target
  }
  else {
    quickUpdate?.(target as OutboundRef)
  }
}

function settle(groupId: number, valid: boolean, removed = false) {
  const r = settlePendingGroup(pending, { groupId, valid, removed })
  pending = r.pending
  if (r.assign)
    assign(r.assign, r.target)
}

/** 完成 / 收起: collapse; an untouched new group is dropped; an invalid one stays marked */
function doneGroup(id: number) {
  if (expandedGroup.value === id)
    expandedGroup.value = null
  const i = groups.value.findIndex(g => g.id === id)
  const g = groups.value[i]
  if (!g)
    return
  if (newGroupIds.value.includes(id) && !g.name.trim() && !g.members.length && !g.include.length) {
    groups.value.splice(i, 1)
    newGroupIds.value = newGroupIds.value.filter(x => x !== id)
    settle(id, false, true)
    feedback.message.info('空分组已丢弃')
    return
  }
  const valid = !groupInvalid.value[id]
  if (!valid && !groupSubmitted.value.includes(id))
    groupSubmitted.value.push(id)
  settle(id, valid)
}

async function removeGroupAt(id: number) {
  const g = groups.value.find(x => x.id === id)
  if (!g)
    return
  const rules = items.value.map(i => ({ target: i.rule.outbound as string, note: i.rule.note }))
  const users = groupUsers(id, { rules, finalTarget: visibleFinal.value, groups: groups.value }).map(u => (u.kind === 'rule' ? { ...u, label: `规则 #${preCount.value + u.index + 1}${rules[u.index]?.note ? `「${rules[u.index]!.note}」` : ''}` } : u))
  const ok = await confirm({
    title: `删除分组「${g.name || '未命名分组'}」？`,
    content: users.length
      ? `${users.map(u => u.label).join('、')} 正在使用它。删除后这些地方会改为「节点选择」。`
      : '保存方案后生效。',
    okText: users.length ? '删除并改为节点选择' : '删除',
    danger: true,
  })
  if (!ok)
    return
  const next = removeGroup(id, { rules, finalTarget: visibleFinal.value, groups: groups.value })
  next.rules.forEach((r, i) => {
    const it = items.value[i]
    if (it && it.rule.outbound !== r.target)
      it.rule = { ...it.rule, outbound: r.target as OutboundRef }
  })
  if (!priv.value)
    finalTarget.value = next.finalTarget
  groups.value = next.groups
  if (expandedGroup.value === id)
    expandedGroup.value = null
  newGroupIds.value = newGroupIds.value.filter(x => x !== id)
  settle(id, false, true)
}

/** auto groups the clients also get: referenced servers, then external subscriptions */
const autoGroups = computed(() => {
  const refs = new Set<number>()
  const take = (t: string) => {
    const m = /^server:(\d+)$/.exec(t)
    if (m)
      refs.add(Number(m[1]))
  }
  items.value.forEach(i => take(i.rule.outbound as string))
  take(finalTarget.value)
  groups.value.forEach(g => g.members.forEach(take))
  if (inheritGlobal.value)
    globalRules.rules.filter(r => useGlobal(r.id)).forEach(r => take(gTarget(r)))
  const out: { key: string, name: string, hint: string }[] = []
  for (const r of relays.relays.filter(isExitServer)) {
    if (refs.has(r.id))
      out.push({ key: `server:${r.id}`, name: r.name, hint: '这台服务器的节点（有规则或分组用到它）' })
  }
  for (const e of subs.externals.filter(x => x.enabled))
    out.push({ key: `ext:${e.id}`, name: e.name, hint: '外部订阅的节点（开了「包含外部订阅」的用户才有）' })
  return out
})
const clientGroups = computed(() => ['节点选择', '自动选择', ...groups.value.map(g => g.name || '未命名分组'), ...autoGroups.value.map(a => a.name)])

// ---------------------------------------------------------------------------
// 按顺序 | 按分组
// ---------------------------------------------------------------------------

type View = 'order' | 'groups'
const view = computed<View>({
  get: () => (route.query.view === 'groups' ? 'groups' : 'order'),
  set: (v) => { void router.replace({ query: { ...route.query, view: v === 'groups' ? 'groups' : undefined } }) },
})
const viewOptions = [
  { label: '按顺序', value: 'order' },
  { label: '按分组', value: 'groups' },
]

const FIXED_CARD: Record<string, { title: string, tag: string, summary: string }> = {
  proxy: { title: '节点选择', tag: '内置', summary: '订阅用户在客户端里手动选节点' },
  auto: { title: '自动选择', tag: '内置', summary: '所有节点里自动用最快的' },
  direct: { title: '直连', tag: '不走代理', summary: '不经过代理，直接访问' },
  block: { title: '拦截', tag: '拒绝', summary: '直接断开（含静默丢弃）' },
}
/** v0.32 on a device 节点选择 / 自动选择 mean its default exit */
const fixedCard = (key: string) => {
  const c = FIXED_CARD[key]
  return c && priv.value && (key === 'proxy' || key === 'auto') ? { ...c, summary: '这台设备的默认出口' } : c
}
const groupLookup = computed(() => ({
  server: (id: number) => relays.byId(id)?.name,
  ext: subs.extName,
  node: (id: number) => nodes.nodes.find(n => n.id === id),
  group: (id: number) => groups.value.find(g => g.id === id)?.name,
}))
const boardCards = computed<BoardCardView[]>(() => exitBoard(ordered.value, { groups: groups.value, finalTarget: priv.value ? '' : finalTarget.value }).map((c) => {
  const rows: BoardRow[] = c.rules.map((r) => {
    if (r.layer === 'profile')
      return { n: r.n, layer: r.layer, item: items.value[r.index] }
    const g = (r.layer === 'pre' ? globalSplit.value.pre : globalSplit.value.post)[r.index]!
    return { n: r.n, layer: r.layer, rule: g.rule, used: useGlobal(g.rule.id) }
  })
  const base = { key: c.key, isFinal: c.isFinal, rows, tone: subTargetTone(c.key) }
  const fixed = fixedCard(c.key)
  if (fixed)
    return { ...base, ...fixed }
  const gm = /^group:(\d+)$/.exec(c.key)
  if (gm) {
    const g = groups.value.find(x => x.id === Number(gm[1]))
    if (g)
      return { ...base, title: g.name || '未命名分组', tag: `分组 · ${kindInfo(g.kind).short}`, summary: memberSummary(g, groupLookup.value), groupId: g.id }
    return { ...base, title: '已删除的分组', tag: '分组', summary: '保存前请改成别的出口' }
  }
  if (c.key.startsWith('server:'))
    return { ...base, title: relays.byId(Number(c.key.slice(7)))?.name ?? '已删除的服务器', tag: '服务器', summary: '这台服务器的所有节点' }
  if (c.key.startsWith('ext:'))
    return { ...base, title: subs.extName(Number(c.key.slice(4))) ?? '已删除的外部订阅', tag: '外部订阅', summary: '这个外部订阅的所有节点' }
  return { ...base, title: label(c.key), tag: '', summary: '' }
}))

/** 「＋ 新建分组…」 in the quick-add box */
function quickNewGroup(update: (v: OutboundRef | undefined) => void) {
  quickUpdate = update
  requestGroup({ kind: 'quick' })
}

function boardAdd(target: string) {
  addNew(null, target)
}
function boardEditGroup(id: number) {
  openGroup(id)
  flashGroup.value = id
  flashFor(() => (flashGroup.value = null))
  void scrollToSel(`#rpg-${id}`, 'start')
}

// ---------------------------------------------------------------------------
// 规则体检 (checks the saved version)
// ---------------------------------------------------------------------------

async function runCheck(id: number) {
  checking.value = true
  checkError.value = ''
  try {
    const res = await ruleProfilesApi.check(id)
    if (props.id === id)
      findings.value = res.findings ?? []
  }
  catch (e) {
    checkError.value = e instanceof Error && e.message ? `检查失败：${e.message}` : '检查失败，请稍后再试'
  }
  finally {
    checking.value = false
  }
}

let flashTimer: ReturnType<typeof setTimeout> | undefined
onBeforeUnmount(() => clearTimeout(flashTimer))
function flashFor(fn: () => void) {
  clearTimeout(flashTimer)
  flashTimer = setTimeout(fn, 2400)
}
/** 体检 labels in this page's numbering (the server counts each layer from 1) */
const pageFindings = computed(() => (findings.value ? relabelFindings(findings.value, { preCount: preCount.value, postStart: postStart.value, onlyProfile: priv.value }) : null))

async function jump(r: RuleCheckRef) {
  if (priv.value && r.layer !== 'profile') {
    // v0.32 a copy is checked through its device: the other rules are the device's, not on this page
    if (ownerId.value != null) {
      feedback.message.info(`「${r.label}」不在这个方案里，是设备「${ownerName.value}」的其它规则。在设备的「诊断」→「生效顺序」里能看到`)
      void router.push({ name: 'device', params: { id: ownerId.value }, query: { tab: 'diagnose' } })
    }
    return
  }
  if (view.value !== 'order') {
    await router.replace({ query: { ...route.query, view: undefined } })
    await nextTick()
  }
  if (r.layer === 'pre' || r.layer === 'global') {
    // leave the draft alone: 接上全局规则 is the user's (maybe unsaved) choice
    if (!inheritGlobal.value) {
      feedback.message.info('现在没接全局规则，打开「接上全局规则」后才能看到这条')
      return
    }
    const id = `rpe-${r.layer}-${r.index + 1}`
    await nextTick()
    const el = document.getElementById(id)
    if (!el) {
      feedback.message.info('找不到这条规则，可能已被修改')
      return
    }
    el.scrollIntoView({ block: 'center', behavior: 'smooth' })
    flashGlobal.value = id
    flashFor(() => (flashGlobal.value = ''))
    return
  }
  if (r.layer === 'external') {
    // v0.19: index is the position inside that external subscription's rules, not this profile's
    feedback.message.info('这条是外部订阅带来的规则，不在这个方案里，可在「订阅」→「外部订阅」查看')
    return
  }
  if (r.layer !== 'profile') {
    feedback.message.info('这条不是方案里的规则')
    return
  }
  if (dirty.value) {
    feedback.message.info('体检按已保存的内容检查，先保存再查看')
    return
  }
  const it = items.value[r.index]
  if (!it) {
    feedback.message.info('找不到这条规则，可能已被修改')
    return
  }
  flashUid.value = it.uid
  flashFor(() => (flashUid.value = null))
  void scrollToSel(`[data-uid="${it.uid}"]`, 'center')
}

/** ?rule=<id> (生效顺序 / 配置拓扑 「去编辑」): flash that saved rule once, then drop it from the URL */
watch(() => [route.query.rule, ready.value] as const, async ([q, ok]) => {
  // not while leaving for another page (or another profile) that takes ?rule= too
  if (!ok || !base.value || route.name !== 'rule-profile' || Number(route.params.id) !== base.value.id)
    return
  const index = ruleQueryIndex(base.value, q)
  if (index === null)
    return
  const { rule: _drop, ...rest } = route.query
  await router.replace({ query: rest })
  if (index < 0)
    feedback.message.info('找不到这条规则，可能已被修改')
  else await jump({ effective: 0, layer: 'profile', index, label: '', out: '' })
}, { immediate: true })

// ---------------------------------------------------------------------------
// save / undo
// ---------------------------------------------------------------------------

const saving = ref(false)

function applyServerProblems(msgs: readonly string[]) {
  for (const it of items.value)
    it.serverProblems = []
  const byGroup: Record<number, string[]> = {}
  const notes: string[] = []
  for (const msg of msgs) {
    const m = mapProfileProblem(msg)
    if (m.kind === 'rule' && items.value[m.index]) {
      items.value[m.index]!.serverProblems.push(m.rest)
      continue
    }
    const g = m.kind === 'group' ? groups.value[m.index] : undefined
    if (g) {
      (byGroup[g.id] ??= []).push(m.rest)
      continue
    }
    notes.push(m.kind === 'rule' ? pageProblemText(msg, preCount.value) : msg)
  }
  groupServer.value = byGroup
  serverNotes.value = notes
  const firstRule = items.value.find(i => i.serverProblems.length)
  const firstGroup = groups.value.find(g => byGroup[g.id])
  if (firstGroup) {
    openGroup(firstGroup.id)
    void scrollToSel(`#rpg-${firstGroup.id}`, 'center')
  }
  else if (firstRule) {
    expand(firstRule.uid)
  }
  else {
    void scrollToSel('#rp-top', 'start')
  }
}

/** false = don't save: deleted elsewhere, or changed there and the user wants to keep that */
async function mayOverwrite(): Promise<boolean> {
  const b = base.value
  if (!b)
    return true
  const now = (await subs.loadProfiles()).find(p => p.id === b.id)
  if (!now || profileReplaced(b, now)) {
    feedback.message.error('这个规则方案已经在别的地方删除了，不能保存')
    return false
  }
  return !profileMoved(b, now) || await confirmOverwrite('这个规则方案')
}

async function save() {
  // a 「＋ 新建分组…」 group still open: settle it now (as 完成 would), so its requester gets `group:<id>`;
  // an invalid one stays pending and the group check below stops the save
  if (pending) {
    const id = pending.groupId
    if (expandedGroup.value === id)
      doneGroup(id)
    else settle(id, !groupInvalid.value[id])
  }
  submitted.value = true
  const badRule = items.value.findIndex(i => i.problems.length)
  if (badRule >= 0) {
    expand(items.value[badRule]!.uid)
    feedback.message.warning(`${where(badRule)}规则还没填完，改好后再保存`)
    return
  }
  const badGroup = groups.value.find(g => groupInvalid.value[g.id])
  if (badGroup) {
    if (!groupSubmitted.value.includes(badGroup.id))
      groupSubmitted.value.push(badGroup.id)
    openGroup(badGroup.id)
    void scrollToSel(`#rpg-${badGroup.id}`, 'center')
    feedback.message.warning(`分组「${badGroup.name || '未命名分组'}」还没填完，改好后再保存`)
    return
  }
  if (nameError.value) {
    void scrollToSel('#rp-top', 'start')
    feedback.message.warning(nameError.value)
    return
  }
  if (hasCycle(groups.value)) {
    feedback.message.warning('分组之间不能互相包含')
    return
  }
  saving.value = true
  try {
    if (!await mayOverwrite())
      return
    // v0.32 a private copy names its device: the server refuses the save if the id now holds another profile
    const owner = base.value?.ownerDeviceId
    const body = owner != null ? { ...profileBody(current.value), ownerDeviceId: owner } : profileBody(current.value)
    const { apply, ...p } = props.id === undefined ? await ruleProfilesApi.create(body) : await ruleProfilesApi.update(props.id, body)
    const i = subs.profiles.findIndex(x => x.id === p.id)
    if (i >= 0)
      subs.profiles.splice(i, 1, p)
    else subs.profiles.push(p)
    feedback.message.success(props.id === undefined
      ? `已添加「${p.name}」`
      : p.ownerDeviceId != null
        ? (apply?.ok !== false ? `已保存，「${p.ownerDeviceName || '这台设备'}」立即生效` : '已保存')
        : devices.value.length && apply?.ok !== false ? `已保存，${devices.value.length} 台设备立即生效，订阅用户下次更新时生效` : '已保存，订阅用户下次更新时生效')
    const created = props.id === undefined
    loadedFor = p.id
    reset(p)
    void subs.loadSubscribers().catch(() => {})
    if (created)
      await router.replace({ name: 'rule-profile', params: { id: p.id }, query: route.query })
    void runCheck(p.id)
    if (p.ownerDeviceId != null)
      void loadPicks(p.id)
  }
  catch (e) {
    if (e instanceof ApiError && e.problems.length)
      applyServerProblems(e.problems)
  }
  finally {
    saving.value = false
  }
}

/** back to the saved profile, the newest one known (see mayOverwrite) */
function undo() {
  const p = profile.value ?? base.value
  const moved = !!p && p.updatedAt !== base.value?.updatedAt
  reset(p)
  if (moved) {
    void runCheck(p.id)
    if (p.ownerDeviceId != null)
      void loadPicks(p.id)
  }
}

// ---------------------------------------------------------------------------
// side / header
// ---------------------------------------------------------------------------

const users = computed(() => (props.id === undefined ? [] : subs.subscribers.filter(s => s.ruleProfileId === props.id)))
/** v0.20: devices using this profile */
const devices = computed(() => (props.id === undefined ? [] : devicesStore.devices.filter(d => d.ruleProfileId === props.id)))
const title = computed(() => (isNew.value ? '新建规则方案' : profile.value?.name ?? '规则方案'))
// v0.32: the owner device of a private copy, and copies made of a shared profile
const ownerId = computed(() => base.value?.ownerDeviceId ?? null)
const owner = computed(() => (ownerId.value == null ? undefined : devicesStore.devices.find(d => d.id === ownerId.value)))
const ownerName = computed(() => owner.value?.name ?? base.value?.ownerDeviceName ?? '这台设备')
const ownerRules = computed(() => (ownerId.value == null ? null : { name: 'device', params: { id: ownerId.value }, query: { tab: 'rules' } }))
const ownerRoute = computed(() => (ownerId.value == null ? null : { name: 'device', params: { id: ownerId.value }, query: { tab: 'route' } }))
const ownerDefault = computed(() => (owner.value ? nodes.label(owner.value.defaultOutbound) : ''))
const copies = computed(() => (props.id === undefined || priv.value ? [] : subs.profiles.filter(p => p.ownerDeviceId != null && p.copiedFromId === props.id)))
const back = computed(() => ownerRules.value ?? { name: 'rules', query: { tab: 'profiles' } })
const pageSub = computed(() => (priv.value
  ? `这台设备专用：哪些网站直连、走代理、走哪个分组。改完点底部「保存并生效」，只影响「${ownerName.value}」。`
  : '哪些网站直连、哪些走代理、走哪个分组。设备和订阅用户都可以选用这个方案，改完点底部「保存并生效」。'))
const finalLabel = computed(() => (finalTarget.value ? label(finalTarget.value) : '自动'))
</script>

<template>
  <div class="sy-rp">
    <PageHeader :title="title" :sub="pageSub" :back="back" />

    <a-result v-if="notFound" status="404" title="规则方案不存在" sub-title="它可能已被删除。">
      <template #extra>
        <RouterLink :to="back">
          <a-button type="primary">
            返回规则方案
          </a-button>
        </RouterLink>
      </template>
    </a-result>
    <LoadError v-else-if="openError !== null" title="规则方案加载失败" :message="openError" @retry="open" />
    <ListSkeleton v-else-if="!ready" :rows="4" />
    <template v-else>
      <!-- v0.32 设备专用 -->
      <a-alert v-if="priv && base" type="info" show-icon class="sy-rp-banner" :title="privateBanner({ ...base, ownerDeviceName: ownerName })">
        <template #description>
          <span>{{ privateCaption(base) }}。</span>
          <RouterLink v-if="ownerRules" :to="ownerRules">
            去设备「{{ ownerName }}」
          </RouterLink>
          <template v-if="base.copiedFromId != null">
            ·
            <RouterLink :to="{ name: 'rule-profile', params: { id: base.copiedFromId } }">
              查看「{{ sourceName(base) }}」
            </RouterLink>
          </template>
        </template>
      </a-alert>
      <div v-if="priv" id="rp-top" class="sy-rp-meta text-body-sm">
        <RouterLink v-if="ownerRules" :to="ownerRules" class="sy-chip sy-chip-accent">
          设备专用 · {{ ownerName }}
        </RouterLink>
      </div>
      <div v-else id="rp-top" class="sy-rp-meta text-body-sm">
        <a-tooltip v-if="!isNew" :title="devices.length ? devices.map(d => d.name).join('、') : '还没有设备选这个方案'">
          <span class="sy-chip" :class="devices.length ? 'sy-chip-accent' : 'sy-chip-plain'">{{ devices.length }} 台设备在用</span>
        </a-tooltip>
        <a-tooltip v-if="!isNew" :title="users.length ? users.map(u => u.name).join('、') : '还没有订阅用户选这个方案'">
          <span class="sy-chip" :class="users.length ? 'sy-chip-accent' : 'sy-chip-plain'">{{ users.length }} 个订阅用户在用</span>
        </a-tooltip>
        <span class="sy-chip" :class="inheritGlobal ? 'sy-chip-ok' : ''">{{ inheritGlobal ? (skippedCount ? `接上全局规则（跳过 ${skippedCount} 条）` : '接上全局规则') : '不接全局规则' }}</span>
        <span class="sy-chip">兜底：{{ finalLabel }}</span>
      </div>

      <div class="sy-rp-grid">
        <div class="sy-rp-main">
          <a-alert v-if="serverNotes.length" type="error" show-icon title="保存没有成功">
            <template #description>
              <ul class="m-0 pl-4">
                <li v-for="n in serverNotes" :key="n">
                  {{ n }}
                </li>
              </ul>
            </template>
          </a-alert>

          <!-- 1 基本 -->
          <SectionCard title="基本">
            <a-form layout="vertical" @submit.prevent>
              <a-form-item label="名字" required :validate-status="nameError ? 'error' : undefined" :help="nameError">
                <a-input v-model:value="name" :maxlength="64" placeholder="例如「国内直连，其余走代理」" class="max-w-[420px]" @blur="nameTouched = true" />
              </a-form-item>
              <div v-if="priv" class="text-caption text-sy-faint">
                兜底出口、接上全局规则、防 DNS 泄露只影响订阅，这份方案不给订阅用，所以不显示。没命中规则的网站走这台设备的默认出口（<RouterLink v-if="ownerRoute" :to="ownerRoute">去「上网方式」改</RouterLink><template v-else>在「上网方式」里改</template>）。用不用全局规则在设备的「高级」页改；没看到这一页的话，先到<RouterLink :to="{ name: 'system' }">系统设置</RouterLink>打开「显示高级功能」。
              </div>
              <a-form-item v-if="!priv" class="mb-0!">
                <label class="sy-row cursor-pointer">
                  <a-switch v-model:checked="inheritGlobal" size="small" />
                  <span class="text-body-sm">接上全局规则</span>
                </label>
                <div class="text-caption text-sy-faint mt-1">
                  只影响订阅：加上「分流规则」页里的全局规则，前置的排在本方案规则前面，其余排在后面，不想要的可以在下面单独跳过。设备用不用全局规则由设备自己决定
                </div>
              </a-form-item>
              <a-form-item v-if="!priv" class="mb-0! mt-3">
                <label class="sy-row cursor-pointer">
                  <a-switch v-model:checked="geoipNoResolve" size="small" />
                  <span class="text-body-sm">防 DNS 泄露（GEOIP 不在本地解析域名）</span>
                </label>
                <div class="text-caption text-sy-faint mt-1">
                  只影响订阅：客户端不再为了判断 GEOIP 先在本地查一遍域名，本地 DNS 看不到你访问了哪些网站。开启后，没被前面域名规则认出的国内网站可能走代理（不影响能不能用，只是可能绕远）
                </div>
              </a-form-item>
            </a-form>
          </SectionCard>

          <!-- 2 分组 -->
          <SectionCard title="分组" :description="priv ? '这台设备按分组类型自动选节点；「手动选择」分组在下面选这台设备用哪个。规则可以选「分组 · 名字」作为出口' : '订阅用户的客户端里能看到、能切换的分组，从上到下按这个顺序显示。规则可以选「分组 · 名字」作为出口'">
            <ProfileGroupList
              v-model:groups="groups"
              :expanded="expandedGroup"
              :rules="items.map(i => ({ target: i.rule.outbound as string, note: i.rule.note }))"
              :final-target="visibleFinal"
              :new-ids="newGroupIds"
              :invalid="groupInvalid"
              :server-problems="groupServer"
              :submitted="groupSubmitted"
              :auto-groups="priv ? [] : autoGroups"
              :flash-id="flashGroup"
              :picks="priv ? picks : undefined"
              :for-device="priv"
              :picks-failed="priv && picksFailed"
              @retry-picks="id !== undefined && loadPicks(id)"
              @update:expanded="openGroup"
              @add="t => addGroup(t)"
              @remove="removeGroupAt"
              @done="doneGroup"
            />
          </SectionCard>

          <!-- 3 规则 -->
          <SectionCard title="规则" description="从上到下检查，命中第一条就按它走">
            <template #extra>
              <a-segmented size="small" :value="view" :options="viewOptions" aria-label="规则的显示方式" @change="(v: unknown) => (view = v as View)" />
            </template>
            <div class="sy-stack">
              <LibrarySwitch :rules="items.map(i => i.rule)" :final="finalTarget" :label="label" @apply="onLibrarySwitch" />
              <SmartRuleInput @add="onSmartAdd" @advanced="(m, o) => addNew(m, o)">
                <template #action="{ value, update }">
                  <div class="sy-rp-quick-exit">
                    <span class="text-body-sm text-sy-muted">然后走</span>
                    <SubTargetSelect
                      :value="value ?? 'proxy'"
                      :groups="groupOptions"
                      allow-new-group
                      @update:value="v => update(v as OutboundRef)"
                      @create-group="quickNewGroup(update)"
                    />
                  </div>
                </template>
              </SmartRuleInput>
              <div class="flex flex-wrap items-center gap-2">
                <a-button @click="addNew(null, 'proxy')">
                  <template #icon>
                    <PlusOutlined />
                  </template>
                  新建规则
                </a-button>
                <span class="text-caption text-sy-faint">新规则放在本方案规则的最前面</span>
              </div>

              <!-- 按顺序 -->
              <template v-if="view === 'order'">
                <section v-if="inheritGlobal && !priv && globalSplit.pre.length" class="sy-rp-layer">
                  <div class="sy-rp-layer-head">
                    <span class="sy-rp-layer-title">前置全局规则（{{ globalSplit.pre.length }}）</span>
                    <span class="text-caption text-sy-faint">最先检查，所有方案共用</span>
                    <span class="flex-1" />
                    <RouterLink to="/rules" class="text-caption">
                      去修改
                    </RouterLink>
                  </div>
                  <GlobalRuleRow
                    v-for="g in globalSplit.pre"
                    :id="`rpe-pre-${g.n}`"
                    :key="g.rule.id"
                    :rule="g.rule"
                    :n="g.n"
                    stage="pre"
                    :target-label="label(gTarget(g.rule))"
                    :tone="subTargetTone(gTarget(g.rule))"
                    :used="useGlobal(g.rule.id)"
                    :flash="flashGlobal === `rpe-pre-${g.n}`"
                    @update:used="v => setUseGlobal(g.rule.id, v)"
                  />
                </section>

                <section class="sy-rp-layer">
                  <div class="sy-rp-layer-head">
                    <span class="sy-rp-layer-title">本方案规则（{{ items.length }}）</span>
                    <span class="text-caption text-sy-faint">点一条直接在下面修改，拖动左侧把手调整顺序</span>
                  </div>
                  <RuleListVisual
                    v-model:list="items"
                    scope="global"
                    stage=""
                    :expanded-uid="expandedUid"
                    :flash-uid="flashUid"
                    :submitted="submitted"
                    @toggle="toggle"
                    @change="onChange"
                    @action="onAction"
                    @collapse="collapse"
                  />
                  <div v-if="!items.length" class="sy-rp-empty text-body-sm">
                    还没有规则。在上面粘贴网址，或点「新建规则」。没有命中的网站都走{{ priv ? '这台设备的默认出口' : '「最后兜底」' }}。
                    <div class="mt-2">
                      <a-button size="small" :disabled="!ruleSets.library.length" @click="fillFromLibrary">
                        填入内置规则库的全部分类
                      </a-button>
                    </div>
                  </div>
                </section>

                <section v-if="inheritGlobal && !priv && globalSplit.post.length" class="sy-rp-layer">
                  <div class="sy-rp-layer-head">
                    <span class="sy-rp-layer-title">再接上全局规则（{{ globalSplit.post.length }}）</span>
                    <span class="text-caption text-sy-faint">本方案规则都没命中时再检查</span>
                    <span class="flex-1" />
                    <RouterLink to="/rules" class="text-caption">
                      去修改
                    </RouterLink>
                  </div>
                  <GlobalRuleRow
                    v-for="g in globalSplit.post"
                    :id="`rpe-global-${g.n}`"
                    :key="g.rule.id"
                    :rule="g.rule"
                    :n="postStart + g.n"
                    stage="post"
                    :target-label="label(gTarget(g.rule))"
                    :tone="subTargetTone(gTarget(g.rule))"
                    :used="useGlobal(g.rule.id)"
                    :flash="flashGlobal === `rpe-global-${g.n}`"
                    @update:used="v => setUseGlobal(g.rule.id, v)"
                  />
                </section>
                <div v-if="inheritGlobal && !priv && globalRules.loaded && !globalRules.rules.length" class="sy-rp-after text-body-sm">
                  之后接上全局规则：现在没有
                </div>
              </template>

              <!-- 按分组 -->
              <template v-else>
                <div class="sy-rp-note text-caption">
                  规则按顺序匹配，编号小的先生效；这里只是按出口归类。灰色的是全局规则，在「分流规则」页修改
                </div>
                <ProfileExitBoard
                  :cards="boardCards"
                  :expanded-uid="expandedUid"
                  :flash-uid="flashUid"
                  :submitted="submitted"
                  @toggle="toggle"
                  @change="onChange"
                  @collapse="collapse"
                  @action="onAction"
                  @add="boardAdd"
                  @edit-group="boardEditGroup"
                  @set-used="setUseGlobal"
                />
              </template>

              <div v-if="priv" class="sy-rp-devfinal">
                <span class="text-caption text-sy-faint">之后</span>
                <span class="text-body-sm text-sy-muted">以上都没命中时</span>
                <ArrowRightOutlined class="text-caption text-sy-faint" aria-hidden="true" />
                <span class="text-body-sm">
                  走这台设备的默认出口<template v-if="ownerDefault">（{{ ownerDefault }}）</template>
                  <RouterLink v-if="ownerRoute" :to="ownerRoute" class="text-caption ml-2">去「上网方式」改</RouterLink>
                </span>
              </div>
              <div v-if="!priv" class="sy-rp-after text-body-sm">
                之后还有外部订阅规则（优先级更低）{{ extCount ? `：${extCount} 个外部订阅，共 ${extRuleCount} 条` : '：现在没有' }}
              </div>
              <div v-if="!priv" class="sy-rp-final">
                <span class="text-caption text-sy-faint">兜底</span>
                <span class="text-body-sm text-sy-muted">以上都没命中时</span>
                <ArrowRightOutlined class="text-caption text-sy-faint" aria-hidden="true" />
                <SubTargetSelect
                  v-model:value="finalTarget"
                  allow-auto
                  auto-label="自动（用外部订阅的兜底）"
                  :groups="groupOptions"
                  allow-new-group
                  size="small"
                  @create-group="requestGroup({ kind: 'final' })"
                />
              </div>
              <div v-if="!priv" class="text-caption text-sy-faint">
                只影响订阅，设备始终用自己的默认出口。「自动」= 用第一个外部订阅的兜底规则，没有就走「节点选择」
              </div>
            </div>
          </SectionCard>

          <UnsavedBar :count="barCount" :saving="saving" @undo="undo" @save="save" />
        </div>

        <aside class="sy-rp-side">
          <RuleCheckPanel
            v-if="!isNew"
            :findings="pageFindings"
            :loading="checking"
            :error="checkError"
            :out-label="label"
            description="按已保存的内容检查：找出被前面规则挡住、永远不会生效的规则。只做提示，怎么改由你决定。"
            @refresh="id !== undefined && runCheck(id)"
            @jump="jump"
          />
          <SectionCard v-if="!priv" title="客户端里会看到" description="订阅用户的客户端里，分组按这个顺序显示">
            <ol class="sy-rp-client">
              <li v-for="(g, i) in clientGroups" :key="`${i}-${g}`" class="text-body-sm">
                {{ g }}
              </li>
            </ol>
          </SectionCard>
          <SectionCard v-if="priv" title="生效顺序" collapsible :default-open="false">
            <ol class="sy-rp-steps text-body-sm">
              <li>这台设备自己的规则</li>
              <li class="is-current">
                本方案规则
              </li>
              <li>节点规则、全局规则（按设备「高级」里的设置）</li>
              <li>这台设备的默认出口</li>
            </ol>
            <div class="text-caption text-sy-faint mt-2">
              从上往下检查，命中第一条就停。前置全局规则（如果有）排在最前面。
            </div>
          </SectionCard>
          <SectionCard v-else title="生效顺序" collapsible :default-open="false">
            <ol class="sy-rp-steps text-body-sm">
              <li :class="{ 'is-off': !inheritGlobal }">
                前置全局规则
              </li>
              <li class="is-current">
                本方案规则
              </li>
              <li :class="{ 'is-off': !inheritGlobal }">
                后置全局规则
              </li>
              <li>外部订阅规则</li>
              <li>最后兜底：{{ finalLabel }}</li>
            </ol>
            <div class="text-caption text-sy-faint mt-2">
              从上往下检查，命中第一条就停。{{ inheritGlobal ? '' : '现在没接全局规则，灰色两步会跳过。' }}
            </div>
          </SectionCard>
          <SectionCard title="用在设备上时" collapsible :default-open="priv || devices.length > 0">
            <ul class="m-0 pl-4 text-body-sm">
              <li>节点选择、自动选择：走这台设备的默认出口</li>
              <li>服务器、外部订阅：走它下面能用的节点，坏了自动换下一个</li>
              <li>故障转移分组：按顺序用第一个能用的</li>
              <li>自动测速、负载均衡分组：用延迟最低的</li>
              <li>手动选择分组：用第一个有节点的成员{{ priv ? '（在「分组」里的「这台设备用」选）' : '' }}</li>
            </ul>
            <div class="text-caption text-sy-faint mt-2">
              一条规则最多用 9 个节点。一个节点都没有时会拦截，不会改走直连。
            </div>
          </SectionCard>
          <SectionCard v-if="!isNew" :title="`谁在用（${devices.length + users.length}）`">
            <div v-if="devices.length || users.length" class="flex flex-wrap gap-1.5">
              <RouterLink v-for="d in devices" :key="`d${d.id}`" :to="{ name: 'device', params: { id: d.id }, query: { tab: 'rules' } }" class="sy-chip sy-chip-accent">
                设备 · {{ d.name }}
              </RouterLink>
              <RouterLink v-for="u in users" :key="u.id" :to="{ name: 'subscriptions', query: { user: u.id } }" class="sy-chip sy-chip-accent">
                {{ u.name }}
              </RouterLink>
            </div>
            <div v-else class="text-body-sm text-sy-faint">
              还没有人用这个方案。在设备的「分流规则」里，或编辑订阅用户时选它。
            </div>
            <div v-if="copies.length" class="text-caption text-sy-faint mt-2">
              从它复制的设备专用方案：
              <template v-for="(c, i) in copies" :key="c.id">
                <RouterLink :to="{ name: 'device', params: { id: c.ownerDeviceId! }, query: { tab: 'rules' } }">{{ c.ownerDeviceName || `#${c.ownerDeviceId}` }}</RouterLink><template v-if="i < copies.length - 1">、</template>
              </template>
              （改这里不会影响它们）
            </div>
          </SectionCard>
        </aside>
      </div>
    </template>
  </div>
</template>

<style scoped>
.sy-rp {
  width: 100%;
  max-width: 1280px;
  margin-inline: auto;
}
.sy-rp-banner { margin-bottom: 12px; }
.sy-rp-devfinal {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 10px;
  padding: 8px 12px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
}
.sy-rp-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin: -4px 0 16px;
  scroll-margin-top: 80px;
}
.sy-rp-grid {
  display: grid;
  gap: 16px;
  min-width: 0;
}
@media (min-width: 1100px) {
  .sy-rp-grid {
    grid-template-columns: minmax(0, 1fr) minmax(300px, 340px);
    align-items: start;
  }
  .sy-rp-side {
    position: sticky;
    top: 72px;
  }
}
.sy-rp-main { display: grid; gap: 16px; min-width: 0; align-content: start; }
.sy-rp-side { display: grid; gap: 16px; min-width: 0; align-content: start; }
.sy-rp-layer { display: grid; gap: 8px; min-width: 0; }
.sy-rp-layer-head { display: flex; flex-wrap: wrap; align-items: baseline; gap: 4px 8px; }
.sy-rp-layer-title { font-size: 14px; font-weight: 500; color: var(--sy-fg); }
.sy-rp-empty {
  padding: 20px 16px;
  text-align: center;
  color: var(--sy-faint);
  border: 1px dashed var(--sy-line-strong);
  border-radius: var(--sy-radius-lg);
}
.sy-rp-after {
  padding: 6px 10px;
  border: 1px dashed var(--sy-line);
  border-radius: var(--sy-radius-md);
  color: var(--sy-faint);
}
.sy-rp-note {
  padding: 8px 12px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
  color: var(--sy-muted);
}
.sy-rp-final {
  display: grid;
  grid-template-columns: auto auto auto minmax(0, 320px);
  align-items: center;
  gap: 10px;
  padding: 8px 12px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
}
.sy-rp-quick-exit {
  display: flex;
  align-items: center;
  gap: 8px;
  flex: 1 1 240px;
  min-width: 0;
  max-width: 380px;
}
.sy-rp-quick-exit > span { white-space: nowrap; }
.sy-rp-client { margin: 0; padding-inline-start: 20px; display: grid; gap: 4px; }
.sy-rp-steps { margin: 0; padding-inline-start: 20px; display: grid; gap: 4px; color: var(--sy-muted); }
.sy-rp-steps .is-current { color: var(--sy-fg); font-weight: 500; }
.sy-rp-steps .is-off { color: var(--sy-faint); text-decoration: line-through; }
@media (max-width: 640px) {
  .sy-rp-final { grid-template-columns: auto minmax(0, 1fr); }
  .sy-rp-final > :nth-child(2), .sy-rp-final > :nth-child(3) { display: none; }
}
</style>
