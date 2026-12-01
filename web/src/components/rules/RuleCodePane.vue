<script setup lang="ts">
import type { Rule } from '@/api/types'
import type { DocProblem, SerializeOptions } from '@/utils/ruleDoc'
import type { CodeLang, RuleScope } from '@/utils/ruleDocs'
import type { AssistCtx } from '@/utils/yamlAssist'
import { CheckCircleFilled, CloseCircleFilled, CopyOutlined, FormatPainterOutlined, WarningFilled } from '@antdv-next/icons'
import { computed, nextTick, ref, useTemplateRef } from 'vue'
import MonacoEditor from '@/components/common/MonacoEditor.vue'
import { useClipboard } from '@/composables/useClipboard'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { feedback } from '@/utils/feedback'
import { formatProblem, insertByValue, insertYamlText, MAX_LISTED_PROBLEMS, ruleItemsJson, ruleItemsYaml } from '@/utils/ruleDoc'
import { exampleById, exampleRules } from '@/utils/ruleExamples'
import RuleExamplesPanel from './RuleExamplesPanel.vue'
import RuleFieldReference from './RuleFieldReference.vue'

/**
 * v0.16 代码 mode of the rules editor: the rule list as a YAML or JSON document in Monaco
 * (completion, hover and problem squiggles), the problems list with line numbers, and the
 * 「示例 / 字段说明」 side panel. Loaded lazily with the `yaml` package. The parent
 * (RulesWorkbench) parses the text and passes the located problems back in.
 */
const props = withDefaults(defineProps<{
  lang: CodeLang
  scope: RuleScope
  /** located problems of the current text (parse + server problems) */
  problems: DocProblem[]
  /** rules in the text when it is valid (null while it has errors) */
  ruleCount: number | null
  /** problems from the last failed save that name no rule */
  serverNotes?: string[]
  assist: AssistCtx
  schema?: object | null
  nodeIds: number[]
  relayIds: number[]
  refName?: SerializeOptions['refName']
}>(), { serverNotes: () => [], schema: null, refName: undefined })
const text = defineModel<string>({ required: true })
const emit = defineEmits<{ switchLang: [lang: CodeLang], format: [] }>()

const { copy } = useClipboard()
const wide = useMediaQuery('(min-width: 1100px)')
const editor = useTemplateRef<InstanceType<typeof MonacoEditor>>('editor')

const errors = computed(() => props.problems.filter(p => p.severity === 'error'))
const warnings = computed(() => props.problems.filter(p => p.severity === 'warning'))
const listed = computed(() => props.problems.slice(0, MAX_LISTED_PROBLEMS))
const markers = computed(() => props.problems)

const langOptions = [
  { label: 'YAML', value: 'yaml' },
  { label: 'JSON', value: 'json' },
]

function reveal(p: Pick<DocProblem, 'line' | 'col'>) {
  editor.value?.revealLine(p.line, p.col)
}

// ---- side panel ----
type SideTab = 'examples' | 'fields'
const sideTab = ref<SideTab>('examples')
const sideQuery = ref('')
const sideOpen = ref<string[]>([])
const focusExample = ref<string | null>(null)
const sideOptions = [
  { label: '示例', value: 'examples' },
  { label: '字段说明', value: 'fields' },
]
function showExample(id: string) {
  sideTab.value = 'examples'
  sideQuery.value = ''
  focusExample.value = null
  void nextTick(() => (focusExample.value = id))
}

