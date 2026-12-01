<script setup lang="ts">
import type { ProfileGroup, ProfileRule, RuleCheckFinding, RuleCheckRef, RuleProfile, RuleProfileInput } from '@/api/types'
import { HolderOutlined, PlusOutlined } from '@antdv-next/icons'
import { computed, nextTick, ref, watch } from 'vue'
import { VueDraggable } from 'vue-draggable-plus'
import { ApiError, ruleProfilesApi } from '@/api'
import RuleCheckPanel from '@/components/rules/RuleCheckPanel.vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useGlobalRulesStore } from '@/stores/globalRules'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { confirm, feedback } from '@/utils/feedback'
import { groupUsers, hasCycle, removeGroup } from '@/utils/profileGroups'
import { describeCondition } from '@/utils/rules'
import { globalRuleTarget, splitGlobalRules, subTargetKind, subTargetLabel } from '@/utils/subscriptions'
import ProfileGroupsSection from './ProfileGroupsSection.vue'
import ProfileRuleModal from './ProfileRuleModal.vue'
import SubTargetSelect from './SubTargetSelect.vue'

/**
 * 新建 / 编辑规则方案: name, 接上全局规则 (前置 before, 后置 after the profile's own
 * rules; each one can be skipped), 最后兜底, ordered rules (drag to reorder), 规则体检.
 * v0.17: 自定义分组 (ProfileGroupsSection), saved together with the profile.
 */
const props = defineProps<{ profile: RuleProfile | null }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ saved: [p: RuleProfile] }>()

const subs = useSubscriptionsStore()
const relays = useRelaysStore()
const ruleSets = useRuleSetsStore()
const globalRules = useGlobalRulesStore()
const nodes = useNodesStore()

type Item = Omit<ProfileRule, 'id'> & { key: number }
let seq = 0
const name = ref('')
const inheritGlobal = ref(true)
const finalTarget = ref<string>('')
const items = ref<Item[]>([])
/** v0.11: global rule ids this profile skips */
const excluded = ref<number[]>([])
/** v0.17 自定义分组 (draft, in client order) */
const groups = ref<ProfileGroup[]>([])
const saving = ref(false)
const problems = ref<string[]>([])
const snapshot = ref('')
// 规则体检 state (declared before the open watcher, which resets it)
const findings = ref<RuleCheckFinding[] | null>(null)
const checking = ref(false)
const checkError = ref('')

const state = () => JSON.stringify([name.value, inheritGlobal.value, finalTarget.value, items.value.map(({ key: _k, ...r }) => r), [...excluded.value].sort((a, b) => a - b), groups.value])

watch(open, (v) => {
  if (!v)
    return
  const p = props.profile
  name.value = p?.name ?? ''
  inheritGlobal.value = p?.inheritGlobal ?? true
  finalTarget.value = p?.finalTarget ?? ''
  items.value = (p?.rules ?? []).map(r => ({ key: ++seq, enabled: r.enabled, match: r.match, target: r.target, note: r.note }))
  excluded.value = [...(p?.excludeGlobal ?? [])]
  groups.value = (p?.groups ?? []).map(g => ({ ...g, members: [...(g.members ?? [])], include: [...(g.include ?? [])], exclude: [...(g.exclude ?? [])] }))
  problems.value = []
  snapshot.value = state()
  void subs.ensureExternals()
  void relays.ensure()
  void ruleSets.ensure()
  void globalRules.ensure()
  void nodes.ensure()
  findings.value = null
  checkError.value = ''
  if (p)
    void runCheck(p.id)
}, { immediate: true })

const dirty = computed(() => open.value && state() !== snapshot.value)
async function beforeClose() {
  if (!dirty.value)
    return true
  return confirm({ title: '放弃未保存的修改？', okText: '放弃', danger: true })
}

const names = { server: (id: number) => relays.byId(id)?.name, ext: subs.extName, group: (id: number) => groups.value.find(g => g.id === id)?.name }
const groupOptions = computed(() => groups.value.map(g => ({ id: g.id, name: g.name })))

