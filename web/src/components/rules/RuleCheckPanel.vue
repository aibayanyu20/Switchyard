<script setup lang="ts">
import type { RuleCheckFinding, RuleCheckRef } from '@/api/types'
import { CheckCircleOutlined, CloseCircleOutlined, ExclamationCircleOutlined, InfoCircleOutlined, ReloadOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useNodesStore } from '@/stores/nodes'
import { hasRule } from '@/utils/configCheck'
import { findingText, sortFindings } from '@/utils/ruleCheck'

/**
 * 规则体检 (v0.11): rules that never (or only partly) apply because an
 * earlier rule takes the same traffic. Shared by 分流规则, 设备 and 订阅方案.
 * The system only points things out; the user decides (jump / reorder).
 * v0.19: findings may carry severity (danger red / warn orange / info grey) and
 * server wording (title / detail / fix); older findings keep the local wording.
 */
const props = defineProps<{
  findings: RuleCheckFinding[] | null
  loading?: boolean
  error?: string
  /** label for an outbound / target key (default: node labels) */
  outLabel?: (key: string) => string
  description?: string
}>()
const emit = defineEmits<{ refresh: [], jump: [ref: RuleCheckRef] }>()

const nodesStore = useNodesStore()
void nodesStore.ensure()
const label = (k: string) => props.outLabel ? props.outLabel(k) : nodesStore.label(k)
const sorted = computed(() => sortFindings(props.findings ?? []).map(f => ({ f, t: findingText(f, label) })))
const counts = computed(() => {
  const c = { danger: 0, warn: 0, info: 0 }
  for (const { t } of sorted.value)
    c[t.tone]++
  return c
})
const summary = computed(() => {
  const { danger, warn, info } = counts.value
  const bad = [danger ? `${danger} 条会让流量失败或泄露` : '', warn ? `${warn} 条会改变走向` : ''].filter(Boolean).join('，')
  return `${bad || '没有会改变走向的问题'}${info ? `，${info} 条只是提示` : ''}`
})
const ICON = { danger: CloseCircleOutlined, warn: ExclamationCircleOutlined, info: InfoCircleOutlined }
</script>

<template>
  <SectionCard title="规则体检" :description="description ?? '找出被前面规则挡住、永远不会生效的规则。只做提示，怎么改由你决定。'">
    <template #extra>
      <a-button size="small" :loading="loading" aria-label="重新检查" @click="emit('refresh')">
        <template #icon>
          <ReloadOutlined />
        </template>
      </a-button>
    </template>
    <a-alert v-if="error" type="error" show-icon :title="error" />
    <a-skeleton v-else-if="loading && !findings" active :paragraph="{ rows: 2 }" />
    <div v-else-if="findings && !sorted.length" class="sy-row text-body-sm text-sy-ok gap-2">
      <CheckCircleOutlined /> 没有发现重复或被挡住的规则
    </div>
    <div v-else-if="findings" class="grid gap-2">
      <div class="text-caption text-sy-muted">
        {{ summary }}
      </div>
      <div v-for="({ f, t }, i) in sorted" :key="f.id ?? `${f.rule.effective}:${f.kind}:${i}`" class="rc-item" :class="`is-${t.tone}`">
        <component :is="ICON[t.tone]" class="rc-icon" />
        <div class="min-w-0 grid gap-0.5">
          <div class="text-body-sm font-500 sy-break">
            {{ t.title }}
          </div>
          <div v-if="t.detail" class="text-caption text-sy-muted sy-break">
            {{ t.detail }}
          </div>
          <div class="text-caption sy-row flex-wrap gap-x-3 gap-y-1">
            <span v-if="t.hint" class="text-sy-faint">{{ f.title ? `怎么修：${t.hint}` : t.hint }}</span>
            <a v-if="hasRule(f.rule)" role="button" tabindex="0" @click="emit('jump', f.rule)" @keydown.enter.prevent="emit('jump', f.rule)">看这条</a>
            <template v-for="b in f.by" :key="`${b.layer}:${b.index}:${b.effective}`">
              <a v-if="hasRule(b)" role="button" tabindex="0" @click="emit('jump', b)" @keydown.enter.prevent="emit('jump', b)">看{{ b.label }}</a>
            </template>
          </div>
        </div>
      </div>
    </div>
  </SectionCard>
</template>

<style scoped>
.rc-item {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  gap: 8px;
  padding: 8px 10px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
}
.rc-item.is-warn { border-color: var(--sy-warn-soft); background: color-mix(in srgb, var(--sy-warn-soft) 40%, var(--sy-surface)); }
.rc-icon { margin-top: 3px; }
.rc-item.is-danger { border-color: var(--sy-bad-soft); background: color-mix(in srgb, var(--sy-bad-soft) 40%, var(--sy-surface)); }
.is-danger .rc-icon { color: var(--sy-bad); }
.is-warn .rc-icon { color: var(--sy-warn); }
.is-info .rc-icon { color: var(--sy-muted); }
</style>
