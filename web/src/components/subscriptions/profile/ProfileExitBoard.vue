<script setup lang="ts">
import type { Rule } from '@/api/types'
import type { RowAction } from '@/components/rules/RuleListRow.vue'
import type { RuleItem } from '@/utils/ruleItems'
import type { RuleWip } from '@/utils/ruleExit'
import type { CondGroup } from '@/utils/ruleTree'
import { EditOutlined, PlusOutlined } from '@antdv-next/icons'
import RuleInlineEditor from '@/components/rules/RuleInlineEditor.vue'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { describeCondition } from '@/utils/rules'
import GlobalRuleRow from './GlobalRuleRow.vue'

export interface BoardRow {
  /** position in the 按顺序 view */
  n: number
  layer: 'pre' | 'profile' | 'post'
  /** profile rules */
  item?: RuleItem
  /** global rules */
  rule?: Rule
  used?: boolean
}
export interface BoardCardView {
  key: string
  title: string
  tag: string
  summary: string
  tone: 'ok' | 'bad' | 'accent'
  isFinal: boolean
  /** custom group id (编辑分组) */
  groupId?: number
  rows: BoardRow[]
}

/**
 * v0.18 规则方案 「按分组」 view: one card per exit with the rules that go there (this
 * profile's own, plus inherited global ones greyed). Numbers are the real order. A profile
 * rule opens the same inline editor as in 按顺序.
 */
withDefaults(defineProps<{
  cards: readonly BoardCardView[]
  expandedUid: number | null
  flashUid?: number | null
  submitted?: boolean
}>(), { flashUid: null, submitted: false })
const emit = defineEmits<{
  toggle: [uid: number]
  change: [uid: number, rule: Rule | null, tree: CondGroup, problems: string[], wip: RuleWip]
  collapse: [uid: number]
  action: [uid: number, key: RowAction]
  add: [target: string]
  editGroup: [id: number]
  setUsed: [ruleId: number, used: boolean]
}>()
const ruleSets = useRuleSetsStore()

function onKey(e: KeyboardEvent, uid: number) {
  if (e.target !== e.currentTarget)
    return
  if (e.key === 'Enter' || e.key === ' ') {
    e.preventDefault()
    emit('toggle', uid)
  }
}
</script>