// ---- v0.17 删除分组: whoever points at it is switched to 节点选择 ----
async function removeGroupAt(id: number) {
  const g = groups.value.find(x => x.id === id)
  if (!g)
    return
  const users = groupUsers(id, { rules: items.value, finalTarget: finalTarget.value, groups: groups.value })
  const ok = await confirm({
    title: `删除分组「${g.name}」？`,
    content: users.length
      ? `${users.map(u => u.label).join('、')} 正在使用它。删除后这些地方会改为「节点选择」。`
      : '保存方案后生效。',
    okText: users.length ? '删除并改为节点选择' : '删除',
    danger: true,
  })
  if (!ok)
    return
  const next = removeGroup(id, { rules: items.value, finalTarget: finalTarget.value, groups: groups.value })
  items.value = next.rules
  finalTarget.value = next.finalTarget
  groups.value = next.groups
}
const extCount = computed(() => subs.externals.filter(e => e.enabled && e.importRules).length)

// ---- v0.11 global rules: 前置 before the profile's own rules, 后置 after ----
const globalSplit = computed(() => splitGlobalRules(globalRules.rules))
const nodeById = (id: number) => nodes.nodes.find(n => n.id === id)
const globalTargetOf = (outbound: string) => globalRuleTarget(outbound, nodeById)
function useGlobal(id: number) {
  return !excluded.value.includes(id)
}
function setUseGlobal(id: number, on: boolean) {
  excluded.value = on ? excluded.value.filter(x => x !== id) : [...excluded.value, id]
}
const skippedCount = computed(() => globalRules.rules.filter(r => excluded.value.includes(r.id)).length)

// ---- 规则体检 (saved profiles; checks what is saved) ----
async function runCheck(id: number) {
  checking.value = true
  checkError.value = ''
  try {
    const res = await ruleProfilesApi.check(id)
    if (props.profile?.id === id)
      findings.value = res.findings ?? []
  }
  catch (e) {
    checkError.value = e instanceof Error && e.message ? `检查失败：${e.message}` : '检查失败，请稍后再试'
  }
  finally {
    checking.value = false
  }
}
const checkLabel = (k: string) => subTargetLabel(k, names)
const flash = ref('')
let flashTimer: ReturnType<typeof setTimeout> | undefined
async function jump(r: RuleCheckRef) {
  const id = r.layer === 'pre' || r.layer === 'global' ? `rpe-${r.layer}-${r.index + 1}` : `rpe-profile-${r.index + 1}`
  if (r.layer === 'profile' && dirty.value) {
    feedback.message.info('体检按已保存的内容检查，先保存再查看')
    return
  }
  if ((r.layer === 'pre' || r.layer === 'global') && !inheritGlobal.value)
    inheritGlobal.value = true
  await nextTick()
  const el = document.getElementById(id)
  if (!el) {
    feedback.message.info('找不到这条规则，可能已被修改')
    return
  }
  el.scrollIntoView({ block: 'center', behavior: 'smooth' })
  flash.value = id
  clearTimeout(flashTimer)
  flashTimer = setTimeout(() => (flash.value = ''), 1600)
}

const extRuleCount = computed(() => subs.externals.filter(e => e.enabled && e.importRules).reduce((n, e) => n + e.ruleCount, 0))

// ---- rule modal ----
const ruleOpen = ref(false)
const editIndex = ref<number | null>(null)
const editingRule = computed(() => (editIndex.value === null ? null : items.value[editIndex.value] ?? null))
function addRule() {
  editIndex.value = null
  ruleOpen.value = true
}
function editRule(i: number) {
  editIndex.value = i
  ruleOpen.value = true
}
function onRule(r: Omit<ProfileRule, 'id'>) {
  if (editIndex.value === null)
    items.value.push({ ...r, key: ++seq })
  else items.value.splice(editIndex.value, 1, { ...r, key: items.value[editIndex.value]!.key })
}
function removeRule(i: number) {
  items.value.splice(i, 1)
}

