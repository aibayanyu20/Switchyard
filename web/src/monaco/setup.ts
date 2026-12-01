// The only module that imports monaco-editor. Loaded lazily via import('@/monaco/setup')
// from components/common/MonacoEditor.vue, so monaco lives in its own async chunk.
// Everything is bundled by Vite (workers, codicon font, zh-cn strings): no CDN, works offline.

// 1. Chinese UI strings: must run before any monaco module reads _VSCODE_NLS_MESSAGES.
import 'monaco-editor/nls/lang/zh-cn'
// 2. Core API (no languages, no TypeScript service).
import * as monaco from 'monaco-editor/editor/editor.api'
// 3. Editor contributions we use.
import 'monaco-editor/features/codicon/register'
import 'monaco-editor/features/clipboard/register'
import 'monaco-editor/features/contextmenu/register'
import 'monaco-editor/features/find/register'
import 'monaco-editor/features/folding/register'
import 'monaco-editor/features/format/register'
import 'monaco-editor/features/hover/register'
import 'monaco-editor/features/bracketMatching/register'
import 'monaco-editor/features/comment/register'
import 'monaco-editor/features/linesOperations/register'
import 'monaco-editor/features/wordHighlighter/register'
import 'monaco-editor/features/suggest/register'
import 'monaco-editor/features/placeholderText/register'
import 'monaco-editor/features/readOnlyMessage/register'
import 'monaco-editor/features/gotoError/register'
import 'monaco-editor/features/snippet/register'
import 'monaco-editor/features/wordOperations/register'
import 'monaco-editor/features/cursorUndo/register'
// features/suggest/register only adds the inline variant; the completion widget itself
// (suggestController) is otherwise only pulled in by internal/common/workers.js, which we
// replace with a slim copy (src/monaco/workers.ts)
import 'monaco-editor/editor/contrib/suggest/browser/suggestController'
// 4. JSON language service (registered lazily on first json model).
import { jsonDefaults } from 'monaco-editor/languages/features/json/register'
// 5. Monarch grammars for the connect snippets (lazy).
import 'monaco-editor/languages/definitions/shell/register'
import 'monaco-editor/languages/definitions/powershell/register'
import 'monaco-editor/languages/definitions/bat/register'
// v0.16: YAML grammar for the rules code mode (completion / hover come from ./rulesAssist)
import 'monaco-editor/languages/definitions/yaml/register'
// 6. Workers.
import EditorWorker from 'monaco-editor/editor/editor.worker?worker'
import JsonWorker from 'monaco-editor/languages/features/json/json.worker?worker'
import { watch } from 'vue'
import { useThemeStore } from '@/stores/theme'
import { buildMonacoTheme, THEME_VARS } from '@/utils/monaco'
import { installRulesAssist, setRulesAssist, setRulesMarkers, setYamlHelpers } from './rulesAssist'

globalThis.MonacoEnvironment = {
  // must answer every label: when getWorker exists monaco never falls back to its own URL
  getWorker: (_id: string, label: string) => (label === 'json' ? new JsonWorker() : new EditorWorker()),
}

export { monaco }
export { setRulesAssist, setRulesMarkers, setYamlHelpers }
installRulesAssist(monaco)

export const THEME_LIGHT = 'sy-light'
export const THEME_DARK = 'sy-dark'
let currentTheme = THEME_LIGHT

export function themeName(): string {
  return currentTheme
}

/** Rebuilds the theme from the current --sy-* CSS variables (themes are global to all editors). */
export function applyTheme(dark: boolean) {
  const style = getComputedStyle(document.documentElement)
  const vars: Record<string, string> = {}
  for (const name of THEME_VARS)
    vars[name] = style.getPropertyValue(name)
  currentTheme = dark ? THEME_DARK : THEME_LIGHT
  monaco.editor.defineTheme(currentTheme, buildMonacoTheme(vars, dark))
  monaco.editor.setTheme(currentTheme)
}

const schemas = new Map<string, object>()

/** Attaches (or with null, detaches) a JSON schema to one model uri. Offline: no schema requests. */
export function setSchema(uri: string, schema: object | null) {
  if (schema) {
    const prev = schemas.get(uri)
    // every options change restarts the JSON worker: skip no-op updates (e.g. a nodes refresh)
    if (prev && JSON.stringify(prev) === JSON.stringify(schema))
      return
    schemas.set(uri, schema)
  }
  else if (!schemas.delete(uri)) {
    return
  }
  jsonDefaults.setDiagnosticsOptions({
    validate: true,
    allowComments: false,
    trailingCommas: 'error',
    enableSchemaRequest: false,
    schemaValidation: 'error',
    schemas: [...schemas].map(([u, s]) => ({ uri: `sy://schema/${encodeURIComponent(u)}`, fileMatch: [u], schema: s })),
  })
}

let seq = 0
const EXT: Record<string, string> = { json: 'json', yaml: 'yaml', shell: 'sh', powershell: 'ps1', bat: 'bat', plaintext: 'txt' }

/** A unique in-memory model uri, e.g. inmemory://switchyard/json-3.json */
export function nextModelUri(kind: string): string {
  seq += 1
  return `inmemory://switchyard/${kind}-${seq}.${EXT[kind] ?? 'txt'}`
}

// Same validation options before the first schema arrives.
jsonDefaults.setDiagnosticsOptions({
  validate: true,
  allowComments: false,
  trailingCommas: 'error',
  enableSchemaRequest: false,
  schemaValidation: 'error',
  schemas: [],
})

document.fonts?.ready.then(() => monaco.editor.remeasureFonts()).catch(() => {})

const themeStore = useThemeStore()
applyTheme(themeStore.isDark)
// the store's watchEffect flips data-theme first; read the new CSS vars after it
watch(() => themeStore.isDark, d => applyTheme(d), { flush: 'post' })
