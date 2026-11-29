<script setup lang="ts">
import type * as Monaco from 'monaco-editor/editor/editor.api'
import type { CodeLanguage } from '@/utils/monaco'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { clampHeight, shouldUseMonaco } from '@/utils/monaco'

/**
 * Code view / editor backed by Monaco, loaded lazily (its own chunk, fully offline).
 * Until Monaco is ready — or if it fails to load, or on touch devices —
 * a plain <pre> (read-only) or <a-textarea> (editable) shows the same text, with the same
 * v-model / format / save behaviour, so parents never need to care which one is active.
 */
type SetupModule = typeof import('@/monaco/setup')
type State = 'loading' | 'ready' | 'failed' | 'skipped'

const props = withDefaults(defineProps<{
  language?: CodeLanguage
  readOnly?: boolean
  schema?: object | null
  /** fixed CSS height, e.g. '60vh'; when set, autoHeight is ignored */
  height?: string
  autoHeight?: { minLines: number, maxLines: number }
  /** default: on unless this is an auto-height read-only snippet */
  lineNumbers?: boolean | null
  wordWrap?: boolean
  ariaLabel?: string
  placeholder?: string
  /** red border (stands in for the form-item error status) */
  invalid?: boolean
  /**
   * v0.8: wait for the parent to call the exposed mount() (e.g. after a dialog / tab opens),
   * or nextTick + 120 ms as a fallback; an inset placeholder shows meanwhile.
   */
  deferMount?: boolean
}>(), {
  deferMount: false,
  language: 'plaintext',
  readOnly: false,
  schema: null,
  lineNumbers: null,
  wordWrap: false,
  invalid: false,
})

const value = defineModel<string>({ required: true })

const emit = defineEmits<{
  validity: [ok: boolean, markers: { line: number, message: string }[]]
  save: []
  ready: []
}>()

const state = ref<State>('loading')
const root = ref<HTMLElement>()
const host = ref<HTMLElement>()

const showLineNumbers = computed(() => props.lineNumbers ?? (!props.readOnly || !props.autoHeight))
const useAutoHeight = computed(() => !props.height && !!props.autoHeight)
const textareaSize = computed(() => props.autoHeight
  ? { minRows: props.autoHeight.minLines, maxRows: props.autoHeight.maxLines }
  : { minRows: 6, maxRows: 24 })
// 12px × 1.55 per line + the pre's 24px padding
const fallbackStyle = computed(() => props.height
  ? { maxHeight: props.height }
  : props.autoHeight ? { maxHeight: `${Math.ceil(props.autoHeight.maxLines * 18.6 + 26)}px` } : undefined)
const hostStyle = computed(() => props.height ? { height: props.height } : undefined)

let api: SetupModule | null = null
let editor: Monaco.editor.IStandaloneCodeEditor | null = null
const model = shallowRef<Monaco.editor.ITextModel | null>(null)
let uri = ''
let applyingExternal = false
let disposed = false
let observer: IntersectionObserver | null = null
const disposables: Monaco.IDisposable[] = []

function cssVar(name: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim()
}

function whenVisible(el: HTMLElement): Promise<void> {
  if (typeof IntersectionObserver === 'undefined')
    return Promise.resolve()
  return new Promise((resolve) => {
    observer = new IntersectionObserver((entries) => {
      if (entries.some(e => e.isIntersecting)) {
        observer?.disconnect()
        observer = null
        resolve()
      }
    }, { rootMargin: '200px' })
    observer.observe(el)
  })
}

function updateHeight() {
  if (!editor || !host.value || !useAutoHeight.value || !props.autoHeight)
    return
  // hidden (inactive tab, closed modal): wrapping is meaningless at width 0; automaticLayout
  // re-lays out when it shows again, which fires onDidContentSizeChange
  if (!host.value.offsetParent || host.value.clientWidth === 0)
    return
  const lh = editor.getOption(api!.monaco.editor.EditorOption.lineHeight)
  // border-box host: add its 1px borders so the editor area really fits the content (no inner scroll)
  const border = host.value.offsetHeight - host.value.clientHeight
  const h = clampHeight(editor.getContentHeight(), lh, props.autoHeight.minLines, props.autoHeight.maxLines) + border
  if (host.value.style.height !== `${h}px`) {
    host.value.style.height = `${h}px`
    editor.layout()
  }
}

function minimapEnabled(lines: number): boolean {
  return props.height != null && lines > 80
}