async function save() {
  problems.value = []
  if (!name.value.trim()) {
    problems.value = ['请填写方案名字']
    return
  }
  if (hasCycle(groups.value)) {
    problems.value = ['分组之间不能互相包含']
    return
  }
  const body: RuleProfileInput = {
    name: name.value.trim(),
    inheritGlobal: inheritGlobal.value,
    finalTarget: finalTarget.value as RuleProfileInput['finalTarget'],
    rules: items.value.map(({ key: _k, ...r }) => r),
    excludeGlobal: [...excluded.value].sort((a, b) => a - b),
    groups: groups.value,
  }
  saving.value = true
  try {
    const p = props.profile
      ? await ruleProfilesApi.update(props.profile.id, body)
      : await ruleProfilesApi.create(body)
    feedback.message.success(props.profile ? '已保存，订阅用户下次更新时生效' : `已添加「${p.name}」`)
    snapshot.value = state()
    if (props.profile)
      void runCheck(p.id)
    emit('saved', p)
    open.value = false
  }
  catch (e) {
    if (e instanceof ApiError && e.problems.length)
      problems.value = e.problems
  }
  finally {
    saving.value = false
  }
}
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="profile ? `编辑规则方案 · ${profile.name}` : '新建规则方案'" :width="760" top :before-close="beforeClose">
    <div class="sy-stack">
      <a-form layout="vertical" @submit.prevent>
        <a-form-item label="名字" required>
          <a-input v-model:value="name" :maxlength="64" placeholder="例如「国内直连，其余走代理」" class="max-w-[420px]" />
        </a-form-item>
        <a-form-item class="mb-2!">
          <label class="sy-row cursor-pointer">
            <a-switch v-model:checked="inheritGlobal" size="small" />
            <span class="text-body-sm">接上全局规则</span>
          </label>
          <div class="text-caption text-sy-faint mt-1">
            加上「分流规则」页里的全局规则：前置的排在这些规则前面，其余排在后面。不想要的可以单独跳过{{ inheritGlobal && skippedCount ? `（已跳过 ${skippedCount} 条）` : '' }}
          </div>
        </a-form-item>
      </a-form>

      <ProfileGroupsSection v-model:groups="groups" :rules="items" :final-target="finalTarget" @remove="removeGroupAt" />

      <section v-if="inheritGlobal && globalSplit.pre.length" class="grid gap-1.5">
        <div class="flex items-center gap-2">
          <span class="text-body-sm font-500">先过前置全局规则（{{ globalSplit.pre.length }}）</span>
          <span class="text-caption text-sy-faint">最先检查，所有方案共用</span>
          <span class="flex-1" />
          <router-link to="/rules" class="text-caption">
            去修改
          </router-link>
        </div>
        <div
          v-for="g in globalSplit.pre" :id="`rpe-pre-${g.n}`" :key="g.rule.id" class="sy-rpe-row sy-rpe-grow"
          :class="{ 'is-off': !g.rule.enabled || !useGlobal(g.rule.id), 'is-flash': flash === `rpe-pre-${g.n}` }"
        >
          <span class="mono text-caption text-sy-faint">#{{ g.n }}</span>
          <span class="sy-rpe-text">
            <span v-if="g.rule.note" class="font-500 mr-1.5">{{ g.rule.note }}</span>
            <span class="text-sy-muted">{{ describeCondition(g.rule.match, ruleSets.label) }}</span>
            <span v-if="!g.rule.enabled" class="text-caption text-sy-faint ml-1.5">（已在分流规则页关闭）</span>
          </span>
          <span class="sy-chip" :class="subTargetKind(globalTargetOf(g.rule.outbound)) === 'direct' ? 'sy-chip-ok' : subTargetKind(globalTargetOf(g.rule.outbound)) === 'block' ? 'sy-chip-bad' : 'sy-chip-accent'">
            {{ subTargetLabel(globalTargetOf(g.rule.outbound), names) }}
          </span>
          <label class="sy-row cursor-pointer gap-1.5 text-caption text-sy-muted">
            <a-switch :checked="useGlobal(g.rule.id)" size="small" :aria-label="`本方案使用前置全局规则 #${g.n}`" @change="(v: unknown) => setUseGlobal(g.rule.id, !!v)" />
            本方案使用
          </label>
        </div>
      </section>
      <section class="grid gap-2">
        <div class="flex items-center gap-2">
          <span class="text-body-sm font-500">规则（{{ items.length }}）</span>
          <span class="text-caption text-sy-faint">从上到下，命中第一条就按它走</span>
          <span class="flex-1" />
          <a-button size="small" @click="addRule">
            <template #icon>
              <PlusOutlined />
            </template>
            添加规则
          </a-button>
        </div>
        <div v-if="!items.length" class="sy-rpe-empty text-body-sm text-sy-muted">
          还没有规则。没有规则时，所有网站都走「最后兜底」。
        </div>
        <VueDraggable v-else v-model="items" handle=".sy-rpe-grip" :animation="150" :disabled="items.length < 2" class="grid gap-1.5">
          <div v-for="(r, i) in items" :id="`rpe-profile-${i + 1}`" :key="r.key" class="sy-rpe-row" :class="{ 'is-off': !r.enabled, 'is-flash': flash === `rpe-profile-${i + 1}` }">
            <HolderOutlined v-if="items.length > 1" class="sy-rpe-grip" aria-label="拖动排序" />
            <span v-else />
            <span class="mono text-caption text-sy-faint">#{{ i + 1 }}</span>
            <button type="button" class="sy-rpe-main" @click="editRule(i)">
              <span v-if="r.note" class="font-500 mr-1.5">{{ r.note }}</span>
              <span class="text-sy-muted">{{ describeCondition(r.match, ruleSets.label) }}</span>
            </button>
            <span class="sy-chip" :class="subTargetKind(r.target) === 'direct' ? 'sy-chip-ok' : subTargetKind(r.target) === 'block' ? 'sy-chip-bad' : 'sy-chip-accent'">
              {{ subTargetLabel(r.target, names) }}
            </span>
            <a-switch v-model:checked="r.enabled" size="small" :aria-label="`启用规则 #${i + 1}`" />
            <a-button type="text" size="small" danger aria-label="删除" @click="removeRule(i)">
              删除
            </a-button>
          </div>
        </VueDraggable>
      </section>

      <section v-if="inheritGlobal && globalSplit.post.length" class="grid gap-1.5">
        <div class="flex items-center gap-2">
          <span class="text-body-sm font-500">再接上全局规则（{{ globalSplit.post.length }}）</span>
          <span class="text-caption text-sy-faint">方案规则都没命中时再检查</span>
          <span class="flex-1" />
          <router-link to="/rules" class="text-caption">
            去修改
          </router-link>
        </div>
        <div
          v-for="g in globalSplit.post" :id="`rpe-global-${g.n}`" :key="g.rule.id" class="sy-rpe-row sy-rpe-grow"
          :class="{ 'is-off': !g.rule.enabled || !useGlobal(g.rule.id), 'is-flash': flash === `rpe-global-${g.n}` }"
        >
          <span class="mono text-caption text-sy-faint">#{{ g.n }}</span>
          <span class="sy-rpe-text">
            <span v-if="g.rule.note" class="font-500 mr-1.5">{{ g.rule.note }}</span>
            <span class="text-sy-muted">{{ describeCondition(g.rule.match, ruleSets.label) }}</span>
            <span v-if="!g.rule.enabled" class="text-caption text-sy-faint ml-1.5">（已在分流规则页关闭）</span>
          </span>
          <span class="sy-chip" :class="subTargetKind(globalTargetOf(g.rule.outbound)) === 'direct' ? 'sy-chip-ok' : subTargetKind(globalTargetOf(g.rule.outbound)) === 'block' ? 'sy-chip-bad' : 'sy-chip-accent'">
            {{ subTargetLabel(globalTargetOf(g.rule.outbound), names) }}
          </span>
          <label class="sy-row cursor-pointer gap-1.5 text-caption text-sy-muted">
            <a-switch :checked="useGlobal(g.rule.id)" size="small" :aria-label="`本方案使用全局规则 #${g.n}`" @change="(v: unknown) => setUseGlobal(g.rule.id, !!v)" />
            本方案使用
          </label>
        </div>
      </section>
      <div v-if="inheritGlobal && globalRules.loaded && !globalRules.rules.length" class="sy-rpe-after text-body-sm">
        之后接上全局规则：现在没有
      </div>
      <div class="sy-rpe-after text-body-sm">
        之后还有外部订阅规则（优先级更低）{{ extCount ? `：${extCount} 个外部订阅，共 ${extRuleCount} 条` : '：现在没有' }}
      </div>

      <a-form layout="vertical" @submit.prevent>
        <a-form-item label="最后兜底" extra="上面都没命中时走哪里。「自动」= 用第一个外部订阅的兜底规则，没有就走「节点选择」" class="mb-0!">
          <SubTargetSelect v-model:value="finalTarget" allow-auto auto-label="自动（用外部订阅的兜底）" :groups="groupOptions" />
        </a-form-item>
      </a-form>

      <RuleCheckPanel
        v-if="profile"
        :findings="findings"
        :loading="checking"
        :error="checkError"
        :out-label="checkLabel"
        description="按已保存的内容检查：找出被前面规则挡住、永远不会生效的规则。只做提示，怎么改由你决定。"
        @refresh="profile && runCheck(profile.id)"
        @jump="jump"
      />

      <a-alert v-if="problems.length" type="error" show-icon>
        <template #title>
          <ul class="m-0 pl-4">
            <li v-for="p in problems" :key="p">
              {{ p }}
            </li>
          </ul>
        </template>
      </a-alert>
    </div>
    <ProfileRuleModal v-model:open="ruleOpen" :rule="editingRule" :groups="groupOptions" @save="onRule" />
    <template #footer>
      <a-button @click="beforeClose().then(ok => ok && (open = false))">
        取消
      </a-button>
      <a-button type="primary" :loading="saving" @click="save">
        保存
      </a-button>
    </template>
  </ResponsiveDialog>
