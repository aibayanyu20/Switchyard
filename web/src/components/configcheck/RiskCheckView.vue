<script setup lang="ts">
import type { Finding, FindingCategory } from '@/api/types'
import { CheckCircleOutlined, ReloadOutlined } from '@antdv-next/icons'
import { computed, onMounted, ref, watch } from 'vue'
import RiskFindingItem from '@/components/configcheck/RiskFindingItem.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import ListSkeleton from '@/components/ui/ListSkeleton.vue'
import { useConfigCheckStore } from '@/stores/configCheck'
import {
  applyInput,
  categoryOptions,
  CHECKED_TEXT,
  filterFindings,
  graphRule,
  graphSubject,
  groupBySeverity,
  SEVERITY_HINT,
  SEVERITY_LABEL,
  SEVERITY_ORDER,
  settingConfirm,
  subjectOptions,
} from '@/utils/configCheck'
import { confirm, feedback } from '@/utils/feedback'
import { formatTime } from '@/utils/format'

/**
 * v0.19 风险检查 (配置拓扑 page, tab 风险检查): every finding of GET /api/config-check,
 * grouped by severity, filterable by category and subject. 在规则走向里看 is emitted so the
 * page switches its tab (`?tab=` / `?subject=device:3` / rule = 1-based effective position).
 */
withDefaults(defineProps<{
  /** hide 在规则走向里看 (when the page has no 规则走向 tab) */
  noGraph?: boolean
}>(), { noGraph: false })
const emit = defineEmits<{
  graph: [target: { subject: string, rule: number | null, findingId: string }]
}>()

const store = useConfigCheckStore()
onMounted(() => void store.load())

const category = ref<FindingCategory | ''>('')
const subject = ref('')
const all = computed(() => store.findings)
const categories = computed(() => categoryOptions(filterFindings(all.value, { subject: subject.value })))
const subjects = computed(() => subjectOptions(filterFindings(all.value, { category: category.value })))
// a filter whose last finding went away (fixed / re-checked) falls back to 全部
watch(categories, (opts) => {
  if (category.value && !opts.some(o => o.value === category.value))
    category.value = ''
})
watch(subjects, (opts) => {
  if (subject.value && !opts.some(o => o.value === subject.value))
    subject.value = ''
})
const shown = computed(() => filterFindings(all.value, { category: category.value, subject: subject.value }))
const groups = computed(() => groupBySeverity(shown.value))
const filtered = computed(() => !!category.value || !!subject.value)

const TONE = { danger: 'bad', warn: 'warn', info: 'neutral' } as const

const applying = ref('')
async function onApply(f: Finding) {
  const input = applyInput(f)
  if (!input || f.action?.type !== 'setting')
    return
  const c = settingConfirm(f.action.key, f.action.label)
  if (!await confirm({ title: c.title, content: c.content, okText: c.okText }))
    return
  applying.value = f.id
  try {
    await store.apply(input)
    feedback.message.success('已开启，检查结果已更新')
  }
  catch {
    // the global error notification explains why
  }
  finally {
    applying.value = ''
  }
}

function onGraph(f: Finding) {
  const s = graphSubject(f.scope)
  if (s)
    emit('graph', { subject: s, rule: graphRule(f), findingId: f.id })
}
</script>

