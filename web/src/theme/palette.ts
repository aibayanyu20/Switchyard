// Switchyard design tokens: the single source of truth for colours, fonts, radii and spacing.
// styles/global.css mirrors `palette` as --sy-* CSS variables (tests/palette.test.ts keeps them
// in sync); App.vue (antd tokens) and utils/monaco.ts (editor theme fallbacks) import it.
// Pure TS, no imports: also loaded by node:test.

export type PaletteKey =
  | 'bg' | 'surface' | 'raised' | 'sunken' | 'code-bg'
  | 'line' | 'line-strong'
  | 'fg' | 'muted' | 'faint'
  | 'accent' | 'accent-hover' | 'accent-soft' | 'on-accent'
  | 'ok' | 'ok-soft' | 'warn' | 'warn-soft' | 'bad' | 'bad-soft'
  | 'neutral-soft' | 'signal' | 'signal-soft'
  | 'up' | 'down'

export type Palette = Readonly<Record<PaletteKey, string>>

const light: Palette = {
  'bg': '#f4f6f9',
  'surface': '#ffffff',
  'raised': '#ffffff',
  'sunken': '#eef1f5',
  'code-bg': '#eef1f5',
  'line': '#e2e7ee',
  'line-strong': '#cbd3df',
  'fg': '#151b26',
  'muted': '#556173',
  'faint': '#646e7f',
  'accent': '#2f5bd3',
  'accent-hover': '#2549b0',
  'accent-soft': '#e8eefc',
  /** text/icons on a solid accent fill (primary buttons, step dots) */
  'on-accent': '#ffffff',
  'ok': '#17875a',
  'ok-soft': '#e3f4ec',
  'warn': '#b26b00',
  'warn-soft': '#fdf1dc',
  'bad': '#c93c37',
  'bad-soft': '#fce8e6',
  'neutral-soft': '#eef1f5',
  'signal': '#c47a12',
  'signal-soft': '#fbf0dd',
  /** live traffic: upload (= signal) and download (= accent); charts, ↑/↓ figures */
  'up': '#c47a12',
  'down': '#2f5bd3',
}

const dark: Palette = {
  'bg': '#0d1218',
  'surface': '#151c25',
  'raised': '#1b2430',
  'sunken': '#111820',
  'code-bg': '#111820',
  'line': '#243041',
  'line-strong': '#34415a',
  'fg': '#e6ebf2',
  'muted': '#9ba7b9',
  'faint': '#7a8698',
  'accent': '#7c9df6',
  'accent-hover': '#9bb5f8',
  'accent-soft': '#1d2a47',
  /** dark text on the light dark-mode accent: white on #7c9df6 is only 2.6:1 */
  'on-accent': '#0d1218',
  'ok': '#4cc38a',
  'ok-soft': '#12302a',
  'warn': '#e3ad4f',
  'warn-soft': '#352a14',
  'bad': '#f2817a',
  'bad-soft': '#3a1d1d',
  'neutral-soft': '#1f2834',
  'signal': '#e5a54a',
  'signal-soft': '#3a2c16',
  'up': '#e5a54a',
  'down': '#7c9df6',
}

export const palette: Readonly<{ light: Palette, dark: Palette }> = { light, dark }

// Only fonts that actually ship with the OS (no web fonts are loaded): the declared stack is
// what renders. global.css --sy-font-body / --sy-font-mono must match (tests/palette.test.ts).
export const fontBody = '"PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", system-ui, sans-serif'
export const fontMono = '"SF Mono", Menlo, Consolas, monospace'

export const radius = { sm: 6, md: 8, lg: 12, xl: 14, pill: 999 } as const
export const space = [4, 8, 12, 16, 20, 24, 32, 48] as const

/** Elevation shadows (dark mode uses line-strong borders instead of heavier shadows). */
export const elevation = {
  e1: '0 1px 2px rgb(16 24 40 / .05), 0 2px 6px rgb(16 24 40 / .06)',
  e2: '0 12px 32px rgb(16 24 40 / .12)',
  e1Dark: '0 1px 2px rgb(0 0 0 / .25)',
  e2Dark: '0 12px 32px rgb(0 0 0 / .3)',
} as const
