<script setup lang="ts">
import type { SerializeOptions } from '@/utils/ruleDoc'
import type { CodeLang, RuleScope } from '@/utils/ruleDocs'
import { CopyOutlined, PlusOutlined } from '@antdv-next/icons'
import { computed, nextTick, ref, watch } from 'vue'
import { useClipboard } from '@/composables/useClipboard'
import { ruleItemsJson, ruleItemsYaml } from '@/utils/ruleDoc'
import { EXAMPLE_GROUPS, exampleMatches, exampleRules, examplesFor } from '@/utils/ruleExamples'

/**
 * v0.16 「示例」: one copy-and-adapt example per kind of rule, written by the editor's own
 * serializer in the current language. 「插入」 hands the example to the parent (it inserts
 * at the cursor / at the top), 「复制」 copies the text.
 */
const props = withDefaults(defineProps<{
  lang: CodeLang
  scope: RuleScope
  nodeIds: number[]
  relayIds: number[]
  refName?: SerializeOptions['refName']
  query?: string
  /** scroll to and open this example (from 字段说明 「看完整例子」) */
  focusId?: string | null
}>(), { refName: undefined, query: '', focusId: null })
const emit = defineEmits<{ insert: [id: string] }>()

const { copy } = useClipboard()

const groups = computed(() => {
  const list = examplesFor(props.scope).filter(e => exampleMatches(e, props.query))
  return EXAMPLE_GROUPS
    .map(g => ({ g, items: list.filter(e => e.group === g) }))
    .filter(x => x.items.length)
})

function codeOf(id: string): string {
  const ex = examplesFor(props.scope).find(e => e.id === id)
  if (!ex)
    return ''
  const rules = exampleRules(ex, { nodeIds: props.nodeIds, relayIds: props.relayIds, scope: props.scope })
  return props.lang === 'yaml'
    ? ruleItemsYaml(rules, { scope: props.scope, refName: props.refName }, 0).replace(/^ {2}/gm, '')
    : ruleItemsJson(rules, props.scope)
}
const codes = computed(() => new Map(examplesFor(props.scope).map(e => [e.id, codeOf(e.id)])))

const root = ref<HTMLElement>()
const highlighted = ref<string | null>(null)
watch(() => props.focusId, async (id) => {
  if (!id)
    return
  highlighted.value = id
  await nextTick()
  root.value?.querySelector(`[data-example="${id}"]`)?.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
  setTimeout(() => {
    if (highlighted.value === id)
      highlighted.value = null
  }, 1600)
})
</script>

<template>
  <div ref="root" class="sy-rex">
    <div v-if="!groups.length" class="text-body-sm color-ant-text-tertiary">
      没有找到相关例子
    </div>
    <section v-for="grp in groups" :key="grp.g" class="sy-rex-group">
      <div class="sy-rex-gtitle text-caption">
        {{ grp.g }}
      </div>
      <article v-for="ex in grp.items" :key="ex.id" class="sy-rex-card" :class="{ 'is-hl': highlighted === ex.id }" :data-example="ex.id">
        <div class="sy-rex-head">
          <span class="sy-rex-title">{{ ex.title }}</span>
          <span class="sy-rex-btns">
            <a-tooltip title="插入到光标所在规则的后面">
              <a-button size="small" type="primary" ghost @click="emit('insert', ex.id)">
                <template #icon>
                  <PlusOutlined />
                </template>
                插入
              </a-button>
            </a-tooltip>
            <a-button size="small" @click="copy(codes.get(ex.id) ?? '', '例子')">
              <template #icon>
                <CopyOutlined />
              </template>
              复制
            </a-button>
          </span>
        </div>
        <div class="sy-rex-explain text-caption">
          {{ ex.explain }}
        </div>
        <pre class="code-view sy-rex-code" :aria-label="`${ex.title} 的${lang === 'yaml' ? ' YAML' : ' JSON'} 例子`">{{ codes.get(ex.id) }}</pre>
      </article>
    </section>
  </div>
</template>

<style scoped>
.sy-rex { display: grid; gap: 14px; min-width: 0; }
.sy-rex-group { display: grid; gap: 8px; }
.sy-rex-gtitle { color: var(--sy-faint); font-weight: 500; }
.sy-rex-card {
  display: grid;
  gap: 6px;
  padding: 10px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
  transition: border-color .2s ease-out, box-shadow .2s ease-out;
}
.sy-rex-card.is-hl { border-color: var(--sy-accent); box-shadow: 0 0 0 2px var(--sy-accent-soft); }
.sy-rex-head { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 6px; }
.sy-rex-title { font-size: 13px; font-weight: 500; color: var(--sy-fg); }
.sy-rex-btns { display: inline-flex; gap: 6px; }
.sy-rex-explain { color: var(--sy-muted); }
.sy-rex-code { margin: 0; white-space: pre-wrap; word-break: break-all; max-height: 240px; overflow: auto; }
</style>
