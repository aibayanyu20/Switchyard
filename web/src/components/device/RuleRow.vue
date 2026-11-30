<script setup lang="ts">
import type { Rule } from '@/api/types'
import { ArrowRightOutlined, EllipsisOutlined, HolderOutlined } from '@antdv-next/icons'
import { computed, ref } from 'vue'
import OutboundTag from '@/components/common/OutboundTag.vue'
import { useNodesStore } from '@/stores/nodes'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { ruleSetNames, usesSniff } from '@/utils/ruleTree'
import { describeRule, geoipName, geositeName, ruleChips } from '@/utils/rules'

const props = withDefaults(defineProps<{
  rule: Rule
  index: number
  mark: 'matched' | 'uncertain' | null
  /** show the drag handle (only with ≥ 2 rules) */
  draggable?: boolean
  /** v0.11 global rules: extra menu item (「移到前置」/「移到后置」) */
  moveLabel?: string
}>(), { draggable: true, moveLabel: undefined })
const emit = defineEmits<{ edit: [], remove: [], toggle: [enabled: boolean], move: [] }>()

const nodesStore = useNodesStore()
const chips = computed(() => ruleChips(props.rule.match).map(c => ({
  ...c,
  friendly: c.key === 'geosite' ? geositeName(c.value) : c.key === 'geoip' ? geoipName(c.value) : '',
})))
const MAX_CHIPS = 8
const expanded = ref(false)
const shownChips = computed(() => expanded.value ? chips.value : chips.value.slice(0, MAX_CHIPS))
const hidden = computed(() => chips.value.length - shownChips.value.length)
const ruleSetsStore = useRuleSetsStore()
if (ruleSetNames(props.rule.match).length)
  void ruleSetsStore.ensure()
const description = computed(() => describeRule(props.rule, nodesStore.label, ruleSetsStore.label))
/** v0.9 tags: 组合条件 · 并且 · N 组 / 取反 / 拦截·静默 / 识别流量 */
const tags = computed(() => {
  const m = props.rule.match
  const out: Array<{ text: string, tone: string, title?: string }> = []
  if (m.logical)
    out.push({ text: `组合条件 · ${m.logical.mode === 'or' ? '或者' : '并且'} · ${m.logical.rules.length} 组`, tone: 'accent' })
  if (m.invert)
    out.push({ text: '取反', tone: 'signal', title: '不满足这些条件时才生效' })
  if (props.rule.outbound === 'drop')
    out.push({ text: '拦截·静默', tone: 'bad', title: '静默丢弃，对方会一直等到超时' })
  if (usesSniff(m))
    out.push({ text: '识别流量', tone: 'plain', title: '需要先识别流量，每条新连接最多多等 0.3 秒' })
  return out
})

const menuItems = computed(() => [
  { key: 'edit', label: '编辑' },
  { key: 'toggle', label: props.rule.enabled ? '停用' : '启用' },
  ...(props.moveLabel ? [{ key: 'move', label: props.moveLabel }] : []),
  { type: 'divider' as const },
  { key: 'remove', label: '删除', danger: true },
])
function onMenu(e: { key: string | number }) {
  if (e.key === 'edit')
    emit('edit')
  else if (e.key === 'toggle')
    emit('toggle', !props.rule.enabled)
  else if (e.key === 'move')
    emit('move')
  else if (e.key === 'remove')
    emit('remove')
}
</script>

