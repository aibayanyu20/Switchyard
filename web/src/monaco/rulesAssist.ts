// v0.16 rules code mode: YAML completion / hover (from the pure utils/yamlAssist.ts) and the
// rule-document problem markers for both YAML and JSON models. Installed once by setup.ts;
// each editor model opts in with setRulesAssist(uri, ctx).
// Not monaco-yaml on purpose (see .claude rules-page spec §6.1): our trimmed monaco bundle has
// no yaml worker, and the rules need only our own field docs.
import type * as Monaco from 'monaco-editor/editor/editor.api'
import type { AssistCtx } from '@/utils/yamlAssist'

/**
 * the pure helpers of utils/yamlAssist, handed in by MonacoEditor (setYamlHelpers) instead of
 * imported here: a static import of app code from src/monaco/* made the production build emit a
 * circular setup <-> monaco chunk pair whose namespace export was undefined ("Export
 * 'setup_exports' is not defined"), so monaco never loaded. Keep src/monaco free of app imports.
 */
export type YamlHelpers = Pick<typeof import('@/utils/yamlAssist'), 'yamlCompletions' | 'yamlCursorContext' | 'yamlHover'>
let helpers: YamlHelpers | null = null

export function setYamlHelpers(h: YamlHelpers) {
  helpers = h
}

/** a located problem (structurally the same as ruleDoc.DocProblem) */
export interface RulesMarker {
  severity: 'error' | 'warning'
  message: string
  line: number
  col: number
  endLine: number
  endCol: number
}

const OWNER = 'sy-rules'
const contexts = new Map<string, AssistCtx>()
let api: typeof Monaco | null = null

/** attach (or with null, detach) the assist context of one model uri */
export function setRulesAssist(uri: string, ctx: AssistCtx | null) {
  if (ctx)
    contexts.set(uri, ctx)
  else
    contexts.delete(uri)
}

/** replace the rule-document markers of one model (null / [] clears them) */
export function setRulesMarkers(uri: string, problems: readonly RulesMarker[] | null) {
  if (!api)
    return
  const model = api.editor.getModel(api.Uri.parse(uri))
  if (!model)
    return
  api.editor.setModelMarkers(model, OWNER, (problems ?? []).map(p => ({
    severity: p.severity === 'error' ? api!.MarkerSeverity.Error : api!.MarkerSeverity.Warning,
    message: p.message,
    startLineNumber: p.line,
    startColumn: p.col,
    endLineNumber: p.endLine,
    endColumn: p.endCol,
    source: '分流规则',
  })))
}

const KIND = (m: typeof Monaco) => ({
  property: m.languages.CompletionItemKind.Property,
  value: m.languages.CompletionItemKind.Value,
  snippet: m.languages.CompletionItemKind.Snippet,
})

let installed = false

export function installRulesAssist(monaco: typeof Monaco) {
  api = monaco
  if (installed)
    return
  installed = true
  const kinds = KIND(monaco)

  monaco.languages.registerCompletionItemProvider('yaml', {
    triggerCharacters: [':', ' ', '-', '[', ','],
    provideCompletionItems(model, pos, context) {
      const ctx = contexts.get(model.uri.toString())
      if (!ctx || !helpers)
        return { suggestions: [] }
      const { yamlCompletions, yamlCursorContext } = helpers
      const text = model.getValue()
      // a space only opens the list right after "key: ", "- " or ", "
      if (context.triggerCharacter === ' ') {
        const before = model.getLineContent(pos.lineNumber).slice(0, pos.column - 1)
        if (!/(?::|-|,) $/.test(before))
          return { suggestions: [] }
      }
      const cur = yamlCursorContext(text, pos.lineNumber, pos.column)
      const range = new monaco.Range(pos.lineNumber, Math.min(cur.prefixStart, pos.column), pos.lineNumber, pos.column)
      const suggestions = yamlCompletions(text, pos.lineNumber, pos.column, ctx).map(it => ({
        label: { label: it.label, description: it.detail },
        kind: kinds[it.kind],
        insertText: it.insertText,
        insertTextRules: it.snippet ? monaco.languages.CompletionItemInsertTextRule.InsertAsSnippet : undefined,
        detail: it.detail,
        documentation: it.documentation ? { value: it.documentation } : undefined,
        sortText: it.sortText,
        filterText: it.label,
        range,
      }))
      return { suggestions }
    },
  })

  monaco.languages.registerHoverProvider('yaml', {
    provideHover(model, pos) {
      const ctx = contexts.get(model.uri.toString())
      if (!ctx || !helpers)
        return null
      const h = helpers.yamlHover(model.getValue(), pos.lineNumber, pos.column, ctx)
      if (!h)
        return null
      return {
        range: new monaco.Range(h.range.line, h.range.startCol, h.range.line, h.range.endCol),
        contents: [{ value: h.markdown }],
      }
    },
  })
}
