<script setup lang="ts">
import type { RuleCheckFinding, RuleCheckRef } from '@/api/types'
import { CheckCircleOutlined, ExclamationCircleOutlined, InfoCircleOutlined, ReloadOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useNodesStore } from '@/stores/nodes'
import { findingText, sortFindings } from '@/utils/ruleCheck'

/**
 * 规则体检 (v0.11): rules that never (or only partly) apply because an
 * earlier rule takes the same traffic. Shared by 分流规则, 设备 and 订阅方案.
 * The system only points things out; the user decides (jump / reorder).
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
const sorted = computed(() => sortFindings(props.findings ?? []))
const warnCount = computed(() => sorted.value.filter(f => !f.sameOutcome).length)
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
        {{ warnCount ? `${warnCount} 条会改变走向（实际按前面的规则走）` : '没有会改变走向的问题' }}{{ sorted.length > warnCount ? `，${sorted.length - warnCount} 条只是重复` : '' }}
      </div>
      <div v-for="f in sorted" :key="`${f.rule.effective}:${f.kind}`" class="rc-item" :class="f.sameOutcome ? 'is-info' : 'is-warn'">
        <component :is="f.sameOutcome ? InfoCircleOutlined : ExclamationCircleOutlined" class="rc-icon" />
        <div class="min-w-0 grid gap-0.5">
          <div class="text-body-sm font-500 sy-break">
            {{ findingText(f, label).title }}
          </div>
          <div class="text-caption text-sy-muted sy-break">
            {{ findingText(f, label).detail }}
          </div>
          <div class="text-caption sy-row flex-wrap gap-x-3 gap-y-1">
            <span class="text-sy-faint">{{ findingText(f, label).hint }}</span>
            <a role="button" tabindex="0" @click="emit('jump', f.rule)" @keydown.enter.prevent="emit('jump', f.rule)">看这条</a>
            <a v-for="b in f.by" :key="b.effective" role="button" tabindex="0" @click="emit('jump', b)" @keydown.enter.prevent="emit('jump', b)">看{{ b.label }}</a>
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
.is-warn .rc-icon { color: var(--sy-warn); }
.is-info .rc-icon { color: var(--sy-muted); }
</style>