function reportMarkers() {
  if (!api || !model.value)
    return
  const { monaco } = api
  const errs = monaco.editor.getModelMarkers({ resource: model.value.uri })
    .filter(m => m.severity === monaco.MarkerSeverity.Error)
    .map(m => ({ line: m.startLineNumber, message: m.message }))
  emit('validity', errs.length === 0, errs)
}

async function init() {
  if (!shouldUseMonaco({ readOnly: props.readOnly, coarsePointer: window.matchMedia?.('(pointer: coarse)').matches ?? false })) {
    state.value = 'skipped'
    return
  }
  if (props.readOnly && props.autoHeight && root.value)
    await whenVisible(root.value)
  if (disposed)
    return
  try {
    api = await import('@/monaco/setup')
    if (disposed || !host.value)
      return
    create(api)
  }
  catch (e) {
    console.warn('[monaco] 加载失败，已切换为普通文本框', e)
    teardown()
    if (!disposed)
      state.value = 'failed'
  }
}

function create(m: SetupModule) {
  const { monaco } = m
  uri = m.nextModelUri(props.language)
  const mdl = monaco.editor.createModel(value.value, props.language, monaco.Uri.parse(uri))
  model.value = mdl
  if (props.language === 'json')
    m.setSchema(uri, props.schema)

  const ed = monaco.editor.create(host.value!, {
    model: mdl,
    theme: m.themeName(),
    fontFamily: cssVar('--sy-font-mono') || 'Menlo, Consolas, monospace',
    fontSize: props.readOnly ? 12 : 12.5,
    lineHeight: 1.55,
    automaticLayout: true,
    scrollBeyondLastLine: false,
    fixedOverflowWidgets: true,
    renderLineHighlight: props.readOnly ? 'none' : 'line',
    tabSize: 2,
    insertSpaces: true,
    contextmenu: !props.readOnly,
    tabFocusMode: props.readOnly,
    ariaLabel: props.ariaLabel,
    placeholder: props.placeholder,
    minimap: { enabled: minimapEnabled(mdl.getLineCount()) },
    readOnly: props.readOnly,
    domReadOnly: props.readOnly,
    readOnlyMessage: { value: '这里只能查看，可用右上角「复制」' },
    lineNumbers: showLineNumbers.value ? 'on' : 'off',
    lineNumbersMinChars: 3,
    folding: props.language === 'json',
    wordWrap: props.wordWrap ? 'on' : 'off',
    padding: { top: 10, bottom: 10 },
    scrollbar: { alwaysConsumeMouseWheel: false, verticalScrollbarSize: 10, horizontalScrollbarSize: 10 },
    overviewRulerLanes: useAutoHeight.value ? 0 : 2,
    hideCursorInOverviewRuler: true,
    overviewRulerBorder: false,
    guides: { indentation: props.language === 'json' },
    // JSON values like "node:1" are strings: offer schema completions while typing inside them
    quickSuggestions: { other: true, comments: false, strings: props.language === 'json' },
  })
  editor = ed

  disposables.push(
    // always swallow Ctrl/Cmd+S so the browser's save dialog never opens. addAction (not
    // addCommand) scopes the keybinding to this editor and is removed on teardown, so a
    // stale or newer editor never steals another editor's save.
    ed.addAction({
      id: 'sy.save',
      label: '保存',
      keybindings: [monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyS],
      run: () => emit('save'),
    }),
    mdl.onDidChangeContent(() => {
      if (!applyingExternal)
        value.value = mdl.getValue()
      if (props.height != null)
        ed.updateOptions({ minimap: { enabled: minimapEnabled(mdl.getLineCount()) } })
    }),
    ed.onDidContentSizeChange(updateHeight),
    monaco.editor.onDidChangeMarkers((uris) => {
      if (uris.some(u => u.toString() === mdl.uri.toString()))
        reportMarkers()
    }),
  )

  updateHeight()
  state.value = 'ready'
  nextTick(() => {
    ed.layout()
    updateHeight()
    emit('ready')
  })
}

/** Monaco marks keys it handled (e.g. Esc closing the find widget) with preventDefault: keep them from closing a modal / drawer. */
function onHostKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && e.defaultPrevented)
    e.stopPropagation()
}

watch(value, (v) => {
  const mdl = model.value
  if (!mdl || v === mdl.getValue())
    return
  applyingExternal = true
  try {
    if (props.readOnly)
      mdl.setValue(v)
    else
      mdl.pushEditOperations([], [{ range: mdl.getFullModelRange(), text: v }], () => null)
  }
  finally {
    applyingExternal = false
  }
})

