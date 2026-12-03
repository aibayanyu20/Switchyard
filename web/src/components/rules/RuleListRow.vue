<script lang="ts">
export type RowAction = 'edit' | 'duplicate' | 'up' | 'down' | 'stage' | 'toggle' | 'remove'
</script>

<script setup lang="ts">
import type { Rule } from '@/api/types'
import { ArrowRightOutlined, DownOutlined, EllipsisOutlined, HolderOutlined, UpOutlined } from '@antdv-next/icons'
import { computed, ref } from 'vue'
import FailoverTags from '@/components/common/FailoverTags.vue'
import OutboundTag from '@/components/common/OutboundTag.vue'
import { useNodesStore } from '@/stores/nodes'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { useExitAdapter } from '@/utils/ruleExit'
import { ruleSetNames, usesSniff } from '@/utils/ruleTree'
import { describeRule, geoipName, geositeName, ruleChips } from '@/utils/rules'

/**
 * v0.16 one collapsed rule of the page rules editor. Clicking the row (or Enter on it)
 * opens the inline editor right below; the ⋯ menu has the other row actions.
 */

const props = withDefaults(defineProps<{
  rule: Rule
  index: number
  mark?: 'matched' | 'uncertain' | null
  /** show the drag handle (only with ≥ 2 rules) */
  draggable?: boolean
  expanded?: boolean
  /** still has problems (unfinished draft / server problem) */
  invalid?: boolean
  /** the server rejected this rule on the last save */
  serverError?: boolean
  /** a rule added in this session that never became valid */
  isNew?: boolean
  /** global: 「移到前置」 / 「移到后置」 */
  stageLabel?: string
  canUp?: boolean
  canDown?: boolean
}>(), { mark: null, draggable: true, expanded: false, invalid: false, serverError: false, isNew: false, stageLabel: undefined, canUp: true, canDown: true })
const emit = defineEmits<{ toggle: [], action: [key: RowAction] }>()

const nodesStore = useNodesStore()
const ruleSetsStore = useRuleSetsStore()
/** v0.18: null = OutboundRef exits (device / node / global); the 规则方案 page provides its own */
const exit = useExitAdapter()
/** shown number (an adapter may offset it by the rows above this list) */
const num = computed(() => props.index + 1 + (exit?.offset ?? 0))
if (ruleSetNames(props.rule.match).length)
  void ruleSetsStore.ensure()

const chips = computed(() => ruleChips(props.rule.match).map(c => ({
  ...c,
  // a rule set reads by its display name, the name rules store is in the tooltip
  value: c.key === 'ruleSet' ? ruleSetsStore.label(c.value) : c.value,
  friendly: c.key === 'ruleSet' ? c.value : c.key === 'geosite' ? geositeName(c.value) : c.key === 'geoip' ? geoipName(c.value) : '',
})))
const MAX_CHIPS = 8
const showAll = ref(false)
const shownChips = computed(() => showAll.value ? chips.value : chips.value.slice(0, MAX_CHIPS))
const hidden = computed(() => chips.value.length - shownChips.value.length)
const hasCondition = computed(() => Object.keys(props.rule.match ?? {}).length > 0)
// 备用节点 show as their own tag, not in the sentence
const description = computed(() => hasCondition.value
  ? exit ? exit.describe(props.rule.match, props.rule.outbound) : describeRule({ match: props.rule.match, outbound: props.rule.outbound }, nodesStore.label, ruleSetsStore.label)
  : '新规则：还没有填条件')
const tags = computed(() => {
  const m = props.rule.match
  const out: Array<{ text: string, tone: string, title?: string }> = []
  if (props.invalid)
    out.push({ text: '未填完', tone: 'bad', title: '这条规则还有问题，展开后修改' })
  if (props.serverError)
    out.push({ text: '保存未通过', tone: 'bad', title: '上次保存时服务器指出这条有问题，展开查看' })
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
  { key: 'edit', label: props.expanded ? '收起' : '编辑' },
  { key: 'duplicate', label: '复制一条' },
  { key: 'up', label: '上移', disabled: !props.canUp },
  { key: 'down', label: '下移', disabled: !props.canDown },
  ...(props.stageLabel ? [{ key: 'stage', label: props.stageLabel }] : []),
  { key: 'toggle', label: props.rule.enabled ? '停用' : '启用' },
  { type: 'divider' as const },
  { key: 'remove', label: '删除', danger: true },
])
function onMenu(e: { key: string | number }) {
  emit('action', e.key as RowAction)
}
function onKey(e: KeyboardEvent) {
  if (e.target !== e.currentTarget)
    return
  if (e.key === 'Enter' || e.key === ' ') {
    e.preventDefault()
    emit('toggle')
  }
}
</script>

