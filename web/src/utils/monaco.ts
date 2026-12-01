// Pure helpers for the Monaco code editor wrapper: when to use it, auto-height maths,
// snippet language guessing and the theme built from our CSS tokens.
// No monaco import here (unit-tested with node:test); see src/monaco/setup.ts for the editor.

import type { Palette } from '../theme/palette.ts'
import { palette } from '../theme/palette.ts'

export type CodeLanguage = 'json' | 'yaml' | 'shell' | 'powershell' | 'bat' | 'plaintext'
export type SnippetLanguage = 'shell' | 'powershell' | 'bat'

/**
 * Monaco only on fine pointers. On touch devices both editable fields (Monaco does not
 * officially support mobile editing) and read-only views (Monaco captures touchmove, so a
 * swipe starting on a snippet would not scroll the page) keep the plain <pre> / textarea.
 */
export function shouldUseMonaco(o: { readOnly: boolean, coarsePointer: boolean }): boolean {
  return !o.coarsePointer
}

/** Editor height in px: content height clamped to [minLines, maxLines] lines (+20px padding). */
export function clampHeight(contentPx: number, lineHeightPx: number, minLines: number, maxLines: number): number {
  const pad = 20
  const min = Math.max(1, minLines) * lineHeightPx + pad
  const max = Math.max(minLines, maxLines) * lineHeightPx + pad
  const v = Number.isFinite(contentPx) ? contentPx : min
  return Math.ceil(Math.min(max, Math.max(min, v)))
}

const PS_RE = /\$env:|\[Environment\]::|Set-ItemProperty|Invoke-WebRequest|curl\.exe/i
const BAT_RE = /^(?:netsh|route|ipconfig)\b/i

/** Best guess of a snippet's grammar: Windows cmd (netsh …), PowerShell or POSIX shell. */
export function guessSnippetLanguage(code: string): SnippetLanguage {
  if (PS_RE.test(code))
    return 'powershell'
  const lines = code.split('\n').map(l => l.trim()).filter(Boolean)
  if (lines.length && lines.every(l => BAT_RE.test(l) || /^(?:rem\b|::)/i.test(l)))
    return 'bat'
  return 'shell'
}

// Fallbacks from the design tokens (used when a CSS variable is missing or not a hex colour).
const VAR_KEYS = ['code-bg', 'fg', 'muted', 'faint', 'line', 'surface', 'accent', 'accent-soft', 'signal', 'ok', 'warn', 'bad'] as const
function fallbackTable(p: Palette): Readonly<Record<string, string>> {
  return Object.fromEntries(VAR_KEYS.map(k => [`--sy-${k}`, p[k]]))
}
const LIGHT = fallbackTable(palette.light)
const DARK = fallbackTable(palette.dark)

/** CSS variable names buildMonacoTheme reads. */
export const THEME_VARS: readonly string[] = Object.keys(LIGHT)

export interface MonacoThemeData {
  base: 'vs' | 'vs-dark'
  inherit: boolean
  rules: { token: string, foreground?: string, fontStyle?: string }[]
  colors: Record<string, string>
}

const HEX_RE = /^#(?:[0-9a-f]{3}|[0-9a-f]{6}|[0-9a-f]{8})$/i

function expandHex(h: string): string {
  return h.length === 4 ? `#${[...h.slice(1)].map(c => c + c).join('')}` : h
}

/** Monaco theme from our --sy-* tokens (Monaco only accepts hex colours). */
export function buildMonacoTheme(vars: Readonly<Record<string, string>>, dark: boolean): MonacoThemeData {
  const fb = dark ? DARK : LIGHT
  const c = (name: string): string => {
    const v = (vars[name] ?? '').trim()
    return expandHex(HEX_RE.test(v) ? v : fb[name]!).toLowerCase()
  }
  const bare = (name: string) => c(name).slice(1)

  return {
    base: dark ? 'vs-dark' : 'vs',
    inherit: true,
    rules: [
      { token: 'string.key.json', foreground: bare('--sy-accent') },
      { token: 'variable', foreground: bare('--sy-accent') },
      { token: 'string.value.json', foreground: bare('--sy-ok') },
      { token: 'string', foreground: bare('--sy-ok') },
      { token: 'number', foreground: bare('--sy-signal') },
      { token: 'keyword.json', foreground: bare('--sy-signal') },
      { token: 'comment', foreground: bare('--sy-faint'), fontStyle: 'italic' },
      { token: 'keyword', foreground: bare('--sy-accent') },
      // v0.16 YAML (Monarch yaml grammar): keys, true/false/null, - : [ ] ,
      { token: 'type.yaml', foreground: bare('--sy-accent') },
      { token: 'keyword.yaml', foreground: bare('--sy-signal') },
      { token: 'operators.yaml', foreground: bare('--sy-muted') },
    ],
    colors: {
      'editor.background': c('--sy-surface'),
      'editor.foreground': c('--sy-fg'),
      'editorLineNumber.foreground': c('--sy-faint'),
      'editorLineNumber.activeForeground': c('--sy-muted'),
      'editor.selectionBackground': c('--sy-accent-soft'),
      'editor.inactiveSelectionBackground': c('--sy-accent-soft'),
      'editorCursor.foreground': c('--sy-accent'),
      'editorIndentGuide.background1': c('--sy-line'),
      'editorError.foreground': c('--sy-bad'),
      'editorWarning.foreground': c('--sy-warn'),
      'editorWidget.background': c('--sy-surface'),
      'editorWidget.border': c('--sy-line'),
      'editorHoverWidget.border': c('--sy-line'),
      'focusBorder': c('--sy-accent'),
      'scrollbarSlider.background': `${c('--sy-line')}99`,
    },
  }
}
