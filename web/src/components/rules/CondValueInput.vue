<script setup lang="ts">
import type { CondType } from '@/utils/ruleTree'
import { CloseOutlined } from '@antdv-next/icons'
import { computed, onMounted } from 'vue'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { COND_META, GEOIP_LABELS, GEOSITE_LABELS, tagSeparatorsOf, tagValuesOf } from '@/utils/ruleTree'

/** The value editor of one condition row, chosen by COND_META[type].input. */
const props = withDefaults(defineProps<{
  type: CondType
  /** inline rule sets: no ICMP */
  headless?: boolean
}>(), { headless: false })
const values = defineModel<string[]>('values', { required: true })

const meta = computed(() => COND_META[props.type])
const ruleSetsStore = useRuleSetsStore()
onMounted(() => {
  if (meta.value.input === 'ruleset')
    void ruleSetsStore.ensure()
})

const separators = computed(() => tagSeparatorsOf(meta.value) as string[])

/** normalise + split pasted values, drop duplicates (regexes are never split on , or space) */
function setTags(v: unknown) {
  values.value = tagValuesOf(meta.value, v)
}

function problemOf(v: string): string | null {
  return meta.value.validate(v)
}
const problems = computed(() => values.value.map(problemOf).filter((p): p is string => !!p))

const geoOptions = computed(() => {
  const labels = props.type === 'geosite' ? GEOSITE_LABELS : GEOIP_LABELS
  return Object.entries(labels).map(([value, label]) => ({ value, label: `${label}（${value}）` }))
})

const ruleSetOptions = computed(() => {
  const opt = (s: { name: string, label?: string }) => ({ value: s.name, label: s.label ? `${s.label}（${s.name}）` : s.name })
  return [
    { label: '内置规则库', options: ruleSetsStore.library.map(s => ({ value: s.name, label: s.label })) },
    { label: '我的规则集', options: ruleSetsStore.ruleSets.map(opt) },
  ].filter(g => g.options.length)
})

const segOptions = computed(() => (meta.value.options ?? []).filter(o => !(props.headless && o.value === 'icmp')))
const single = computed({
  get: () => values.value[0] ?? '',
  set: (v: string) => { values.value = v ? [v] : [] },
})
const on = computed({
  get: () => values.value[0] === 'true',
  set: (v: boolean) => { values.value = [v ? 'true' : 'false'] },
})
</script>

<template>
  <div class="sy-cvi">
    <a-select
      v-if="meta.input === 'tags'"
      :value="values"
      mode="tags"
      :token-separators="separators"
      :placeholder="meta.placeholder"
      :open="false"
      :suffix-icon="null"
      class="sy-cvi-tags w-full"
      :status="problems.length ? 'error' : undefined"
      :aria-label="meta.label"
      @update:value="setTags"
    >
      <template #tagRender="{ value: v, onClose }">
        <span class="sy-cvi-tag" :class="{ 'is-bad': !!problemOf(String(v)) }" :title="problemOf(String(v)) ?? undefined">
          {{ v }}
          <button type="button" class="sy-cvi-x" :aria-label="`删除 ${v}`" @mousedown.prevent @click.stop="onClose()"><CloseOutlined /></button>
        </span>
      </template>
    </a-select>

    <a-select
      v-else-if="meta.input === 'geo'"
      :value="values"
      mode="tags"
      :options="geoOptions"
      :token-separators="separators"
      :placeholder="meta.placeholder"
      option-filter-prop="label"
      class="sy-cvi-tags w-full"
      :status="problems.length ? 'error' : undefined"
      :aria-label="meta.label"
      @update:value="setTags"
    />

    <a-select
      v-else-if="meta.input === 'select'"
      v-model:value="values"
      mode="multiple"
      :options="meta.options as any"
      :placeholder="meta.placeholder"
      option-filter-prop="label"
      class="w-full"
      :aria-label="meta.label"
    />

    <a-select
      v-else-if="meta.input === 'ruleset'"
      v-model:value="values"
      mode="multiple"
      :options="ruleSetOptions"
      :placeholder="ruleSetOptions.length ? meta.placeholder : '还没有规则集'"
      option-filter-prop="label"
      class="w-full"
      :loading="ruleSetsStore.loading"
      :aria-label="meta.label"
      @open-change="(o: boolean) => o && ruleSetsStore.load()"
    >
      <template #notFoundContent>
        <div class="py-2 text-center text-body-sm color-ant-text-tertiary">
          还没有规则集，
          <router-link :to="{ name: 'rules', query: { tab: 'sets' } }">
            去添加
          </router-link>
        </div>
      </template>
    </a-select>

    <a-segmented
      v-else-if="meta.input === 'segmented'"
      v-model:value="single"
      :options="segOptions as any"
      :aria-label="meta.label"
    />

    <label v-else-if="meta.input === 'switch'" class="sy-cvi-switch">
      <a-switch v-model:checked="on" size="small" :aria-label="meta.label" />
      <span class="text-body-sm">{{ on ? '是' : '不判断' }}</span>
    </label>

    <div v-for="p in problems.slice(0, 3)" :key="p" class="text-caption color-ant-error">
      {{ p }}
    </div>
  </div>
</template>

<style scoped>
.sy-cvi {
  display: grid;
  gap: 4px;
  min-width: 0;
}
.sy-cvi :deep(.sy-cvi-tags .ant-select-selection-item-content) {
  font-family: var(--sy-font-mono);
  font-size: 12px;
}
.sy-cvi-tag {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  max-width: 100%;
  margin: 2px 4px 2px 0;
  padding: 0 4px 0 8px;
  border-radius: var(--sy-radius-sm);
  background: var(--sy-sunken);
  color: var(--sy-fg);
  font-family: var(--sy-font-mono);
  font-size: 12px;
  line-height: 20px;
  word-break: break-all;
}
.sy-cvi-tag.is-bad {
  background: var(--sy-bad-soft);
  color: var(--sy-bad);
}
.sy-cvi-x {
  display: inline-flex;
  padding: 2px;
  border: 0;
  background: none;
  color: var(--sy-faint);
  font-size: 10px;
  cursor: pointer;
}
.sy-cvi-x:hover { color: var(--sy-fg); }
.sy-cvi-switch {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-height: 32px;
}
</style>
