<script setup lang="ts">
import type { OutboundRef, Rule } from '@/api/types'
import { ArrowRightOutlined, PlusOutlined, SaveOutlined, UndoOutlined } from '@antdv-next/icons'
import { computed, ref, watch } from 'vue'
import { VueDraggable } from 'vue-draggable-plus'
import OutboundTag from '@/components/common/OutboundTag.vue'
import { cloneRules } from '@/utils/rules'
import RuleEditModal from './RuleEditModal.vue'
import RuleRow from './RuleRow.vue'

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
      <span class="ml-2 text-[12.5px] font-400 color-ant-text-tertiary">从上到下，首个命中生效</span>
    </template>
    <template #extra>
      <a-space :size="8">
        <template v-if="dirty">
          <a-tag color="warning" :bordered="false">
            未保存
          </a-tag>
          <a-button size="small" @click="undo">
            <template #icon>
              <UndoOutlined />
            </template>
            撤销
          </a-button>
          <a-button size="small" type="primary" :loading="saving" @click="save">
            <template #icon>
              <SaveOutlined />
            </template>
            保存
          </a-button>
        </template>
        <a-button size="small" @click="openNew">
          <template #icon>
            <PlusOutlined />
          </template>
          添加规则
        </a-button>
      </a-space>
    </template>

    <div class="text-[12px] color-ant-text-tertiary mb-3">
      同类条件取或，目标与端口取与；IP 段 / geoip 仅在目标为 IP 时生效。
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
      还没有规则，所有流量走默认出口。点「添加规则」开始分流。
    </div>

    <div class="sy-fallback" :class="{ 'is-matched': fallbackMatched }">
      <span class="text-[12px] color-ant-text-tertiary">兜底</span>
      <span class="text-[13px] color-ant-text-secondary">以上都没命中</span>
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
