import { presetAntd } from '@antdv-next/unocss'
import { defineConfig, presetWind3 } from 'unocss'

// --sy-* CSS variables (src/styles/global.css) as Uno colours: bg-sy-sunken, text-sy-muted, border-sy-line …
const SY_KEYS = [
  'bg', 'surface', 'raised', 'sunken', 'code-bg', 'line', 'line-strong', 'fg', 'muted', 'faint',
  'accent', 'accent-hover', 'accent-soft', 'ok', 'ok-soft', 'warn', 'warn-soft', 'bad', 'bad-soft',
  'neutral-soft', 'signal', 'signal-soft',
] as const
const syColors = Object.fromEntries(SY_KEYS.map(k => [k, `var(--sy-${k})`]))

export default defineConfig({
  presets: [
    presetWind3(),
    // antd token utilities: a-* and *-ant-* (bare legacy form disabled to avoid clashing with wind3)
    presetAntd({ allowUnprefixed: false }),
  ],
  theme: {
    colors: { sy: syColors },
  },
  shortcuts: {
    // type scale (arbitrary text-[Npx] is banned in .vue files: use these)
    'text-caption': 'text-[12px] leading-[18px] font-400',
    'text-body-sm': 'text-[13px] leading-[20px] font-400',
    'text-body': 'text-[14px] leading-[22px] font-400',
    'text-title': 'text-[16px] leading-[24px] font-600',
    'text-page': 'text-[20px] leading-[28px] font-600',
    'text-display': 'text-[28px] leading-[36px] font-600',

    // layout
    'sy-page': 'mx-auto w-full max-w-[1200px] px-4 md:px-6 py-4 md:py-6',
    'sy-page-narrow': 'mx-auto w-full max-w-[880px] px-4 md:px-6 py-4 md:py-6',
    // inside the shell (already padded by sy-page): just the 880px column
    'sy-narrow': 'mx-auto w-full max-w-[880px]',
    'sy-stack': 'flex flex-col gap-4',
    'sy-row': 'flex items-center gap-2',

    'font-mono-sy': 'font-[var(--sy-font-mono)]',
    // legacy page-head shortcuts (PageHeader replaces them)
    'page-head': 'flex flex-wrap items-center gap-3 mb-4',
    'page-title': 'text-page m-0 color-ant-text-heading',
    'page-sub': 'text-body-sm color-ant-text-tertiary',
  },
})
