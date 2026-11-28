<script setup lang="ts">
import type { OutboundRef, Rule } from '@/api/types'
import type { RuleContext } from '@/utils/layers'
import type { RulePack } from '@/utils/presets'
import { AppstoreAddOutlined, ArrowRightOutlined, SaveOutlined, SettingOutlined, UndoOutlined } from '@antdv-next/icons'
import { computed, ref, watch } from 'vue'
import { VueDraggable } from 'vue-draggable-plus'
import OutboundTag from '@/components/common/OutboundTag.vue'
import { useNodesStore } from '@/stores/nodes'
import { feedback } from '@/utils/feedback'
import { rulesSnapshot } from '@/utils/layers'
import { addPack } from '@/utils/presets'
import { cloneRules } from '@/utils/rules'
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
}>(), { defaultOutbound: undefined, context: 'device', highlight: null, title: undefined, subtitle: undefined, bare: false })
const emit = defineEmits<{ save: [rules: Rule[]], dirtyChange: [dirty: boolean] }>()

const nodesStore = useNodesStore()

interface Item { uid: number, rule: Rule }
let uidSeq = 0
const toItems = (rs: Rule[]): Item[] => cloneRules(rs).map(rule => ({ uid: ++uidSeq, rule }))

const items = ref<Item[]>(toItems(props.rules))
const mode = ref<'form' | 'json'>('form')
/** JSON mode: last parse problems (rules list keeps the last valid state) */
const jsonProblems = ref<string[]>([])

// reset only when the saved list really changed (an update that leaves
// the rules untouched must not discard unsaved edits)
watch(() => rulesSnapshot(props.rules), () => {
  items.value = toItems(props.rules)
  jsonProblems.value = []
  jsonKey.value++
})
const dirty = computed(() => jsonProblems.value.length > 0 || rulesSnapshot(items.value.map(i => i.rule)) !== rulesSnapshot(props.rules))
watch(dirty, d => emit('dirtyChange', d))

const LABELS: Record<RuleContext, { title: string, subtitle: string, effect: string }> = {
  device: { title: '分流规则', subtitle: '决定哪些网站走代理、哪些直连', effect: '设备马上按新规则上网' },
  node: { title: '节点规则', subtitle: '默认出口是这个节点的设备都会用到', effect: '使用这个节点的设备马上按新规则上网' },
  global: { title: '全局规则', subtitle: '所有继承全局规则的设备都会用到', effect: '所有继承全局规则的设备马上按新规则上网' },
}
const labels = computed(() => LABELS[props.context])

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
  jsonProblems.value = []
  jsonKey.value++
}
function save() {
  if (jsonProblems.value.length) {
    feedback.message.error('JSON 里还有错误，改好后再保存')
    return
  }
  emit('save', items.value.map(i => i.rule))
}

// ---- JSON mode ----
/** bump to make the JSON editor re-read the list (undo / saved list changed) */
const jsonKey = ref(0)
const nodeIds = computed(() => new Set(nodesStore.nodes.map(n => n.id)))
function onJsonChange(rules: Rule[] | null, problems: string[]) {
  jsonProblems.value = problems
  if (rules)
    items.value = rules.map(rule => ({ uid: ++uidSeq, rule }))
}
function setMode(m: 'form' | 'json') {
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
  { label: '高级：JSON', value: 'json' },
]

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
</script>

<template>
  <a-card variant="borderless" :styles="bare ? { body: { padding: 0 } } : undefined">
    <template v-if="!bare" #title>
      <span>{{ title ?? labels.title }}</span>
      <span class="ml-2 text-[12.5px] font-400 color-ant-text-tertiary">{{ subtitle ?? labels.subtitle }}</span>
    </template>
    <template v-if="!bare" #extra>
      <a-segmented size="small" :value="mode" :options="modeOptions" @change="(v: unknown) => setMode(v as 'form' | 'json')" />
    </template>

    <div v-if="bare" class="flex justify-end mb-3">
      <a-segmented size="small" :value="mode" :options="modeOptions" @change="(v: unknown) => setMode(v as 'form' | 'json')" />
    </div>

    <a-alert v-if="dirty" type="warning" show-icon class="mb-3">
      <template #title>
        规则已修改，还没生效
      </template>
      <template #description>
        点「保存并生效」后，{{ labels.effect }}；不想要这些修改可以点「撤销」。
      </template>
      <template #action>
        <a-space orientation="vertical" :size="6">
          <a-button size="small" type="primary" :loading="saving" :disabled="jsonProblems.length > 0" @click="save">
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

    <RuleJsonEditor
      v-if="mode === 'json'"
      :key="jsonKey"
      :rules="items.map(i => i.rule)"
      :node-ids="nodeIds"
      @change="onJsonChange"
    />

    <template v-else>
      <div class="flex flex-wrap items-center gap-2 mb-3">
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
      </div>

      <div v-if="packsOpen" class="mb-3">
        <div class="text-[13px] font-500 mb-1">
          快捷添加
        </div>
        <div class="text-[12px] color-ant-text-tertiary mb-2">
          常用的一组规则，一键加上，会自动放到合适的位置。<template v-if="context === 'node'">
            「走本节点」= 通过「{{ thisNode }}」访问。
          </template>
        </div>
        <QuickPacks :rules="items.map(i => i.rule)" :default-outbound="defaultOutbound" :context="context" @add="onPackAdd" />
      </div>

      <SmartRuleInput :default-outbound="defaultOutbound" :context="context" class="mb-3" @add="onSmartAdd" />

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
        <template v-if="context === 'device'">
          还没有规则，所有流量都走下面的默认出口。<br>
        </template>
        <template v-else>
          还没有规则。<br>
        </template>
        可以用「快捷添加」一键加上常用规则，或在上面输入网站。
      </div>
    </template>

    <div v-if="context === 'device' && defaultOutbound" class="sy-fallback" :class="{ 'is-matched': fallbackMatched }">
      <span class="text-[12px] color-ant-text-tertiary">兜底</span>
      <span class="text-[13px] color-ant-text-secondary">以上都没命中时（默认出口）</span>
      <ArrowRightOutlined class="text-[12px] color-ant-text-tertiary" />
      <OutboundTag :value="defaultOutbound" />
    </div>
    <div v-else-if="context === 'node'" class="sy-fallback sy-fallback-text">
      <span class="text-[12px] color-ant-text-tertiary">之后</span>
      <span class="text-[13px] color-ant-text-secondary">都没命中时，继续检查全局规则，最后走设备的默认出口（也就是「{{ thisNode }}」）</span>
    </div>
    <div v-else-if="context === 'global'" class="sy-fallback sy-fallback-text">
      <span class="text-[12px] color-ant-text-tertiary">之后</span>
      <span class="text-[13px] color-ant-text-secondary">都没命中时，每台设备走自己的默认出口</span>
    </div>

    <RuleEditModal v-model:open="editOpen" :rule="editingRule" :default-outbound="context === 'node' ? defaultOutbound : undefined" @save="onSaveRule" />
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
.sy-fallback-text { grid-template-columns: auto 1fr; }
.sy-fallback.is-matched {
  border-style: solid;
  border-color: var(--sy-accent);
  background: var(--sy-accent-soft);
}
</style>