</template>

<style scoped>
.sy-rpe-empty {
  padding: 16px;
  border: 1px dashed var(--sy-line-strong);
  border-radius: var(--sy-radius-md);
  text-align: center;
}
.sy-rpe-row {
  display: grid;
  grid-template-columns: 16px 30px minmax(0, 1fr) auto auto auto;
  align-items: center;
  gap: 8px;
  padding: 6px 8px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
}
.sy-rpe-row.is-off { opacity: .55; }
.sy-rpe-row.is-flash { border-color: var(--sy-accent); box-shadow: 0 0 0 2px var(--sy-accent-soft); }
.sy-rpe-row.sy-rpe-grow { grid-template-columns: 30px minmax(0, 1fr) auto auto; }
.sy-rpe-text { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.sy-rpe-grip { cursor: grab; color: var(--sy-faint); }
.sy-rpe-main {
  min-width: 0;
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  color: inherit;
  text-align: start;
  cursor: pointer;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sy-rpe-main:hover { color: var(--sy-accent); }
.sy-rpe-after {
  padding: 6px 10px;
  border: 1px dashed var(--sy-line);
  border-radius: var(--sy-radius-md);
  color: var(--sy-faint);
}
@media (max-width: 640px) {
  .sy-rpe-row { grid-template-columns: 16px minmax(0, 1fr) auto auto; }
  .sy-rpe-row > .mono { display: none; }
  .sy-rpe-main { grid-column: 2 / 5; grid-row: 1; }
  .sy-rpe-row > .sy-chip { grid-column: 2; grid-row: 2; justify-self: start; }
  .sy-rpe-row.sy-rpe-grow { grid-template-columns: minmax(0, 1fr) auto; }
  .sy-rpe-grow > .sy-rpe-text { grid-column: 1 / 3; grid-row: 1; }
  .sy-rpe-grow > .sy-chip { grid-column: 1; grid-row: 2; }
  .sy-rpe-grow > label { grid-column: 2; grid-row: 2; }
}
</style>