<template>
  <div
    class="sy-rule"
    :class="{ 'is-off': !rule.enabled, 'is-matched': mark === 'matched', 'is-uncertain': mark === 'uncertain', 'is-open': expanded, 'is-invalid': invalid || serverError, 'no-drag': !draggable }"
  >
    <span v-if="draggable" class="sy-grip" aria-label="拖动排序" title="拖动排序"><HolderOutlined /></span>
    <span v-else />
    <span class="mono sy-idx">{{ num }}</span>
    <div
      class="sy-body"
      role="button"
      tabindex="0"
      :aria-expanded="expanded"
      :aria-label="`第 ${num} 条规则，${expanded ? '点击收起' : '点击编辑'}`"
      @click="emit('toggle')"
      @keydown="onKey"
    >
      <div class="sy-desc">
        <span v-if="rule.note" class="sy-note">{{ rule.note }}</span>
        <span :class="{ 'color-ant-text-tertiary': !hasCondition }">{{ description }}</span>
        <span v-if="!rule.enabled" class="sy-off-tag">已停用</span>
      </div>
      <div v-if="tags.length || chips.length || rule.backups?.length" class="sy-chips">
        <span v-for="t in tags" :key="t.text" class="sy-rtag" :class="`sy-chip-${t.tone}`" :title="t.title">{{ t.text }}</span>
        <FailoverTags v-if="!exit && rule.backups?.length" :primary="rule.outbound" :backups="rule.backups" />
        <span v-for="(c, i) in shownChips" :key="i" class="sy-chip" :class="`k-${c.key}`" :title="c.friendly || undefined"><i>{{ c.label }}</i>{{ c.value }}</span>
        <a v-if="hidden > 0" class="sy-more" @click.prevent.stop="showAll = true">还有 {{ hidden }} 项</a>
        <a v-else-if="showAll && chips.length > MAX_CHIPS" class="sy-more" @click.prevent.stop="showAll = false">收起</a>
      </div>
    </div>
    <ArrowRightOutlined class="sy-arrow" aria-hidden="true" />
    <span v-if="exit" class="sy-target sy-xtag" :class="`sy-xtag-${exit.tone(rule.outbound)}`" :title="exit.label(rule.outbound)">{{ exit.label(rule.outbound) }}</span>
    <OutboundTag v-else :value="rule.outbound" class="sy-target" />
    <span class="sy-acts">
      <a-tooltip :title="expanded ? '收起' : '编辑'">
        <a-button type="text" size="small" :aria-label="expanded ? '收起' : '编辑'" @click="emit('toggle')">
          <template #icon>
            <UpOutlined v-if="expanded" />
            <DownOutlined v-else />
          </template>
        </a-button>
      </a-tooltip>
      <a-dropdown :menu="{ items: menuItems }" :trigger="['click']" placement="bottomRight" @menu-click="onMenu">
        <a-tooltip title="更多操作">
          <a-button type="text" size="small" aria-label="更多操作">
            <template #icon>
              <EllipsisOutlined />
            </template>
          </a-button>
        </a-tooltip>
      </a-dropdown>
    </span>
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
.sy-rule.is-open {
  border-color: var(--sy-accent);
  border-bottom-left-radius: 0;
  border-bottom-right-radius: 0;
}
.sy-rule.is-invalid:not(.is-open) { border-color: var(--sy-bad); }
.sy-rule.is-off { opacity: .6; }
.sy-rule.is-off.is-open { opacity: 1; }
.sy-rule.is-matched { border-color: var(--sy-accent); background: var(--sy-accent-soft); }
.sy-rule.is-uncertain { border-color: var(--sy-signal); background: var(--sy-signal-soft); }
.sy-grip { cursor: grab; color: var(--sy-faint); display: flex; opacity: 0; transition: opacity .15s ease-out; }
.sy-rule:hover .sy-grip, .sy-grip:focus-visible { opacity: 1; }
@media (hover: none) { .sy-grip { opacity: 1; } }
.sy-idx { color: var(--sy-faint); font-size: 12px; text-align: center; }
.sy-body { display: grid; gap: 4px; min-width: 0; cursor: pointer; border-radius: var(--sy-radius-sm); }
.sy-body:focus-visible { outline: 2px solid var(--sy-accent); outline-offset: 2px; }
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
/* v0.18 adapter exits (规则方案): same chip as OutboundTag */
.sy-xtag {
  display: inline-flex;
  align-items: center;
  padding: 1px 8px;
  border-radius: var(--sy-radius-sm);
  font-size: 13px;
  line-height: 20px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  background: var(--sy-accent-soft);
  color: var(--sy-accent);
}
.sy-xtag-ok { background: var(--sy-sunken); color: var(--sy-muted); }
.sy-xtag-bad { background: var(--sy-bad-soft); color: var(--sy-bad); }
.sy-acts { display: inline-flex; align-items: center; }

@media (max-width: 640px) {
  .sy-rule { grid-template-columns: 16px 20px minmax(0, 1fr) auto; }
  .sy-arrow { display: none; }
  .sy-target { grid-column: 3; grid-row: 2; justify-self: start; }
  .sy-acts { grid-column: 4; grid-row: 1; }
}
</style>
