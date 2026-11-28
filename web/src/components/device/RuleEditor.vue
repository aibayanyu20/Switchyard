<script setup lang="ts">
import type { OutboundRef, Rule } from '@/api/types'
import type { RulePack } from '@/utils/presets'
import { AppstoreAddOutlined, ArrowRightOutlined, SaveOutlined, SettingOutlined, UndoOutlined } from '@antdv-next/icons'
import { computed, ref, watch } from 'vue'
import { VueDraggable } from 'vue-draggable-plus'
import OutboundTag from '@/components/common/OutboundTag.vue'
import { feedback } from '@/utils/feedback'
import { addPack } from '@/utils/presets'
import { cloneRules } from '@/utils/rules'
import QuickPacks from './QuickPacks.vue'
import RuleEditModal from './RuleEditModal.vue'
import RuleRow from './RuleRow.vue'
import SmartRuleInput from './SmartRuleInput.vue'

const props = defineProps<{
  /** saved rule list from the server */
  rules: Rule[]
  defaultOutbound: OutboundRef
  saving: boolean
  /** explain result to highlight: matched index (-1 = default) and uncertain indices */
  highlight: { matched: number, uncertain: number[] } | null
}>()
const emit = defineEmits<{ save: [rules: Rule[]], dirtyChange: [dirty: boolean] }>()

interface Item { uid: number, rule: Rule }
let uidSeq = 0
const toItems = (rs: Rule[]): Item[] => cloneRules(rs).map(rule => ({ uid: ++uidSeq, rule }))

const snapshot = (rs: Rule[]) => JSON.stringify(rs)

const items = ref<Item[]>(toItems(props.rules))
// reset only when the saved list really changed (a device update that leaves
// the rules untouched must not discard unsaved edits)
watch(() => snapshot(props.rules), () => (items.value = toItems(props.rules)))
const dirty = computed(() => snapshot(items.value.map(i => i.rule)) !== snapshot(props.rules))
watch(dirty, d => emit('dirtyChange', d))

const editOpen = ref(false)
const editingUid = ref<number | null>(null)
const editingRule = computed(() => items.value.find(i => i.uid === editingUid.value)?.rule ?? null)

function openNew() {
  editingUid.value = null
  editOpen.value = true
}
function openEdit(uid: number) {
  editingUid.value = uid
  editOpen.value = true
}
function onSaveRule(r: Rule) {
  const i = items.value.findIndex(x => x.uid === editingUid.value)
  if (i >= 0)
    items.value[i] = { uid: items.value[i]!.uid, rule: r }
  else items.value.push({ uid: ++uidSeq, rule: r })
}
/** 智能输入: new rules go first so they win over broader ones below */
function onSmartAdd(r: Rule) {
  items.value.unshift({ uid: ++uidSeq, rule: r })
  feedback.message.success('已添加到第 1 条，点上方「保存并生效」后生效')
}

/** 快捷添加: addPack decides placement; keep uids of untouched rules for stable drag keys */
function onPackAdd(pack: RulePack, outbound: OutboundRef) {
  const byRule = new Map(items.value.map(it => [it.rule, it.uid]))
  const next = addPack(items.value.map(it => it.rule), pack, outbound)
  items.value = next.map(rule => ({ uid: byRule.get(rule) ?? ++uidSeq, rule }))
  feedback.message.success(`已添加「${pack.label}」，点上方「保存并生效」后生效`)
}

// show the quick packs straight away while the list is still (nearly) empty
const packsOpen = ref(props.rules.length < 3)

function removeAt(i: number) {
  items.value.splice(i, 1)
}
function toggleAt(i: number, enabled: boolean) {
  items.value[i]!.rule.enabled = enabled
}
function undo() {
  items.value = toItems(props.rules)
}
function save() {
  emit('save', items.value.map(i => i.rule))
}

/** highlight only applies to the saved order */
function markOf(i: number): 'matched' | 'uncertain' | null {
  if (!props.highlight || dirty.value)
    return null
  if (props.highlight.matched === i)
    return 'matched'
  return props.highlight.uncertain.includes(i) ? 'uncertain' : null
}
const fallbackMatched = computed(() => !!props.highlight && !dirty.value && props.highlight.matched === -1)
</script>