/** 插入: YAML keeps the user's comments (text insertion); JSON / no `rules:` re-serializes */
async function insertExample(id: string) {
  const ex = exampleById(id)
  if (!ex)
    return
  const rules: Rule[] = exampleRules(ex, { nodeIds: props.nodeIds, relayIds: props.relayIds, scope: props.scope })
  const line = editor.value?.cursorLine() ?? 1
  const opts: SerializeOptions = { scope: props.scope, refName: props.refName }
  const res = (props.lang === 'yaml' ? insertYamlText(text.value, rules, line, opts) : null)
    ?? insertByValue(text.value, props.lang, rules, line, opts)
  if (!res) {
    const blob = props.lang === 'yaml' ? ruleItemsYaml(rules, opts) : ruleItemsJson(rules, props.scope)
    await copy(blob, '例子')
    feedback.message.warning('代码里有格式错误，没法自动插入：例子已复制，粘到合适的位置吧')
    return
  }
  text.value = res.text
  await nextTick()
  // the editor applies the new text on its own watcher: reveal after it
  setTimeout(() => {
    editor.value?.revealLine(res.startLine, 1)
    editor.value?.flashLines(res.startLine, res.endLine)
  }, 30)
  feedback.message.success(`已插入「${ex.title}」，按需修改后保存`)
}

defineExpose({
  revealLine: (line: number, col = 1) => editor.value?.revealLine(line, col),
  focus: () => editor.value?.focus(),
})
</script>

<template>
  <div class="sy-rcp" :class="{ 'is-wide': wide }">
    <div class="sy-rcp-main">
      <div class="sy-rcp-bar">
        <a-tooltip title="切换后，你自己写的注释不会保留">
          <a-segmented size="small" :value="lang" :options="langOptions" aria-label="代码格式" @change="(v: unknown) => emit('switchLang', v as CodeLang)" />
        </a-tooltip>
        <span class="sy-rcp-acts">
          <a-tooltip title="整理缩进和顺序（Ctrl/⌘+S）。会重新生成注释">
            <a-button size="small" @click="emit('format')">
              <template #icon>
                <FormatPainterOutlined />
              </template>
              格式化
            </a-button>
          </a-tooltip>
          <a-button size="small" @click="copy(text, '全部代码')">
            <template #icon>
              <CopyOutlined />
            </template>
            复制全部
          </a-button>
        </span>
      </div>
      <div class="text-caption color-ant-text-tertiary">
        字段名和接口一样。把鼠标停在字段名上看说明，输入时按 <kbd>Ctrl</kbd>+<kbd>空格</kbd> 看可选项；右边「示例」可以直接插入。
      </div>
      <MonacoEditor
        ref="editor"
        v-model="text"
        :language="lang"
        :schema="lang === 'json' ? schema : null"
        :assist="lang === 'yaml' ? assist : null"
        :markers="markers"
        height="60vh"
        :invalid="errors.length > 0"
        :aria-label="lang === 'yaml' ? '分流规则 YAML' : '分流规则 JSON'"
        @save="emit('format')"
      />
      <div class="sy-rcp-problems" aria-live="polite">
        <button
          v-for="(p, i) in listed"
          :key="i"
          type="button"
          class="sy-rcp-problem text-caption"
          :class="p.severity === 'error' ? 'is-error' : 'is-warn'"
          @click="reveal(p)"
        >
          <CloseCircleFilled v-if="p.severity === 'error'" aria-hidden="true" />
          <WarningFilled v-else aria-hidden="true" />
          <span>{{ formatProblem(p) }}</span>
        </button>
        <div v-if="problems.length > listed.length" class="text-caption color-ant-error">
          还有 {{ problems.length - listed.length }} 个问题
        </div>
        <div v-for="n in serverNotes" :key="n" class="sy-rcp-problem is-error text-caption">
          <CloseCircleFilled aria-hidden="true" />
          <span>服务器：{{ n }}</span>
        </div>
        <div v-if="!errors.length && ruleCount !== null" class="sy-rcp-ok text-caption">
          <CheckCircleFilled aria-hidden="true" />
          格式正确，共 {{ ruleCount }} 条规则{{ warnings.length ? `（${warnings.length} 个提示）` : '' }}。
          <span class="color-ant-text-tertiary">保存时服务器还会再检查一次（例如正则写法）。</span>
        </div>
      </div>
      <div v-if="scope === 'global'" class="text-caption color-ant-text-tertiary">
        代码里改了条件的规则会当成新规则：设备上「这条不用」的设置对它不再生效。
      </div>
    </div>

    <component :is="wide ? 'aside' : 'div'" class="sy-rcp-side">
      <template v-if="wide">
        <div class="sy-rcp-side-head">
          <a-segmented v-model:value="sideTab" size="small" block :options="sideOptions" aria-label="示例或字段说明" />
          <a-input v-model:value="sideQuery" size="small" allow-clear :placeholder="sideTab === 'examples' ? '搜索例子，如 端口、备用' : '搜索字段，如 port、outbound'" />
        </div>
        <div class="sy-rcp-side-body">
          <RuleExamplesPanel v-if="sideTab === 'examples'" :lang="lang" :scope="scope" :node-ids="nodeIds" :relay-ids="relayIds" :ref-name="refName" :query="sideQuery" :focus-id="focusExample" @insert="insertExample" />
          <RuleFieldReference v-else :lang="lang" :scope="scope" :query="sideQuery" @example="showExample" />
        </div>
      </template>
      <a-collapse v-else v-model:active-key="sideOpen" ghost>
        <a-collapse-panel key="side" header="示例和字段说明">
          <div class="sy-rcp-side-head">
            <a-segmented v-model:value="sideTab" size="small" block :options="sideOptions" aria-label="示例或字段说明" />
            <a-input v-model:value="sideQuery" size="small" allow-clear placeholder="搜索" />
          </div>
          <RuleExamplesPanel v-if="sideTab === 'examples'" :lang="lang" :scope="scope" :node-ids="nodeIds" :relay-ids="relayIds" :ref-name="refName" :query="sideQuery" :focus-id="focusExample" @insert="insertExample" />
          <RuleFieldReference v-else :lang="lang" :scope="scope" :query="sideQuery" @example="showExample" />
        </a-collapse-panel>
      </a-collapse>
    </component>
  </div>
