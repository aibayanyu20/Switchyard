<script setup lang="ts">
import type { Rule } from '@/api/types'
import type { ExitTone } from '@/utils/ruleExit'
import { ArrowRightOutlined } from '@antdv-next/icons'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { describeCondition } from '@/utils/rules'

/**
 * v0.18 one inherited global rule on the 规则方案 page (read-only): its place in the order,
 * what it matches, where it sends traffic, and 「本方案使用」. `compact` hides the target
 * (按分组 view: the card is the target).
 */
withDefaults(defineProps<{
  rule: Rule
  /** shown number (position in the 按顺序 view) */
  n: number
  targetLabel: string
  tone: ExitTone
  /** this profile uses it (not in excludeGlobal) */
  used: boolean
  stage: 'pre' | 'post'
  flash?: boolean
  compact?: boolean
}>(), { flash: false, compact: false })
const emit = defineEmits<{ 'update:used': [v: boolean] }>()
const ruleSets = useRuleSetsStore()
</script>

<template>
  <div class="sy-grr" :class="{ 'is-off': !rule.enabled || !used, 'is-flash': flash, 'is-compact': compact }">
    <span class="mono sy-grr-n">{{ n }}</span>
    <span class="sy-grr-text text-body-sm">
      <span class="sy-grr-tag">{{ stage === 'pre' ? '前置全局' : '全局' }}</span>
      <span v-if="rule.note" class="font-500 mr-1.5">{{ rule.note }}</span>
      <span class="text-sy-muted">{{ describeCondition(rule.match, ruleSets.label) }}</span>
      <span v-if="!rule.enabled" class="text-caption text-sy-faint ml-1.5">（已在分流规则页关闭）</span>
      <span v-else-if="!used" class="text-caption text-sy-faint ml-1.5">（本方案跳过）</span>
    </span>
    <template v-if="!compact">
      <ArrowRightOutlined class="sy-grr-arrow" aria-hidden="true" />
      <span class="sy-grr-target" :class="`sy-grr-${tone}`" :title="targetLabel">{{ targetLabel }}</span>
    </template>
    <label class="sy-grr-use">
      <a-switch :checked="used" size="small" :aria-label="`本方案使用第 ${n} 条（全局规则）`" @change="(v: unknown) => emit('update:used', !!v)" />
      <span>本方案使用</span>
    </label>
  </div>
</template>

<style scoped>
.sy-grr {
  display: grid;
  grid-template-columns: 20px minmax(0, 1fr) 14px auto auto;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border: 1px dashed var(--sy-line-strong);
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
}
.sy-grr.is-compact { grid-template-columns: 20px minmax(0, 1fr) auto; }
.sy-grr.is-off { opacity: .55; }
.sy-grr.is-flash { opacity: 1; border-style: solid; border-color: var(--sy-warn); box-shadow: 0 0 0 2px var(--sy-warn-soft); }
.sy-grr-n { color: var(--sy-faint); font-size: 12px; text-align: center; }
.sy-grr-text { min-width: 0; overflow-wrap: anywhere; }
.sy-grr-tag {
  display: inline-block;
  margin-inline-end: 6px;
  padding: 0 6px;
  border-radius: var(--sy-radius-sm);
  background: var(--sy-surface);
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-faint);
}
.sy-grr-arrow { color: var(--sy-faint); font-size: 12px; }
.sy-grr-target {
  max-width: 180px;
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
.sy-grr-ok { background: var(--sy-surface); color: var(--sy-muted); }
.sy-grr-bad { background: var(--sy-bad-soft); color: var(--sy-bad); }
.sy-grr-use {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: var(--sy-muted);
  cursor: pointer;
  white-space: nowrap;
}
@media (max-width: 640px) {
  .sy-grr, .sy-grr.is-compact { grid-template-columns: 20px minmax(0, 1fr) auto; }
  .sy-grr-arrow { display: none; }
  .sy-grr-target { grid-column: 2; grid-row: 2; justify-self: start; }
  .sy-grr-use { grid-column: 3; grid-row: 1; }
  .sy-grr-use span { display: none; }
}
</style>