<template>
  <a-card variant="borderless">
    <template #title>
      <span>分流规则</span>
      <span class="ml-2 text-[12.5px] font-400 color-ant-text-tertiary">决定哪些网站走代理、哪些直连</span>
    </template>
    <template #extra>
      <a-space :size="8">
        <a-button size="small" :type="packsOpen ? 'default' : 'primary'" @click="packsOpen = !packsOpen">
          <template #icon>
            <AppstoreAddOutlined />
          </template>
          {{ packsOpen ? '收起快捷添加' : '快捷添加' }}
        </a-button>
        <a-tooltip title="手动填写所有匹配条件（域名正则、协议等）">
          <a-button size="small" @click="openNew">
            <template #icon>
              <SettingOutlined />
            </template>
            高级添加
          </a-button>
        </a-tooltip>
      </a-space>
    </template>

    <a-alert v-if="dirty" type="warning" show-icon class="mb-3">
      <template #title>
        规则已修改，还没生效
      </template>
      <template #description>
        点「保存并生效」后，设备马上按新规则上网；不想要这些修改可以点「撤销」。
      </template>
      <template #action>
        <a-space orientation="vertical" :size="6">
          <a-button size="small" type="primary" :loading="saving" @click="save">
            <template #icon>
              <SaveOutlined />
            </template>
            保存并生效
          </a-button>
          <a-button size="small" block @click="undo">
            <template #icon>
              <UndoOutlined />
            </template>
            撤销
          </a-button>
        </a-space>
      </template>
    </a-alert>

    <div v-if="packsOpen" class="mb-3">
      <div class="text-[13px] font-500 mb-1">
        快捷添加
      </div>
      <div class="text-[12px] color-ant-text-tertiary mb-2">
        常用的一组规则，一键加上，会自动放到合适的位置。
      </div>
      <QuickPacks :rules="items.map(i => i.rule)" :default-outbound="defaultOutbound" @add="onPackAdd" />
    </div>

    <SmartRuleInput :default-outbound="defaultOutbound" class="mb-3" @add="onSmartAdd" />

    <div class="text-[12px] color-ant-text-tertiary mb-2">
      从上到下逐条检查，命中第一条就按它走；可以拖动左侧把手调整顺序。
    </div>

    <VueDraggable v-model="items" handle=".sy-grip" :animation="150" class="grid gap-2">
      <RuleRow
        v-for="(it, i) in items"
        :key="it.uid"
        :rule="it.rule"
        :index="i"
        :mark="markOf(i)"
        @edit="openEdit(it.uid)"
        @remove="removeAt(i)"
        @toggle="v => toggleAt(i, v)"
      />
    </VueDraggable>
    <div v-if="!items.length" class="py-6 text-center text-[13px] color-ant-text-tertiary b-1 b-dashed b-ant-border-sec rounded-lg">
      还没有规则，所有流量都走下面的默认出口。<br>
      可以用「快捷添加」一键加上常用规则，或在上面输入网站。
    </div>

    <div class="sy-fallback" :class="{ 'is-matched': fallbackMatched }">
      <span class="text-[12px] color-ant-text-tertiary">兜底</span>
      <span class="text-[13px] color-ant-text-secondary">以上都没命中时（默认出口）</span>
      <ArrowRightOutlined class="text-[12px] color-ant-text-tertiary" />
      <OutboundTag :value="defaultOutbound" />
    </div>

    <RuleEditModal v-model:open="editOpen" :rule="editingRule" @save="onSaveRule" />
  </a-card>
</template>

<style scoped>
.sy-fallback {
  display: grid;
  grid-template-columns: auto 1fr auto auto;
  align-items: center;
  gap: 10px;
  margin-top: 8px;
  padding: 8px 12px;
  border: 1px dashed var(--sy-line);
  border-radius: 8px;
}
.sy-fallback.is-matched {
  border-style: solid;
  border-color: var(--sy-accent);
  background: var(--sy-accent-soft);
}
</style>