<template>
  <div class="grid gap-4">
    <!-- summary row -->
    <div class="rk-summary">
      <div v-for="s in SEVERITY_ORDER" :key="s" class="rk-stat" :class="`sy-tone-${TONE[s]}`">
        <span class="rk-stat-num">{{ store.data ? store.summary[s] : '–' }}</span>
        <span class="text-caption text-sy-muted">{{ SEVERITY_LABEL[s] }}</span>
      </div>
      <div class="rk-summary-side">
        <span v-if="store.data?.checkedAt" class="text-caption text-sy-faint">检查于 {{ formatTime(store.data.checkedAt) }}</span>
        <a-button size="small" :loading="store.loading" @click="store.load()">
          <template #icon>
            <ReloadOutlined />
          </template>
          重新检查
        </a-button>
      </div>
    </div>

    <a-alert v-if="store.error" type="error" show-icon :title="store.error" />
    <ListSkeleton v-if="!store.data && store.loading" :rows="3" variant="row" />
    <EmptyState
      v-else-if="store.data && !all.length"
      :icon="CheckCircleOutlined"
      tone="ok"
      title="没发现问题"
      :description="CHECKED_TEXT"
      framed
    />
    <template v-else-if="store.data">
      <!-- filters -->
      <div class="grid gap-2">
        <div class="rk-chips" role="group" aria-label="按类型筛选">
          <span class="text-caption text-sy-faint rk-chips-label">类型</span>
          <button type="button" class="rk-chip" :aria-pressed="!category" @click="category = ''">
            全部
          </button>
          <button v-for="o in categories" :key="o.value" type="button" class="rk-chip" :aria-pressed="category === o.value" @click="category = category === o.value ? '' : o.value">
            {{ o.label }} <span class="rk-chip-n">{{ o.count }}</span>
          </button>
        </div>
        <div v-if="subjects.length > 1 || subject" class="rk-chips" role="group" aria-label="按对象筛选">
          <span class="text-caption text-sy-faint rk-chips-label">对象</span>
          <button type="button" class="rk-chip" :aria-pressed="!subject" @click="subject = ''">
            全部
          </button>
          <button v-for="o in subjects" :key="o.value" type="button" class="rk-chip" :aria-pressed="subject === o.value" @click="subject = subject === o.value ? '' : o.value">
            {{ o.label }} <span class="rk-chip-n">{{ o.count }}</span>
          </button>
        </div>
      </div>

      <div v-if="filtered && !shown.length" class="text-body-sm text-sy-muted">
        这个筛选下没有问题。
        <a role="button" tabindex="0" @click="category = ''; subject = ''" @keydown.enter.prevent="category = ''; subject = ''">看全部</a>
      </div>

      <!-- list grouped by severity -->
      <section v-for="g in groups" :key="g.severity" class="grid gap-2" :aria-label="SEVERITY_LABEL[g.severity]">
        <header class="sy-row flex-wrap gap-x-2">
          <span class="sy-chip" :class="g.severity === 'danger' ? 'sy-chip-bad' : g.severity === 'warn' ? 'sy-chip-warn' : ''">{{ SEVERITY_LABEL[g.severity] }} {{ g.items.length }}</span>
          <span class="text-caption text-sy-faint">{{ SEVERITY_HINT[g.severity] }}</span>
        </header>
        <RiskFindingItem
          v-for="f in g.items"
          :key="f.id"
          :finding="f"
          :applying="applying === f.id"
          :no-graph="noGraph"
          @apply="onApply"
          @graph="onGraph"
        />
      </section>
    </template>
  </div>
</template>

<style scoped>
.rk-summary {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.rk-stat {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  min-width: 88px;
  padding: 8px 12px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
}
.rk-stat-num {
  font-size: 20px;
  font-weight: 600;
  line-height: 1.2;
  color: var(--tone);
  font-variant-numeric: tabular-nums;
}
.rk-summary-side {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-left: auto;
}
.rk-chips {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}
.rk-chips-label { min-width: 28px; }
.rk-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  max-width: 100%;
  padding: 2px 10px;
  border: 1px solid var(--sy-line);
  border-radius: 999px;
  background: var(--sy-surface);
  color: var(--sy-fg);
  font: inherit;
  font-size: 12px;
  line-height: 20px;
  cursor: pointer;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.rk-chip:hover { border-color: var(--sy-accent); }
.rk-chip:focus-visible { outline: 2px solid var(--sy-accent); outline-offset: 1px; }
.rk-chip[aria-pressed='true'] {
  border-color: var(--sy-accent);
  background: var(--sy-accent-soft);
  color: var(--sy-accent);
}
.rk-chip-n { color: var(--sy-faint); font-variant-numeric: tabular-nums; }
.rk-chip[aria-pressed='true'] .rk-chip-n { color: inherit; }
</style>
