import { presetAntd } from '@antdv-next/unocss'
import { defineConfig, presetWind3 } from 'unocss'

export default defineConfig({
  presets: [
    presetWind3(),
    // antd token utilities: a-* and *-ant-* (bare legacy form disabled to avoid clashing with wind3)
    presetAntd({ allowUnprefixed: false }),
  ],
  shortcuts: {
    'font-mono-sy': 'font-[var(--sy-font-mono)]',
    'page-head': 'flex flex-wrap items-center gap-3 mb-4',
    'page-title': 'text-xl font-600 m-0 color-ant-text-heading',
    'page-sub': 'text-[13px] color-ant-text-tertiary',
  },
})