<template>
  <div class="sy-rule" :class="{ 'is-off': !rule.enabled, 'is-matched': mark === 'matched', 'is-uncertain': mark === 'uncertain', 'no-drag': !draggable }">
    <span v-if="draggable" class="sy-grip" aria-label="拖动排序" title="拖动排序"><HolderOutlined /></span>
    <span v-else />
    <span class="mono sy-idx">{{ index + 1 }}</span>
    <div class="sy-body" @dblclick="emit('edit')">
      <div class="sy-desc">
        <span v-if="rule.note" class="sy-note">{{ rule.note }}</span>
        <span>{{ description }}</span>
        <span v-if="!rule.enabled" class="sy-off-tag">已停用</span>
      </div>
      <div class="sy-chips">
        <span v-for="t in tags" :key="t.text" class="sy-rtag" :class="`sy-chip-${t.tone}`" :title="t.title">{{ t.text }}</span>
        <span v-for="(c, i) in shownChips" :key="i" class="sy-chip" :class="`k-${c.key}`" :title="c.friendly || undefined"><i>{{ c.label }}</i>{{ c.value }}</span>
        <a v-if="hidden > 0" class="sy-more" @click.prevent="expanded = true">还有 {{ hidden }} 项</a>
        <a v-else-if="expanded && chips.length > MAX_CHIPS" class="sy-more" @click.prevent="expanded = false">收起</a>
      </div>
    </div>
    <ArrowRightOutlined class="sy-arrow" aria-hidden="true" />
    <OutboundTag :value="rule.outbound" class="sy-target" />
    <a-dropdown :menu="{ items: menuItems }" :trigger="['click']" placement="bottomRight" @menu-click="onMenu">
      <a-tooltip title="更多操作">
        <a-button type="text" size="small" aria-label="更多操作">
          <template #icon>
            <EllipsisOutlined />
          </template>
        </a-button>
      </a-tooltip>
    </a-dropdown>
  </div>
</template>

<style scoped>
.sy-rule {
  display: grid;
  grid-template-columns: 16px 20px minmax(0, 1fr) 14px auto auto;
  align-items: center;
  gap: 8px;
  padding: 10px 8px 10px 10px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
  transition: border-color .15s ease-out, background-color .15s ease-out;
}
.sy-rule:hover { border-color: var(--sy-line-strong); }
.sy-rule.is-off { opacity: .6; }
.sy-rule.is-matched { border-color: var(--sy-accent); background: var(--sy-accent-soft); }
.sy-rule.is-uncertain { border-color: var(--sy-signal); background: var(--sy-signal-soft); }
.sy-grip { cursor: grab; color: var(--sy-faint); display: flex; opacity: 0; transition: opacity .15s ease-out; }
.sy-rule:hover .sy-grip, .sy-grip:focus-visible { opacity: 1; }
@media (hover: none) { .sy-grip { opacity: 1; } }
.sy-idx { color: var(--sy-faint); font-size: 12px; text-align: center; }
.sy-body { display: grid; gap: 4px; min-width: 0; }
.sy-desc { font-size: 14px; line-height: 22px; color: var(--sy-fg); overflow-wrap: anywhere; }
.sy-note { font-weight: 500; margin-inline-end: 6px; }
.sy-off-tag { margin-inline-start: 6px; font-size: 12px; color: var(--sy-faint); }
.sy-chips { display: flex; flex-wrap: wrap; gap: 4px 6px; min-width: 0; }
.sy-more { font-size: 12px; align-self: center; }
.sy-chip {
  display: inline-flex;
  align-items: baseline;
  gap: 5px;
  padding: 0 6px;
  border-radius: var(--sy-radius-sm);
  background: var(--sy-sunken);
  font-family: var(--sy-font-mono);
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-muted);
  word-break: break-all;
}
.sy-chip i { font-style: normal; font-family: var(--sy-font-body); color: var(--sy-faint); }
.sy-chip.k-geosite i, .sy-chip.k-geoip i { color: var(--sy-signal); }
.sy-rtag {
  display: inline-flex;
  align-items: center;
  padding: 0 6px;
  border-radius: var(--sy-radius-sm);
  font-size: 12px;
  line-height: 18px;
  white-space: nowrap;
}
.sy-arrow { color: var(--sy-faint); font-size: 12px; }
.sy-target { max-width: 180px; }

@media (max-width: 640px) {
  .sy-rule { grid-template-columns: 16px 20px minmax(0, 1fr) auto; }
  .sy-arrow { display: none; }
  .sy-target { grid-column: 3; grid-row: 2; justify-self: start; }
}
</style>
