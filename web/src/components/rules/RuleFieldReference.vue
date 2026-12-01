<script setup lang="ts">
import type { CodeLang, FieldDoc, RuleScope } from '@/utils/ruleDocs'
import { computed } from 'vue'
import { FIELD_DOCS, fieldExample, GROUP_TITLES, LIMITS_DOC, SCOPE_NAME } from '@/utils/ruleDocs'

/**
 * v0.16 「字段说明」: every field of a rule document with its meaning, allowed values,
 * default and an example in the current language. Same text as the editor hover
 * (utils/ruleDocs.ts), so the two never drift.
 */
const props = withDefaults(defineProps<{
  lang: CodeLang
  scope: RuleScope
  query?: string
}>(), { query: '' })
const emit = defineEmits<{ example: [id: string] }>()

const groups = computed(() => {
  const q = props.query.trim().toLowerCase()
  const hit = (d: FieldDoc) => !q || [d.key, d.title, d.summary, d.detail, d.type].join(' ').toLowerCase().includes(q)
  const list = FIELD_DOCS.filter(d => (!d.scopes || d.scopes.includes(props.scope)) && hit(d))
  return (Object.keys(GROUP_TITLES) as FieldDoc['group'][])
    .map(g => ({ g, title: GROUP_TITLES[g], items: list.filter(d => d.group === g) }))
    .filter(x => x.items.length)
})
const valueText = (v: string | number | boolean) => (v === '' ? '（不写）' : String(v))
</script>

<template>
  <div class="sy-rfr">
    <div v-if="!groups.length" class="text-body-sm color-ant-text-tertiary">
      没有找到相关字段
    </div>
    <section v-for="grp in groups" :key="grp.g" class="sy-rfr-group">
      <div class="sy-rfr-gtitle text-caption">
        {{ grp.title }}
      </div>
      <details v-for="d in grp.items" :key="d.key" class="sy-rfr-item" :open="!!query.trim()">
        <summary>
          <code class="mono sy-rfr-key">{{ d.key }}</code>
          <span class="sy-rfr-title">{{ d.title }}</span>
          <span class="sy-rfr-sum text-caption">{{ d.summary }}</span>
        </summary>
        <div class="sy-rfr-body text-body-sm">
          <div><span class="color-ant-text-tertiary">类型：</span>{{ d.type }}</div>
          <div v-if="d.default">
            <span class="color-ant-text-tertiary">默认：</span>{{ d.default }}
          </div>
          <div v-if="d.scopes?.length">
            <span class="color-ant-text-tertiary">只用于：</span>{{ d.scopes.map(s => SCOPE_NAME[s]).join('、') }}
          </div>
          <p class="m-0">
            {{ d.detail }}
          </p>
          <ul v-if="d.values?.length" class="sy-rfr-values">
            <li v-for="v in d.values" :key="String(v.value)">
              <code class="mono">{{ valueText(v.value) }}</code> {{ v.label }}
            </li>
          </ul>
          <pre class="code-view sy-rfr-ex">{{ fieldExample(d, lang) }}</pre>
          <a v-if="d.exampleId" class="text-caption" @click.prevent="emit('example', d.exampleId)">看完整例子</a>
        </div>
      </details>
    </section>
    <section class="sy-rfr-group">
      <div class="sy-rfr-gtitle text-caption">
        限制
      </div>
      <dl class="sy-rfr-limits text-body-sm">
        <template v-for="l in LIMITS_DOC" :key="l.label">
          <dt class="color-ant-text-tertiary">
            {{ l.label }}
          </dt>
          <dd>{{ l.value }}</dd>
        </template>
      </dl>
    </section>
  </div>
</template>

<style scoped>
.sy-rfr { display: grid; gap: 14px; min-width: 0; }
.sy-rfr-group { display: grid; gap: 4px; }
.sy-rfr-gtitle { color: var(--sy-faint); font-weight: 500; }
.sy-rfr-item {
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
}
.sy-rfr-item summary {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 4px 8px;
  padding: 6px 10px;
  cursor: pointer;
  list-style: none;
}
.sy-rfr-item summary::-webkit-details-marker { display: none; }
.sy-rfr-item[open] summary { border-bottom: 1px dashed var(--sy-line); }
.sy-rfr-key { color: var(--sy-accent); font-size: 12px; }
.sy-rfr-title { font-size: 13px; color: var(--sy-fg); }
.sy-rfr-sum { color: var(--sy-faint); flex-basis: 100%; }
.sy-rfr-body { display: grid; gap: 6px; padding: 8px 10px 10px; color: var(--sy-muted); overflow-wrap: anywhere; }
.sy-rfr-values { margin: 0; padding-left: 16px; }
.sy-rfr-values code { color: var(--sy-accent); font-size: 12px; }
.sy-rfr-ex { margin: 0; white-space: pre-wrap; word-break: break-all; }
.sy-rfr-limits {
  display: grid;
  grid-template-columns: auto 1fr;
  gap: 4px 12px;
  margin: 0;
}
.sy-rfr-limits dd { margin: 0; color: var(--sy-fg); }
</style>