<template>
  <div class="sy-xb">
    <section v-for="c in cards" :key="c.key" class="sy-xb-card" :class="[`sy-xb-${c.tone}`, { 'is-wide': c.rows.some(r => r.item && r.item.uid === expandedUid) }]">
      <header class="sy-xb-head">
        <div class="sy-xb-title">
          <span class="font-500">{{ c.title }}</span>
          <span class="sy-chip" :class="c.groupId ? 'sy-chip-accent' : ''">{{ c.tag }}</span>
          <span v-if="c.isFinal" class="sy-chip sy-chip-ok">最后兜底也走这里</span>
          <a-button v-if="c.groupId" type="link" size="small" class="sy-xb-edit" @click="emit('editGroup', c.groupId)">
            <template #icon>
              <EditOutlined />
            </template>
            编辑分组
          </a-button>
        </div>
        <div v-if="c.summary" class="text-caption text-sy-faint sy-xb-sum">
          {{ c.summary }}
        </div>
      </header>

      <div class="sy-xb-rows">
        <div v-if="!c.rows.length" class="text-caption text-sy-faint sy-xb-empty">
          还没有规则走这里
        </div>
        <!-- stable keys: renumbering (接上全局规则, a rule added above) must not remount an open editor -->
        <template v-for="r in c.rows" :key="r.item ? `u-${r.item.uid}` : `${r.layer}-${r.rule?.id ?? r.n}`">
          <GlobalRuleRow
            v-if="r.rule"
            :rule="r.rule"
            :n="r.n"
            :stage="r.layer === 'pre' ? 'pre' : 'post'"
            target-label=""
            tone="accent"
            :used="r.used !== false"
            compact
            @update:used="v => emit('setUsed', r.rule!.id, v)"
          />
          <div v-else-if="r.item" class="sy-xb-item" :class="{ 'is-flash': flashUid === r.item.uid }" :data-uid="r.item.uid">
            <div
              class="sy-xb-rule"
              :class="{ 'is-open': expandedUid === r.item.uid, 'is-off': !r.item.rule.enabled, 'is-invalid': r.item.problems.length || r.item.serverProblems.length }"
              role="button"
              tabindex="0"
              :aria-expanded="expandedUid === r.item.uid"
              :aria-label="`第 ${r.n} 条规则，${expandedUid === r.item.uid ? '点击收起' : '点击编辑'}`"
              @click="emit('toggle', r.item.uid)"
              @keydown="e => onKey(e, r.item!.uid)"
            >
              <span class="mono sy-xb-n">{{ r.n }}</span>
              <span class="sy-xb-text text-body-sm">
                <span v-if="r.item.rule.note" class="font-500 mr-1.5">{{ r.item.rule.note }}</span>
                <span :class="Object.keys(r.item.rule.match ?? {}).length ? 'text-sy-muted' : 'text-sy-faint'">{{ Object.keys(r.item.rule.match ?? {}).length ? describeCondition(r.item.rule.match, ruleSets.label) : '新规则：还没有填条件' }}</span>
                <span v-if="!r.item.rule.enabled" class="text-caption text-sy-faint ml-1.5">已停用</span>
                <span v-if="r.item.problems.length" class="sy-chip sy-chip-bad ml-1.5">未填完</span>
                <span v-else-if="r.item.serverProblems.length" class="sy-chip sy-chip-bad ml-1.5">保存未通过</span>
              </span>
            </div>
            <RuleInlineEditor
              v-if="expandedUid === r.item.uid"
              :item="r.item"
              scope="global"
              :submitted="submitted"
              @change="(rule, t, p, w) => emit('change', r.item!.uid, rule, t, p, w)"
              @collapse="emit('collapse', r.item!.uid)"
              @remove="emit('action', r.item!.uid, 'remove')"
              @duplicate="emit('action', r.item!.uid, 'duplicate')"
            />
          </div>
        </template>
      </div>

      <div class="sy-xb-foot">
        <a-button type="dashed" size="small" block @click="emit('add', c.key)">
          <template #icon>
            <PlusOutlined />
          </template>
          加一条到这里
        </a-button>
      </div>
    </section>
  </div>
</template>

<style scoped>
.sy-xb {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 340px), 1fr));
  gap: 12px;
  align-items: start;
}
.sy-xb-card {
  display: grid;
  gap: 10px;
  min-width: 0;
  padding: 12px;
  border: 1px solid var(--sy-line);
  border-top: 3px solid var(--sy-accent);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-surface);
}
.sy-xb-card.is-wide { grid-column: 1 / -1; }
.sy-xb-ok { border-top-color: var(--sy-line-strong); }
.sy-xb-bad { border-top-color: var(--sy-bad); }
.sy-xb-head { display: grid; gap: 2px; min-width: 0; }
.sy-xb-title { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; min-width: 0; }
.sy-xb-edit { margin-inline-start: auto; padding-inline: 0; }
.sy-xb-sum { overflow-wrap: anywhere; }
.sy-xb-rows { display: grid; gap: 6px; min-width: 0; }
.sy-xb-empty { padding: 8px 0; }
.sy-xb-item { min-width: 0; border-radius: var(--sy-radius-md); }
.sy-xb-rule {
  display: grid;
  grid-template-columns: 20px minmax(0, 1fr);
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
  cursor: pointer;
}
.sy-xb-rule:hover { border-color: var(--sy-line-strong); }
.sy-xb-rule:focus-visible { outline: 2px solid var(--sy-accent); outline-offset: 2px; }
.sy-xb-rule.is-open { border-color: var(--sy-accent); border-bottom-left-radius: 0; border-bottom-right-radius: 0; }
.sy-xb-rule.is-invalid:not(.is-open) { border-color: var(--sy-bad); }
.sy-xb-rule.is-off { opacity: .6; }
.sy-xb-item.is-flash .sy-xb-rule { border-color: var(--sy-warn); box-shadow: 0 0 0 2px var(--sy-warn-soft); }
.sy-xb-n { color: var(--sy-faint); font-size: 12px; text-align: center; }
.sy-xb-text { min-width: 0; overflow-wrap: anywhere; }
</style>