watch(() => props.language, (lang) => {
  if (api && model.value)
    api.monaco.editor.setModelLanguage(model.value, lang)
})

watch(() => props.schema, (s) => {
  if (api && uri && props.language === 'json')
    api.setSchema(uri, s)
}, { deep: true })

watch(() => props.readOnly, (ro) => {
  editor?.updateOptions({ readOnly: ro, domReadOnly: ro, contextmenu: !ro, tabFocusMode: ro, renderLineHighlight: ro ? 'none' : 'line' })
})

watch(() => props.wordWrap, w => editor?.updateOptions({ wordWrap: w ? 'on' : 'off' }))

function teardown() {
  observer?.disconnect()
  observer = null
  if (api && uri)
    api.setSchema(uri, null)
  for (const d of disposables.splice(0))
    d.dispose()
  editor?.dispose()
  editor = null
  model.value?.dispose()
  model.value = null
}

const deferred = ref(props.deferMount)
let started = false
let deferTimer: ReturnType<typeof setTimeout> | undefined

function start() {
  if (started || disposed)
    return
  started = true
  deferred.value = false
  if (deferTimer)
    clearTimeout(deferTimer)
  // the host element renders once `deferred` is false
  void nextTick(() => init())
}

onMounted(() => {
  if (!props.deferMount) {
    started = true
    void init()
    return
  }
  void nextTick(() => {
    deferTimer = setTimeout(start, 120)
  })
})

onBeforeUnmount(() => {
  disposed = true
  if (deferTimer)
    clearTimeout(deferTimer)
  teardown()
})

defineExpose({
  /** deferMount: create the editor now */
  mount: start,
  /** pretty-prints the document (JSON in fallback mode too) */
  async format() {
    if (editor && state.value === 'ready') {
      await editor.getAction('editor.action.formatDocument')?.run()
      return
    }
    if (props.language === 'json') {
      try {
        value.value = JSON.stringify(JSON.parse(value.value), null, 2)
      }
      catch {}
    }
  },
  focus() {
    if (editor)
      editor.focus()
    else
      root.value?.querySelector<HTMLElement>('textarea, pre')?.focus()
  },
  layout() {
    editor?.layout()
    updateHeight()
  },
})

function onFallbackKeydown(e: KeyboardEvent) {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
    e.preventDefault()
    emit('save')
  }
}
</script>

<template>
  <div ref="root" class="sy-monaco-root">
    <div v-if="deferred" class="sy-monaco-ph" :style="hostStyle ?? fallbackStyle" aria-busy="true">
      <span class="text-caption">编辑器加载中…</span>
    </div>
    <template v-else-if="state !== 'ready'">
      <pre
        v-if="readOnly"
        class="code-view"
        :class="{ 'sy-monaco-wrap': wordWrap }"
        :style="fallbackStyle"
        :aria-label="ariaLabel"
        tabindex="0"
      >{{ value }}</pre>
      <a-textarea
        v-else
        v-model:value="value"
        :auto-size="textareaSize"
        spellcheck="false"
        class="sy-json"
        :placeholder="placeholder"
        :aria-label="ariaLabel"
        :status="invalid ? 'error' : undefined"
        @keydown="onFallbackKeydown"
      />
    </template>
    <div
      v-if="!deferred"
      v-show="state === 'ready'"
      ref="host"
      class="sy-monaco"
      :class="{ 'sy-monaco--error': invalid, 'sy-monaco--edit': !readOnly }"
      :style="hostStyle"
      @keydown="onHostKeydown"
    />
  </div>
</template>

<style scoped>
.sy-monaco-root {
  min-width: 0;
}
.sy-monaco-ph {
  display: grid;
  place-items: center;
  min-height: 120px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
  color: var(--sy-faint);
}
.sy-monaco {
  background: var(--sy-surface);
  border: 1px solid var(--sy-line-strong);
  border-radius: var(--sy-radius-md);
  overflow: hidden;
  min-height: 20px;
  transition: border-color 0.2s;
}
.sy-monaco--edit:focus-within {
  border-color: var(--sy-accent);
}
.sy-monaco--error,
.sy-monaco--error:focus-within {
  border-color: var(--sy-bad);
}
.sy-monaco-wrap {
  white-space: pre-wrap;
  word-break: break-all;
}
.sy-json {
  font-family: var(--sy-font-mono);
  font-size: 13px;
  line-height: 1.55;
}
</style>
