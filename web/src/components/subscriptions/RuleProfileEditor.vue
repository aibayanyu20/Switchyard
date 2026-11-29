<script setup lang="ts">
import type { ProfileRule, RuleProfile, RuleProfileInput } from '@/api/types'
import { HolderOutlined, PlusOutlined } from '@antdv-next/icons'
import { computed, ref, watch } from 'vue'
import { VueDraggable } from 'vue-draggable-plus'
import { ApiError, ruleProfilesApi } from '@/api'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useRelaysStore } from '@/stores/relays'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { confirm, feedback } from '@/utils/feedback'
import { describeCondition } from '@/utils/rules'
import { subTargetKind, subTargetLabel } from '@/utils/subscriptions'
import ProfileRuleModal from './ProfileRuleModal.vue'
import SubTargetSelect from './SubTargetSelect.vue'

/** 新建 / 编辑规则方案: name, 接上全局规则, 最后兜底, ordered rules (drag to reorder). */
const props = defineProps<{ profile: RuleProfile | null }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ saved: [p: RuleProfile] }>()

const subs = useSubscriptionsStore()
const relays = useRelaysStore()
const ruleSets = useRuleSetsStore()

type Item = Omit<ProfileRule, 'id'> & { key: number }
let seq = 0
const name = ref('')
const inheritGlobal = ref(true)
const finalTarget = ref<string>('')
const items = ref<Item[]>([])
const saving = ref(false)
const problems = ref<string[]>([])
const snapshot = ref('')

const state = () => JSON.stringify([name.value, inheritGlobal.value, finalTarget.value, items.value.map(({ key: _k, ...r }) => r)])

watch(open, (v) => {
  if (!v)
    return
  const p = props.profile
  name.value = p?.name ?? ''
  inheritGlobal.value = p?.inheritGlobal ?? true
  finalTarget.value = p?.finalTarget ?? ''
  items.value = (p?.rules ?? []).map(r => ({ key: ++seq, enabled: r.enabled, match: r.match, target: r.target, note: r.note }))
  problems.value = []
  snapshot.value = state()
  void subs.ensureExternals()
  void relays.ensure()
  void ruleSets.ensure()
}, { immediate: true })

const dirty = computed(() => open.value && state() !== snapshot.value)
async function beforeClose() {
  if (!dirty.value)
    return true
  return confirm({ title: '放弃未保存的修改？', okText: '放弃', danger: true })
}

const names = { server: (id: number) => relays.byId(id)?.name, ext: subs.extName }
const extCount = computed(() => subs.externals.filter(e => e.enabled && e.importRules).length)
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
  const body: RuleProfileInput = {
    name: name.value.trim(),
    inheritGlobal: inheritGlobal.value,
    finalTarget: finalTarget.value as RuleProfileInput['finalTarget'],
    rules: items.value.map(({ key: _k, ...r }) => r),
  }
  saving.value = true
  try {
    const p = props.profile
      ? await ruleProfilesApi.update(props.profile.id, body)
      : await ruleProfilesApi.create(body)
    feedback.message.success(props.profile ? '已保存，订阅用户下次更新时生效' : `已添加「${p.name}」`)
    snapshot.value = state()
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
            在这些规则后面，加上「分流规则」页里的全局规则（去广告、局域网直连等）
          </div>
        </a-form-item>
      </a-form>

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
          <div v-for="(r, i) in items" :key="r.key" class="sy-rpe-row" :class="{ 'is-off': !r.enabled }">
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

      <div v-if="inheritGlobal" class="sy-rpe-after text-body-sm">
        之后接上全局规则
      </div>
      <div class="sy-rpe-after text-body-sm">
        之后还有外部订阅规则（优先级更低）{{ extCount ? `：${extCount} 个外部订阅，共 ${extRuleCount} 条` : '：现在没有' }}
      </div>

      <a-form layout="vertical" @submit.prevent>
        <a-form-item label="最后兜底" extra="上面都没命中时走哪里。「自动」= 用第一个外部订阅的兜底规则，没有就走「节点选择」" class="mb-0!">
          <SubTargetSelect v-model:value="finalTarget" allow-auto auto-label="自动（用外部订阅的兜底）" />
        </a-form-item>
      </a-form>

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
    <ProfileRuleModal v-model:open="ruleOpen" :rule="editingRule" @save="onRule" />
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
}
</style>