</template>

<style scoped>
.sy-rcp {
  display: grid;
  gap: 16px;
  min-width: 0;
}
.sy-rcp.is-wide {
  grid-template-columns: minmax(0, 1fr) minmax(280px, 340px);
  align-items: start;
}
.sy-rcp-main { display: grid; gap: 8px; min-width: 0; }
.sy-rcp-bar { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 8px; }
.sy-rcp-acts { display: inline-flex; gap: 8px; }
.sy-rcp-problems { display: grid; gap: 2px; }
.sy-rcp-problem {
  display: flex;
  align-items: baseline;
  gap: 6px;
  padding: 2px 4px;
  border: 0;
  border-radius: var(--sy-radius-sm);
  background: transparent;
  text-align: start;
  font: inherit;
  cursor: pointer;
}
.sy-rcp-problem:hover, .sy-rcp-problem:focus-visible { background: var(--sy-sunken); outline: none; }
.sy-rcp-problem.is-error { color: var(--sy-bad); }
.sy-rcp-problem.is-warn { color: var(--sy-warn); }
.sy-rcp-ok { display: flex; flex-wrap: wrap; align-items: baseline; gap: 6px; color: var(--sy-ok); }
.sy-rcp-side { min-width: 0; }
.sy-rcp.is-wide .sy-rcp-side {
  position: sticky;
  top: 72px;
  display: grid;
  grid-template-rows: auto minmax(0, 1fr);
  max-height: calc(60vh + 80px);
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-sunken);
  overflow: hidden;
}
.sy-rcp-side-head { display: grid; gap: 8px; padding: 10px; }
.sy-rcp-side-body { overflow: auto; padding: 0 10px 12px; }
kbd {
  padding: 0 4px;
  border: 1px solid var(--sy-line-strong);
  border-radius: 4px;
  font-family: var(--sy-font-mono);
  font-size: 11px;
}
</style>
